// Command server starts the Ideas backend: SQLite, OIDC sessions, the JSON
// API, the public share pages, the static Rune output and the job worker.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/reisinger-pictures/ideas/backend/internal/ai"
	"github.com/reisinger-pictures/ideas/backend/internal/api"
	"github.com/reisinger-pictures/ideas/backend/internal/auth"
	"github.com/reisinger-pictures/ideas/backend/internal/config"
	"github.com/reisinger-pictures/ideas/backend/internal/jobs"
	"github.com/reisinger-pictures/ideas/backend/internal/linkimport"
	"github.com/reisinger-pictures/ideas/backend/internal/media"
	"github.com/reisinger-pictures/ideas/backend/internal/objectstore"
	"github.com/reisinger-pictures/ideas/backend/internal/portal"
	"github.com/reisinger-pictures/ideas/backend/internal/publication"
	"github.com/reisinger-pictures/ideas/backend/internal/store"
	"github.com/reisinger-pictures/ideas/backend/internal/transcribe"
)

func main() {
	if err := run(); err != nil {
		slog.Error("server stopped with an error", "err", err)
		os.Exit(1)
	}
}

func run() error {
	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(logger)

	cfg, err := config.Load()
	if err != nil {
		return err
	}
	st, err := store.Open(cfg.DataDir)
	if err != nil {
		return err
	}
	defer st.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	authManager, err := auth.New(ctx, cfg, st)
	if err != nil {
		return err
	}
	// Optional S3-compatible mirror for originals. An empty config returns a
	// nil store and the app keeps running on the local filesystem only.
	objects, err := objectstore.New(objectstore.Config{
		Endpoint:  cfg.ObjectStorage.Endpoint,
		Bucket:    cfg.ObjectStorage.Bucket,
		Region:    cfg.ObjectStorage.Region,
		Prefix:    cfg.ObjectStorage.Prefix,
		AccessKey: cfg.ObjectStorage.AccessKey,
		SecretKey: cfg.ObjectStorage.SecretKey,
	})
	if err != nil {
		return err
	}
	importer := &media.Importer{DataDir: cfg.DataDir, MaxBytes: cfg.MaxUploadBytes, MaxPixels: cfg.MaxPixels, Objects: objects}
	pub := &publication.Service{Store: st, DataDir: cfg.DataDir, PublicURL: cfg.PublicURL}
	pt := portal.New(st)

	aiClient := ai.New(cfg.AI.BaseURL, cfg.AI.APIKey, cfg.AI.Model)
	transcriber := &transcribe.Transcriber{Command: cfg.Transcribe.Command, ModelPath: cfg.Transcribe.ModelPath}

	worker := &jobs.Worker{
		Store:       st,
		Lease:       2 * time.Minute,
		Poll:        2 * time.Second,
		Logger:      logger,
		Slots:       cfg.Jobs.Slots,
		MaxPerOwner: cfg.Jobs.PerOwner,
		Retention:   cfg.Jobs.Retention,
		// A hanging provider is cut early; transcription keeps its long
		// bound because it runs a local model.
		KindTimeout: map[string]time.Duration{
			jobs.KindLinkImport: time.Minute,
			jobs.KindAIVariant:  90 * time.Second,
			jobs.KindTranscribe: 12 * time.Minute,
		},
		Handlers: map[string]jobs.Handler{
			jobs.KindLinkImport: linkimport.Handler(linkimport.New(), st, importer),
			jobs.KindAIVariant:  ai.Handler(aiClient, st),
			jobs.KindTranscribe: transcribe.Handler(transcriber, st),
		},
	}
	workerDone := make(chan struct{})
	go func() {
		defer close(workerDone)
		worker.Run(ctx)
	}()
	// On every return path (including a failed listen) cancel the worker and
	// give it a moment before the deferred database close runs.
	defer func() {
		stop()
		select {
		case <-workerDone:
		case <-time.After(5 * time.Second):
		}
	}()
	go cleanupSessions(ctx, st, logger)

	server := &http.Server{
		Addr:              cfg.Addr,
		Handler:           api.New(cfg, st, authManager, importer, pub, pt, logger).Routes(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       60 * time.Second,
		WriteTimeout:      120 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}

	errCh := make(chan error, 1)
	go func() {
		logger.Info("ideas server listening", "config", cfg.String())
		errCh <- server.ListenAndServe()
	}()

	select {
	case <-ctx.Done():
	case err := <-errCh:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		return err
	}
	// The worker sees the cancelled context; give it a moment to leave its
	// current job before the database is closed.
	select {
	case <-workerDone:
	case <-time.After(5 * time.Second):
		logger.Warn("job worker did not stop in time")
	}
	logger.Info("ideas server stopped")
	return nil
}

// cleanupSessions removes expired sessions at startup and then hourly.
func cleanupSessions(ctx context.Context, st *store.Store, logger *slog.Logger) {
	remove := func() {
		if err := st.DeleteExpiredSessions(ctx); err != nil && ctx.Err() == nil {
			logger.Error("cleanup sessions failed", "err", err)
		}
	}
	remove()
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			remove()
		}
	}
}
