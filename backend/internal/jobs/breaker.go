package jobs

import (
	"errors"
	"sync"
	"time"
)

// ErrCircuitOpen reports that a job kind was skipped without running its
// handler because the provider behind it failed repeatedly.
var ErrCircuitOpen = errors.New("provider circuit open")

// ErrPermanent marks a handler error that a retry cannot fix (a refused
// target, an invalid payload): the attempt fails the job at once instead of
// using its remaining attempts.
var ErrPermanent = errors.New("permanent failure")

// BreakerConfig controls the per-kind circuit breaker.
type BreakerConfig struct {
	// Failures is the number of consecutive failures that opens a circuit.
	Failures int
	// Cooldown is how long an open circuit fails jobs fast before one probe
	// is allowed again.
	Cooldown time.Duration
}

// breaker is the circuit state of one job kind. A job kind maps to the
// provider it talks to (AI adapter, transcription process, link target), so a
// dead provider only fails its own kind.
//
// States: closed (openTill zero), open (now before openTill) and half-open
// (cooldown over, exactly one probe holds the token probing).
type breaker struct {
	mu       sync.Mutex
	failures int
	openTill time.Time
	probing  bool
}

// allow reports whether the next attempt may reach the provider. It hands out
// at most one probe token while half-open.
func (b *breaker) allow(now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if now.Before(b.openTill) {
		return false
	}
	if b.openTill.IsZero() {
		return true
	}
	if b.probing {
		return false
	}
	b.probing = true
	return true
}

// ok closes the circuit after a successful attempt.
func (b *breaker) ok() {
	b.mu.Lock()
	b.failures = 0
	b.openTill = time.Time{}
	b.probing = false
	b.mu.Unlock()
}

// fail counts an attempt; reaching the threshold opens the circuit. A failed
// half-open probe opens it again immediately for a full cooldown.
func (b *breaker) fail(cfg BreakerConfig, now time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.probing {
		b.openTill = now.Add(cfg.Cooldown)
		b.failures = 0
		b.probing = false
		return
	}
	b.failures++
	if b.failures >= cfg.Failures {
		b.openTill = now.Add(cfg.Cooldown)
		b.failures = 0
	}
}

// abandon gives a probe token back without counting a failure, for a probe
// that was cancelled by shutdown.
func (b *breaker) abandon() {
	b.mu.Lock()
	b.probing = false
	b.mu.Unlock()
}

// retryAt is the earliest time a job deferred by an open circuit should be
// claimable again. While a probe runs, other jobs wait a little.
func (b *breaker) retryAt(now time.Time) time.Time {
	b.mu.Lock()
	defer b.mu.Unlock()
	switch {
	case b.probing:
		return now.Add(time.Second)
	case b.openTill.After(now):
		return b.openTill
	default:
		return now
	}
}

func (w *Worker) breakerConfig() BreakerConfig {
	cfg := w.Breaker
	if cfg.Failures <= 0 {
		cfg.Failures = 3
	}
	if cfg.Cooldown <= 0 {
		cfg.Cooldown = 30 * time.Second
	}
	return cfg
}

func (w *Worker) breaker(kind string) *breaker {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.breakers == nil {
		w.breakers = map[string]*breaker{}
	}
	b := w.breakers[kind]
	if b == nil {
		b = &breaker{}
		w.breakers[kind] = b
	}
	return b
}
