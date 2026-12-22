// Package jobs runs the persistent background worker. Jobs are leased in the
// database, so a killed process leaves a lease that expires and the job is
// claimed again. Handlers must therefore be idempotent.
package jobs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/reisinger-pictures/ideas/backend/internal/redact"
	"github.com/reisinger-pictures/ideas/backend/internal/store"
)

// Handler executes one job. Returning an error fails the attempt; the store
// applies the bounded retry policy.
type Handler func(ctx context.Context, j store.Job) error

// Job kinds wired by the server. Handlers and their timeouts are keyed by
// these names so the two tables in main cannot drift apart.
const (
	KindLinkImport = "link-import"
	KindAIVariant  = "ai-variant"
	KindTranscribe = "transcribe"
)

type Worker struct {
	Store    *store.Store
	Handlers map[string]Handler
	Lease    time.Duration
	Poll     time.Duration
	Logger   *slog.Logger
	// JobTimeout bounds a single attempt when the kind has no own timeout.
	JobTimeout time.Duration
	// KindTimeout overrides JobTimeout per job kind: a short bound for a
	// remote AI provider, a long one for local transcription.
	KindTimeout map[string]time.Duration
	// Slots is how many jobs run at the same time. Slots in different
	// owners run in parallel, so one slow job only occupies its own slot.
	Slots int
	// MaxPerOwner caps how many jobs one owner runs at the same time, so a
	// single account cannot occupy every slot.
	MaxPerOwner int
	// Breaker opens a circuit per job kind after repeated failures; an open
	// circuit fails fast instead of holding a slot on a dead provider.
	Breaker BreakerConfig
	// Retention is how long finished jobs are kept; the worker deletes older
	// done and failed rows. Zero keeps them forever.
	Retention time.Duration

	mu       sync.Mutex
	breakers map[string]*breaker
}

func (w *Worker) logger() *slog.Logger {
	if w.Logger != nil {
		return w.Logger
	}
	return slog.Default()
}

func (w *Worker) lease() time.Duration {
	if w.Lease > 0 {
		return w.Lease
	}
	return 2 * time.Minute
}

func (w *Worker) poll() time.Duration {
	if w.Poll > 0 {
		return w.Poll
	}
	return 2 * time.Second
}

func (w *Worker) slots() int {
	if w.Slots > 0 {
		return w.Slots
	}
	return 3
}

func (w *Worker) perOwner() int {
	if w.MaxPerOwner > 0 {
		return w.MaxPerOwner
	}
	return 1
}

func (w *Worker) jobTimeout(kind string) time.Duration {
	if d := w.KindTimeout[kind]; d > 0 {
		return d
	}
	if w.JobTimeout > 0 {
		return w.JobTimeout
	}
	return 10 * time.Minute
}

// Run processes jobs until the context is cancelled.
func (w *Worker) Run(ctx context.Context) {
	log := w.logger()
	slots := w.slots()
	log.Info("job worker started", "slots", slots, "per_owner", w.perOwner(), "retention", w.Retention)
	defer log.Info("job worker stopped")
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		w.cleanupLoop(ctx)
	}()
	for i := 0; i < slots; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w.loop(ctx)
		}()
	}
	wg.Wait()
}

// cleanupEvery derives how often finished jobs are swept from the retention:
// often enough to keep the table small, at most hourly so a week of retention
// does not scan the table every few seconds, and never so fast that a test
// with a short retention spins.
func (w *Worker) cleanupEvery() time.Duration {
	every := w.Retention / 4
	if every > time.Hour {
		every = time.Hour
	}
	if every < 50*time.Millisecond {
		every = 50 * time.Millisecond
	}
	return every
}

// cleanupLoop deletes finished jobs older than the retention. It runs once
// immediately (so a restarted worker cleans up on boot) and then on the
// derived interval. It never touches pending or running jobs.
func (w *Worker) cleanupLoop(ctx context.Context) {
	if w.Retention <= 0 {
		return
	}
	every := w.cleanupEvery()
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		n, err := w.Store.DeleteFinishedJobs(ctx, time.Now().Add(-w.Retention))
		switch {
		case err != nil && ctx.Err() == nil:
			w.logger().Warn("delete finished jobs", "err", err)
		case n > 0:
			w.logger().Info("deleted finished jobs", "rows", n, "retention", w.Retention)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// loop is one worker slot: claim, run, repeat. Every slot claims its own job,
// so a slow handler never stops the other slots from serving other owners.
func (w *Worker) loop(ctx context.Context) {
	log := w.logger()
	for {
		if ctx.Err() != nil {
			return
		}
		j, err := w.Store.ClaimJobFair(ctx, w.lease(), w.perOwner())
		if errors.Is(err, store.ErrNotFound) {
			if !sleep(ctx, w.poll()) {
				return
			}
			continue
		}
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			log.Error("claim job failed", "err", err)
			if !sleep(ctx, time.Second) {
				return
			}
			continue
		}
		w.handle(ctx, j)
	}
}

func (w *Worker) handle(ctx context.Context, j store.Job) {
	log := w.logger()
	// The attempt context bounds both the handler and the lease renewer: after
	// the timeout nothing may renew or record a result any more.
	runCtx, cancel := context.WithTimeout(ctx, w.jobTimeout(j.Kind))
	defer cancel()
	stopLease := w.keepLease(runCtx, cancel, j.ID, j.Attempts)
	err := w.execute(runCtx, j)
	stopLease()
	switch {
	case errors.Is(err, ErrCircuitOpen):
		w.deferJob(ctx, j)
	case err != nil:
		// The message reaches the log and jobs.last_error, which the owner can
		// read: strip URLs down to scheme and host before anything is written.
		msg := redact.Error(err)
		log.Warn("job failed", "job", j.ID, "kind", j.Kind, "attempt", j.Attempts, "err", msg)
		if ferr := w.Store.FailJob(ctx, j.ID, j.Attempts, msg, errors.Is(err, ErrPermanent)); ferr != nil {
			w.logWrite("record job failure", j, ferr)
		}
	default:
		if err := w.Store.CompleteJob(ctx, j.ID, j.Attempts); err != nil {
			w.logWrite("complete job", j, err)
		}
	}
}

// deferJob releases a job whose circuit is open without consuming an attempt
// and without overwriting the last real provider error. The job becomes ready
// again when the circuit may probe.
func (w *Worker) deferJob(ctx context.Context, j store.Job) {
	retry := w.breaker(j.Kind).retryAt(time.Now())
	if err := w.Store.ReleaseJob(ctx, j.ID, j.Attempts, retry); err != nil {
		w.logWrite("release job for open circuit", j, err)
		return
	}
	w.logger().Info("job deferred, provider circuit open",
		"job", j.ID, "kind", j.Kind, "retry_after", retry)
}

// logWrite reports a lost lease as what it is: the attempt is stale and its
// result is dropped, not an infrastructure error.
func (w *Worker) logWrite(msg string, j store.Job, err error) {
	if errors.Is(err, store.ErrLeaseLost) {
		w.logger().Warn("job lease lost, result dropped", "job", j.ID, "kind", j.Kind)
		return
	}
	w.logger().Error(msg, "job", j.ID, "err", err)
}

// keepLease renews the lease while the attempt runs, so another slot does not
// reclaim a long job. A lost lease cancels the attempt. The returned stop
// function waits for the renewer to leave before the caller records the result.
func (w *Worker) keepLease(ctx context.Context, cancel context.CancelFunc, id string, attempts int) func() {
	done := make(chan struct{})
	exited := make(chan struct{})
	every := w.lease() / 2
	if every < time.Millisecond {
		every = time.Millisecond
	}
	go func() {
		defer close(exited)
		ticker := time.NewTicker(every)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				// The attempt is over (result or timeout): never renew past it.
				return
			case <-ticker.C:
				err := w.Store.RenewJobLease(ctx, id, attempts, w.lease())
				switch {
				case errors.Is(err, store.ErrLeaseLost):
					w.logger().Warn("job lease lost, abandoning attempt", "job", id)
					cancel()
					return
				case err != nil && ctx.Err() == nil:
					w.logger().Warn("renew job lease", "job", id, "err", err)
				}
			}
		}
	}()
	return func() {
		close(done)
		<-exited
	}
}

func (w *Worker) execute(ctx context.Context, j store.Job) (err error) {
	h, ok := w.Handlers[j.Kind]
	if !ok {
		return fmt.Errorf("no handler for job kind %q", j.Kind)
	}
	br := w.breaker(j.Kind)
	if !br.allow(time.Now()) {
		return fmt.Errorf("job kind %q: %w", j.Kind, ErrCircuitOpen)
	}
	runCtx, cancel := context.WithTimeout(ctx, w.jobTimeout(j.Kind))
	defer cancel()
	defer func() {
		if rec := recover(); rec != nil {
			err = fmt.Errorf("job handler crashed: %v", rec)
		}
		switch {
		case err == nil:
			br.ok()
		case errors.Is(ctx.Err(), context.Canceled):
			// A cancelled worker (shutdown) is not a provider failure: give
			// the probe token back without opening the circuit.
			br.abandon()
		default:
			br.fail(w.breakerConfig(), time.Now())
		}
	}()
	return h(runCtx, j)
}

func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
