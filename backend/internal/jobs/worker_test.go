package jobs

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/reisinger-pictures/ideas/backend/internal/store"
)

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
