// Package jobs runs the persistent background worker. Jobs are leased in the
// database, so a killed process leaves a lease that expires and the job is
// claimed again. Handlers must therefore be idempotent.
package jobs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/reisinger-pictures/ideas/backend/internal/store"
)

// Handler executes one job. Returning an error fails the attempt; the store
// applies the bounded retry policy.
type Handler func(ctx context.Context, j store.Job) error

type Worker struct {
	Store    *store.Store
	Handlers map[string]Handler
	Lease    time.Duration
	Poll     time.Duration
	Logger   *slog.Logger
	// JobTimeout bounds a single attempt.
	JobTimeout time.Duration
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

func (w *Worker) timeout() time.Duration {
	if w.JobTimeout > 0 {
		return w.JobTimeout
	}
	return 10 * time.Minute
}

// Run processes jobs until the context is cancelled.
func (w *Worker) Run(ctx context.Context) {
	log := w.logger()
	log.Info("job worker started")
	defer log.Info("job worker stopped")
	for {
		if ctx.Err() != nil {
			return
		}
		j, err := w.Store.ClaimJob(ctx, w.lease())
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
	err := w.execute(ctx, j)
	if err != nil {
		log.Warn("job failed", "job", j.ID, "kind", j.Kind, "attempt", j.Attempts, "err", err)
		if ferr := w.Store.FailJob(ctx, j.ID, err.Error()); ferr != nil {
			log.Error("record job failure", "job", j.ID, "err", ferr)
		}
		return
	}
	if err := w.Store.CompleteJob(ctx, j.ID); err != nil {
		log.Error("complete job", "job", j.ID, "err", err)
	}
}

func (w *Worker) execute(ctx context.Context, j store.Job) (err error) {
	h, ok := w.Handlers[j.Kind]
	if !ok {
		return fmt.Errorf("no handler for job kind %q", j.Kind)
	}
	runCtx, cancel := context.WithTimeout(ctx, w.timeout())
	defer cancel()
	defer func() {
		if rec := recover(); rec != nil {
			err = fmt.Errorf("job handler crashed: %v", rec)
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
