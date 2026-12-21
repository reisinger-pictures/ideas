package jobs

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reisinger-pictures/ideas/backend/internal/store"
)

// roundTripFunc lets a test fail a request without a network.
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestExecuteDispatchesByKind(t *testing.T) {
	called := false
	w := &Worker{Handlers: map[string]Handler{
		"link-import": func(ctx context.Context, j store.Job) error { called = true; return nil },
	}}
	if err := w.execute(context.Background(), store.Job{Kind: "link-import"}); err != nil {
		t.Fatalf("execute: %v", err)
	}
	if !called {
		t.Fatalf("handler was not called")
	}
}

func TestExecuteUnknownKind(t *testing.T) {
	w := &Worker{Handlers: map[string]Handler{}}
	if err := w.execute(context.Background(), store.Job{Kind: "nope"}); err == nil {
		t.Fatalf("unknown kind must fail")
	}
}

func TestExecuteHandlerError(t *testing.T) {
	want := errors.New("kaputt")
	w := &Worker{Handlers: map[string]Handler{
		"x": func(ctx context.Context, j store.Job) error { return want },
	}}
	if err := w.execute(context.Background(), store.Job{Kind: "x"}); !errors.Is(err, want) {
		t.Fatalf("got %v", err)
	}
}

func TestExecuteRecoversFromHandlerCrash(t *testing.T) {
	w := &Worker{Handlers: map[string]Handler{
		"x": func(ctx context.Context, j store.Job) error { var p *int; _ = *p; return nil },
	}}
	if err := w.execute(context.Background(), store.Job{Kind: "x"}); err == nil {
		t.Fatalf("a crashing handler must be reported as an error")
	}
}

// A hanging provider is cut at the kind timeout instead of holding a slot for
// the ten minute default.
func TestKindTimeoutBoundsAHangingHandler(t *testing.T) {
	w := &Worker{
		JobTimeout:  time.Hour,
		KindTimeout: map[string]time.Duration{"ai-variant": 20 * time.Millisecond},
		Handlers: map[string]Handler{
			"ai-variant": func(ctx context.Context, j store.Job) error {
				<-ctx.Done()
				return ctx.Err()
			},
		},
	}
	start := time.Now()
	err := w.execute(context.Background(), store.Job{Kind: "ai-variant"})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("hanging provider = %v, want deadline exceeded", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("kind timeout took %s", elapsed)
	}
}

// A provider that keeps failing opens its circuit: further jobs fail fast
// without reaching the provider, and after the cooldown one probe is allowed.
func TestCircuitBreakerFailsFastAndRecovers(t *testing.T) {
	calls := 0
	down := true
	w := &Worker{
		Handlers: map[string]Handler{"ai-variant": func(ctx context.Context, j store.Job) error {
			calls++
			if down {
				return errors.New("provider down")
			}
			return nil
		}},
		Breaker: BreakerConfig{Failures: 2, Cooldown: 20 * time.Millisecond},
	}
	job := store.Job{Kind: "ai-variant"}
	for i := 0; i < 2; i++ {
		if err := w.execute(context.Background(), job); err == nil {
			t.Fatalf("attempt %d: provider failure must be returned", i)
		}
	}
	if err := w.execute(context.Background(), job); !errors.Is(err, ErrCircuitOpen) {
		t.Fatalf("open circuit = %v, want ErrCircuitOpen", err)
	}
	if calls != 2 {
		t.Fatalf("the open circuit still called the provider: calls=%d", calls)
	}
	time.Sleep(30 * time.Millisecond)
	down = false
	if err := w.execute(context.Background(), job); err != nil {
		t.Fatalf("probe after cooldown: %v", err)
	}
	if calls != 3 {
		t.Fatalf("probe did not reach the provider: calls=%d", calls)
	}
}

// While half-open exactly one probe holds the token; a failed probe reopens
// the circuit immediately.
func TestBreakerAllowsOneProbe(t *testing.T) {
	b := &breaker{}
	cfg := BreakerConfig{Failures: 1, Cooldown: time.Minute}
	now := time.Now()
	if !b.allow(now) {
		t.Fatal("a closed breaker must allow")
	}
	b.fail(cfg, now)
	if b.allow(now) {
		t.Fatal("an open breaker must not allow")
	}
	after := now.Add(time.Minute + time.Second)
	if !b.allow(after) {
		t.Fatal("one probe after the cooldown must be allowed")
	}
	if b.allow(after) {
		t.Fatal("a second probe must not run in parallel")
	}
	b.fail(cfg, after)
	if b.allow(after) {
		t.Fatal("a failed probe must reopen the circuit")
	}
	if !b.allow(after.Add(time.Minute + time.Second)) {
		t.Fatal("the next probe after another cooldown must be allowed")
	}
	b.ok()
	if !b.allow(after) {
		t.Fatal("a successful probe must close the circuit")
	}
}

// A job deferred by an open circuit was never sent to the provider, so it
// keeps its attempt counter and its last real error and waits for the
// circuit instead of burning a retry.
func TestCircuitOpenDoesNotConsumeAnAttempt(t *testing.T) {
	ctx := context.Background()
	st := workerStore(t)
	u := workerUser(t, st, "circuit@example.test")
	job, err := st.EnqueueJob(ctx, u.ID, "ai-variant", "", map[string]string{})
	if err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	claimed, err := st.ClaimJob(ctx, time.Minute)
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	const providerErr = "AI request failed with status 502"
	if _, err := st.DB.Exec(`UPDATE jobs SET last_error = ? WHERE id = ?`, providerErr, job.ID); err != nil {
		t.Fatalf("seed last_error: %v", err)
	}
	calls := 0
	w := &Worker{
		Store: st,
		Handlers: map[string]Handler{"ai-variant": func(ctx context.Context, j store.Job) error {
			calls++
			return nil
		}},
		Breaker: BreakerConfig{Failures: 1, Cooldown: time.Minute},
	}
	w.breaker("ai-variant").fail(w.breakerConfig(), time.Now())

	w.handle(ctx, claimed)

	if calls != 0 {
		t.Fatalf("the open circuit still ran the handler")
	}
	got, err := st.Job(ctx, u.ID, job.ID)
	if err != nil {
		t.Fatalf("job: %v", err)
	}
	if got.Status != "pending" || got.Attempts != 0 {
		t.Fatalf("deferred job = status %q attempts %d, want pending/0", got.Status, got.Attempts)
	}
	if got.LastError != providerErr {
		t.Fatalf("last_error = %q, want the provider error kept", got.LastError)
	}
	if got.LeaseUntil != "" {
		t.Fatalf("deferred job still holds a lease: %q", got.LeaseUntil)
	}
	if got.RunAfter <= store.Now() {
		t.Fatalf("deferred job must wait for the circuit, run_after = %s", got.RunAfter)
	}
}

// The renewer keeps a long attempt alive...
func TestKeepLeaseRenewsWhileRunning(t *testing.T) {
	ctx := context.Background()
	st := workerStore(t)
	u := workerUser(t, st, "renew-worker@example.test")
	if _, err := st.EnqueueJob(ctx, u.ID, "work", "", map[string]string{}); err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	claimed, err := st.ClaimJob(ctx, 100*time.Millisecond)
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	release := make(chan struct{})
	w := &Worker{
		Store: st,
		Lease: 100 * time.Millisecond,
		Handlers: map[string]Handler{"work": func(ctx context.Context, j store.Job) error {
			<-release
			return nil
		}},
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		w.handle(ctx, claimed)
	}()
	time.Sleep(250 * time.Millisecond) // several renew ticks
	got, err := st.Job(ctx, u.ID, claimed.ID)
	if err != nil {
		t.Fatalf("job: %v", err)
	}
	if got.LeaseUntil <= claimed.LeaseUntil {
		t.Fatalf("lease was not renewed: %q -> %q", claimed.LeaseUntil, got.LeaseUntil)
	}
	close(release)
	<-done
	final, err := st.Job(ctx, u.ID, claimed.ID)
	if err != nil {
		t.Fatalf("final job: %v", err)
	}
	if final.Status != "done" {
		t.Fatalf("job status = %q, want done", final.Status)
	}
}

// ...and abandons the attempt once another slot reclaimed the job, so a stale
// attempt cannot write anything into the new run.
func TestKeepLeaseAbandonsAttemptWhenLeaseIsLost(t *testing.T) {
	ctx := context.Background()
	st := workerStore(t)
	u := workerUser(t, st, "lost@example.test")
	if _, err := st.EnqueueJob(ctx, u.ID, "work", "", map[string]string{}); err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	claimed, err := st.ClaimJob(ctx, 100*time.Millisecond)
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	// The lease expires and a second slot takes the job over.
	if _, err := st.DB.Exec(`UPDATE jobs SET lease_until = ? WHERE id = ?`,
		store.FormatTime(time.Now().Add(-time.Hour)), claimed.ID); err != nil {
		t.Fatalf("expire lease: %v", err)
	}
	second, err := st.ClaimJob(ctx, time.Minute)
	if err != nil {
		t.Fatalf("second claim: %v", err)
	}
	w := &Worker{
		Store: st,
		Lease: 100 * time.Millisecond,
		Handlers: map[string]Handler{"work": func(ctx context.Context, j store.Job) error {
			<-ctx.Done()
			return ctx.Err()
		}},
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		w.handle(ctx, claimed)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("a lost lease did not cancel the stale attempt")
	}
	got, err := st.Job(ctx, u.ID, claimed.ID)
	if err != nil {
		t.Fatalf("job: %v", err)
	}
	if got.Status != "running" || got.Attempts != second.Attempts || got.LastError != "" {
		t.Fatalf("stale attempt changed the new run: %+v", got)
	}
}

// A handler error that carries the request URL must not put its token into the
// log or into jobs.last_error, which the owner can read. The host, the cause,
// the job ID and the kind stay, so the failure is still diagnosable.
func TestWorkerRedactsHandlerErrors(t *testing.T) {
	ctx := context.Background()
	st := workerStore(t)
	u := workerUser(t, st, "redact@example.test")
	job, err := st.EnqueueJob(ctx, u.ID, "ai-variant", "", map[string]string{})
	if err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	claimed, err := st.ClaimJob(ctx, time.Minute)
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	const tokenURL = "https://host/x?token=secret"
	var logged bytes.Buffer
	w := &Worker{
		Store:  st,
		Logger: slog.New(slog.NewTextHandler(&logged, nil)),
		Handlers: map[string]Handler{"ai-variant": func(ctx context.Context, j store.Job) error {
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, tokenURL, nil)
			if err != nil {
				return err
			}
			client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				return nil, errors.New("connection refused")
			})}
			_, err = client.Do(req)
			return err
		}},
	}
	w.handle(ctx, claimed)

	got, err := st.Job(ctx, u.ID, job.ID)
	if err != nil {
		t.Fatalf("job: %v", err)
	}
	if got.LastError == "" {
		t.Fatal("last_error is empty, the failure must stay visible")
	}
	for _, leaked := range []string{"secret", "token="} {
		if strings.Contains(got.LastError, leaked) {
			t.Fatalf("last_error leaks %q: %q", leaked, got.LastError)
		}
		if strings.Contains(logged.String(), leaked) {
			t.Fatalf("log leaks %q: %s", leaked, logged.String())
		}
	}
	for _, want := range []string{"https://host", "connection refused"} {
		if !strings.Contains(got.LastError, want) {
			t.Fatalf("last_error = %q, want it to keep %q", got.LastError, want)
		}
	}
	for _, want := range []string{job.ID, "ai-variant", "https://host"} {
		if !strings.Contains(logged.String(), want) {
			t.Fatalf("log = %q, want it to keep %q", logged.String(), want)
		}
	}
}

func workerStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func workerUser(t *testing.T, st *store.Store, email string) store.UserRecord {
	t.Helper()
	u, err := st.UpsertUser(context.Background(), "test", email, email, "Test "+email)
	if err != nil {
		t.Fatalf("user: %v", err)
	}
	return u
}

// runWorker starts w in the background and stops it before the test ends.
func runWorker(t *testing.T, w *Worker) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		w.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
}

// A slow AI job of one owner must not block the link import of another
// owner: the slots run in parallel and the per-owner cap keeps the slow
// owner from taking a second slot.
func TestSlowJobDoesNotBlockAnotherOwner(t *testing.T) {
	ctx := context.Background()
	st := workerStore(t)
	slow := workerUser(t, st, "slow@example.test")
	fast := workerUser(t, st, "fast@example.test")
	if _, err := st.EnqueueJob(ctx, slow.ID, "ai-variant", "", map[string]string{"n": "slow"}); err != nil {
		t.Fatalf("enqueue slow: %v", err)
	}
	if _, err := st.EnqueueJob(ctx, fast.ID, "link-import", "", map[string]string{"n": "fast"}); err != nil {
		t.Fatalf("enqueue fast: %v", err)
	}

	slowStarted := make(chan struct{})
	release := make(chan struct{})
	defer close(release)
	fastDone := make(chan struct{})
	w := &Worker{
		Store:       st,
		Poll:        5 * time.Millisecond,
		Slots:       2,
		MaxPerOwner: 1,
		Handlers: map[string]Handler{
			"ai-variant": func(ctx context.Context, j store.Job) error {
				close(slowStarted)
				select {
				case <-release:
				case <-ctx.Done():
				}
				return nil
			},
			"link-import": func(ctx context.Context, j store.Job) error {
				close(fastDone)
				return nil
			},
		},
	}
	runWorker(t, w)
	select {
	case <-slowStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("the slow job never started")
	}
	select {
	case <-fastDone:
	case <-time.After(2 * time.Second):
		t.Fatal("a slow job blocked the link import of another owner")
	}
}

// One owner never runs more jobs at once than MaxPerOwner, even when free
// slots exist.
func TestWorkerCapsConcurrentJobsPerOwner(t *testing.T) {
	ctx := context.Background()
	st := workerStore(t)
	a := workerUser(t, st, "cap-a@example.test")
	b := workerUser(t, st, "cap-b@example.test")
	const jobsA = 3
	for i := 0; i < jobsA; i++ {
		if _, err := st.EnqueueJob(ctx, a.ID, "work", "", map[string]int{"i": i}); err != nil {
			t.Fatalf("enqueue a: %v", err)
		}
	}
	if _, err := st.EnqueueJob(ctx, b.ID, "work", "", map[string]int{"i": 0}); err != nil {
		t.Fatalf("enqueue b: %v", err)
	}

	var mu sync.Mutex
	running := map[string]int{}
	maxA := 0
	finished := make(chan struct{}, jobsA+1)
	w := &Worker{
		Store:       st,
		Poll:        5 * time.Millisecond,
		Slots:       3,
		MaxPerOwner: 1,
		Handlers: map[string]Handler{"work": func(ctx context.Context, j store.Job) error {
			mu.Lock()
			running[j.OwnerID]++
			if j.OwnerID == a.ID && running[j.OwnerID] > maxA {
				maxA = running[j.OwnerID]
			}
			mu.Unlock()
			time.Sleep(10 * time.Millisecond)
			mu.Lock()
			running[j.OwnerID]--
			mu.Unlock()
			finished <- struct{}{}
			return nil
		}},
	}
	runWorker(t, w)
	for i := 0; i < jobsA+1; i++ {
		select {
		case <-finished:
		case <-time.After(5 * time.Second):
			t.Fatalf("job %d did not finish", i)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if maxA > 1 {
		t.Fatalf("owner A ran %d jobs at once, want at most 1", maxA)
	}
}

func TestRunClaimsAndCompletesJob(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	u, err := st.UpsertUser(ctx, "test", "worker@example.test", "worker@example.test", "W")
	if err != nil {
		t.Fatalf("user: %v", err)
	}
	job, err := st.EnqueueJob(ctx, u.ID, "test-kind", "", map[string]string{"x": "y"})
	if err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	handled := make(chan struct{})
	w := &Worker{
		Store: st,
		Poll:  5 * time.Millisecond,
		Handlers: map[string]Handler{
			"test-kind": func(ctx context.Context, j store.Job) error {
				if j.ID != job.ID || j.OwnerID != u.ID {
					t.Errorf("wrong job: %+v", j)
				}
				close(handled)
				return nil
			},
		},
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	workerDone := make(chan struct{})
	go func() {
		defer close(workerDone)
		w.Run(runCtx)
	}()
	select {
	case <-handled:
	case <-time.After(10 * time.Second):
		t.Fatal("worker did not run the job")
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		got, err := st.Job(ctx, u.ID, job.ID)
		if err == nil && got.Status == "done" {
			cancel()
			<-workerDone
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("job was not marked done")
}

// The worker sweeps finished jobs older than its retention and never touches
// an open job that still holds a lease.
func TestWorkerDeletesFinishedJobsAfterRetention(t *testing.T) {
	ctx := context.Background()
	st := workerStore(t)
	u := workerUser(t, st, "retention-worker@example.test")
	finished, err := st.EnqueueJob(ctx, u.ID, "work", "", map[string]string{})
	if err != nil {
		t.Fatalf("enqueue finished: %v", err)
	}
	if _, err := st.DB.Exec(`UPDATE jobs SET status = 'done', updated_at = ? WHERE id = ?`,
		store.FormatTime(time.Now().Add(-time.Hour)), finished.ID); err != nil {
		t.Fatalf("seed finished job: %v", err)
	}
	open, err := st.EnqueueJob(ctx, u.ID, "work", "", map[string]string{})
	if err != nil {
		t.Fatalf("enqueue open: %v", err)
	}
	if _, err := st.DB.Exec(`UPDATE jobs SET status = 'running', lease_until = ? WHERE id = ?`,
		store.FormatTime(time.Now().Add(time.Hour)), open.ID); err != nil {
		t.Fatalf("seed open job: %v", err)
	}

	runWorker(t, &Worker{Store: st, Poll: 5 * time.Millisecond, Retention: 100 * time.Millisecond})
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var n int
		if err := st.DB.QueryRow(`SELECT COUNT(*) FROM jobs WHERE id = ?`, finished.ID).Scan(&n); err != nil {
			t.Fatalf("count finished job: %v", err)
		}
		if n == 0 {
			if _, err := st.Job(ctx, u.ID, open.ID); err != nil {
				t.Fatalf("open job was deleted by the retention: %v", err)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("finished job was not deleted by the retention")
}

// A dedupe key is owner-scoped end to end: two owners queue the same key and
// both jobs run with their own payload.
func TestSameDedupeKeyRunsForTwoOwners(t *testing.T) {
	ctx := context.Background()
	st := workerStore(t)
	a := workerUser(t, st, "dedupe-a@example.test")
	b := workerUser(t, st, "dedupe-b@example.test")
	const key = "shared-key"
	jobA, err := st.EnqueueJob(ctx, a.ID, "work", key, map[string]string{"owner": "a"})
	if err != nil {
		t.Fatalf("enqueue a: %v", err)
	}
	jobB, err := st.EnqueueJob(ctx, b.ID, "work", key, map[string]string{"owner": "b"})
	if err != nil {
		t.Fatalf("enqueue b: %v", err)
	}
	if jobA.ID == jobB.ID {
		t.Fatalf("one dedupe key produced one job for both owners: %s", jobA.ID)
	}

	type run struct{ owner, payload string }
	runs := make(chan run, 2)
	w := &Worker{
		Store:       st,
		Poll:        5 * time.Millisecond,
		Slots:       2,
		MaxPerOwner: 1,
		Handlers: map[string]Handler{"work": func(ctx context.Context, j store.Job) error {
			runs <- run{owner: j.OwnerID, payload: j.Payload}
			return nil
		}},
	}
	runWorker(t, w)
	got := map[string]string{}
	for i := 0; i < 2; i++ {
		select {
		case r := <-runs:
			got[r.owner] = r.payload
		case <-time.After(5 * time.Second):
			t.Fatalf("job %d did not run", i)
		}
	}
	if got[a.ID] != `{"owner":"a"}` || got[b.ID] != `{"owner":"b"}` {
		t.Fatalf("runs = %v, want one job per owner with its own payload", got)
	}
}

// A provider error fails only its own job: another owner's job still runs to
// completion instead of waiting behind a dead AI request.
func TestProviderErrorDoesNotBlockAnotherOwner(t *testing.T) {
	ctx := context.Background()
	st := workerStore(t)
	aiOwner := workerUser(t, st, "ai-fail@example.test")
	other := workerUser(t, st, "other-owner@example.test")
	aiJob, err := st.EnqueueJob(ctx, aiOwner.ID, "ai-variant", "", map[string]string{"n": "ai"})
	if err != nil {
		t.Fatalf("enqueue ai: %v", err)
	}
	otherJob, err := st.EnqueueJob(ctx, other.ID, "link-import", "", map[string]string{"n": "other"})
	if err != nil {
		t.Fatalf("enqueue other: %v", err)
	}

	aiFailed := make(chan struct{})
	otherDone := make(chan struct{})
	w := &Worker{
		Store:       st,
		Poll:        5 * time.Millisecond,
		Slots:       2,
		MaxPerOwner: 1,
		Handlers: map[string]Handler{
			"ai-variant": func(ctx context.Context, j store.Job) error {
				close(aiFailed)
				return errors.New("provider down")
			},
			"link-import": func(ctx context.Context, j store.Job) error {
				close(otherDone)
				return nil
			},
		},
	}
	runWorker(t, w)
	select {
	case <-aiFailed:
	case <-time.After(5 * time.Second):
		t.Fatal("the failing AI job never ran")
	}
	select {
	case <-otherDone:
	case <-time.After(2 * time.Second):
		t.Fatal("a provider error blocked the job of another owner")
	}

	// The handler signals before the worker records the outcome, so wait for
	// the job rows to settle.
	waitForJob := func(ownerID, jobID, status string) store.Job {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for {
			got, err := st.Job(ctx, ownerID, jobID)
			if err != nil {
				t.Fatalf("job %s: %v", jobID, err)
			}
			if got.Status == status {
				return got
			}
			if time.Now().After(deadline) {
				t.Fatalf("job %s did not reach %q: %+v", jobID, status, got)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	failed := waitForJob(aiOwner.ID, aiJob.ID, "pending")
	if failed.LastError == "" {
		t.Fatalf("failed job = %+v, want the provider error kept", failed)
	}
	if done := waitForJob(other.ID, otherJob.ID, "done"); done.Status != "done" {
		t.Fatalf("other job status = %q, want done", done.Status)
	}
}
