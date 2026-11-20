package main

import (
	"context"
	"errors"
	"log"
	"slices"
	"sync"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/client"

	atlasdocker "github.com/rizkyagungnurbaskoro/atlas/internal/docker"
)

// ProxyReconciler converges the active proxy routes on the running
// Atlas-managed applications.
type ProxyReconciler interface {
	ReconcileProxyConfig(ctx context.Context) (atlasdocker.ProxyReconcileResult, error)
}

var _ ProxyReconciler = (*atlasdocker.Manager)(nil)

// proxySyncOutcome is the result of one Trigger call. The values are part
// of the API (the "proxy_sync" response field).
type proxySyncOutcome string

const (
	proxySyncSynced      proxySyncOutcome = "synced"      // a new configuration was activated
	proxySyncUnchanged   proxySyncOutcome = "unchanged"   // the active configuration already matched
	proxySyncFailed      proxySyncOutcome = "failed"      // the attempt failed; a later attempt retries
	proxySyncDeferred    proxySyncOutcome = "deferred"    // another attempt was running; it or a later one catches up
	proxySyncUnavailable proxySyncOutcome = "unavailable" // the manager cannot reconcile the proxy
)

// Error classes reported in proxy status. The vocabulary is fixed; raw
// error text is only logged.
const (
	proxyErrNone              = ""
	proxyErrDockerUnavailable = "docker_unavailable"
	proxyErrProxyMissing      = "proxy_missing"
	proxyErrProxyUnmanaged    = "proxy_unmanaged"
	proxyErrProxyUnavailable  = "proxy_unavailable"
	proxyErrTimeout           = "timeout"
	proxyErrSyncFailed        = "sync_failed"
)

// classifyProxyError maps a reconcile error to a fixed error class.
func classifyProxyError(err error) string {
	switch {
	case err == nil:
		return proxyErrNone
	case errors.Is(err, context.DeadlineExceeded):
		return proxyErrTimeout
	case client.IsErrConnectionFailed(err):
		return proxyErrDockerUnavailable
	case errors.Is(err, atlasdocker.ErrUnmanaged):
		return proxyErrProxyUnmanaged
	case errors.Is(err, atlasdocker.ErrProxyNotRunning):
		return proxyErrProxyUnavailable
	case errdefs.IsNotFound(err):
		return proxyErrProxyMissing
	case errdefs.IsConflict(err), errdefs.IsUnavailable(err):
		// The Engine refuses exec into a stopped container with a
		// conflict.
		return proxyErrProxyUnavailable
	default:
		return proxyErrSyncFailed
	}
}

// proxySkippedRoute is the JSON form of atlasdocker.SkippedRoute.
type proxySkippedRoute struct {
	Container string `json:"container"`
	Reason    string `json:"reason"`
}

// proxySyncStatus is the JSON body of GET /proxy/status. Times are
// RFC 3339 in UTC, or null if the event never happened. Routes and
// skipped entries describe the last successful attempt.
type proxySyncStatus struct {
	Syncing             bool                `json:"syncing"`
	LastTrigger         string              `json:"last_trigger"`
	LastAttempt         *string             `json:"last_attempt"`
	LastSuccess         *string             `json:"last_success"`
	ConsecutiveFailures int                 `json:"consecutive_failures"`
	LastErrorClass      string              `json:"last_error_class"`
	Routes              int                 `json:"routes"`
	Skipped             int                 `json:"skipped"`
	SkippedRoutes       []proxySkippedRoute `json:"skipped_routes"`
}

// proxySyncer is the only path that reconciles the proxy in this
// process. A one-slot semaphore serializes every attempt, whether it is
// triggered by a lifecycle request, the startup loop or the periodic
// ticker. A request that cannot get the semaphore within lockWait marks
// the state dirty; the current holder then runs one follow-up attempt
// so the change is not lost to a snapshot taken before it.
type proxySyncer struct {
	reconciler ProxyReconciler // nil: reconciliation unavailable
	base       context.Context // cancels triggered attempts on shutdown

	interval       time.Duration
	attemptTimeout time.Duration
	lockWait       time.Duration
	backoffMin     time.Duration
	backoffMax     time.Duration

	// wait sleeps for d or until ctx is done; it reports whether the
	// full duration elapsed. Tests replace it to observe backoff.
	wait func(ctx context.Context, d time.Duration) bool
	now  func() time.Time

	sem chan struct{}

	mu          sync.Mutex // guards the fields below
	dirty       bool
	syncing     bool
	lastTrigger string
	lastAttempt time.Time
	lastSuccess time.Time
	failures    int
	errorClass  string
	routes      int
	skipped     []atlasdocker.SkippedRoute
}

// newProxySyncer returns a syncer for manager with production defaults.
// base bounds attempts started by Trigger; cancel it on shutdown.
func newProxySyncer(base context.Context, manager AppManager) *proxySyncer {
	reconciler, _ := manager.(ProxyReconciler)

	return &proxySyncer{
		reconciler:     reconciler,
		base:           base,
		interval:       30 * time.Second,
		attemptTimeout: 60 * time.Second,
		lockWait:       10 * time.Second,
		backoffMin:     time.Second,
		backoffMax:     30 * time.Second,
		wait:           waitFor,
		now:            time.Now,
		sem:            make(chan struct{}, 1),
	}
}

// waitFor sleeps for d or until ctx is done.
func waitFor(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()

	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	}
}

// Run reconciles at startup, retrying with capped exponential backoff
// until the first success, then every interval. It returns when ctx is
// canceled. Serving does not wait for it.
func (s *proxySyncer) Run(ctx context.Context) {
	if s.reconciler == nil {
		log.Printf("proxy reconciliation unavailable; background sync disabled")
		return
	}

	backoff := s.backoffMin
	for {
		if _, err := s.runBlocking(ctx, "startup"); err == nil {
			break
		}
		if !s.wait(ctx, backoff) {
			return
		}
		backoff = min(backoff*2, s.backoffMax)
	}

	ticker := time.NewTicker(s.interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			_, _ = s.runBlocking(ctx, "periodic")
		}
	}
}

// runBlocking waits for the semaphore without a deadline and runs an
// attempt bounded by ctx.
func (s *proxySyncer) runBlocking(ctx context.Context, reason string) (proxySyncOutcome, error) {
	select {
	case s.sem <- struct{}{}:
	case <-ctx.Done():
		return proxySyncDeferred, ctx.Err()
	}

	return s.runHeld(ctx, reason)
}

// Trigger reconciles after a successful application change and reports
// the outcome. The attempt is not bound to the request's cancellation,
// because the change it reflects has already happened; it is bounded by
// attemptTimeout and canceled with the syncer's base context.
func (s *proxySyncer) Trigger(reqCtx context.Context, reason string) proxySyncOutcome {
	if s.reconciler == nil {
		return proxySyncUnavailable
	}

	if !s.acquire() {
		log.Printf("proxy sync (%s) deferred: another attempt is in progress", reason)
		return proxySyncDeferred
	}

	parent, cancel := context.WithCancel(context.WithoutCancel(reqCtx))
	defer cancel()
	stop := context.AfterFunc(s.base, cancel)
	defer stop()

	outcome, _ := s.runHeld(parent, reason)
	return outcome
}

// acquire takes the semaphore within lockWait. On failure it marks the
// state dirty so the current holder runs a follow-up attempt.
func (s *proxySyncer) acquire() bool {
	if s.base.Err() != nil {
		// Shutting down: leave the change to the next process start.
		s.markDirty()
		return false
	}

	timer := time.NewTimer(s.lockWait)
	defer timer.Stop()

	select {
	case s.sem <- struct{}{}:
		return true
	case <-timer.C:
	case <-s.base.Done():
		s.markDirty()
		return false
	}

	// Decide under mu, which releaseUnlessDirty also holds: either the
	// holder sees dirty, or the semaphore is free and taken here.
	s.mu.Lock()
	defer s.mu.Unlock()

	select {
	case s.sem <- struct{}{}:
		return true
	default:
		s.dirty = true
		return false
	}
}

func (s *proxySyncer) markDirty() {
	s.mu.Lock()
	s.dirty = true
	s.mu.Unlock()
}

// runHeld runs one attempt while holding the semaphore and releases it.
// If another change was deferred during the attempt, it runs exactly one
// follow-up attempt first. The returned error is the last attempt's.
func (s *proxySyncer) runHeld(ctx context.Context, reason string) (proxySyncOutcome, error) {
	first, err := s.attempt(ctx, reason)
	if s.releaseUnlessDirty() {
		return first, err
	}

	second, err := s.attempt(ctx, reason)
	<-s.sem

	if second == proxySyncUnchanged && first == proxySyncSynced {
		return proxySyncSynced, nil
	}
	return second, err
}

// releaseUnlessDirty releases the semaphore unless a change was deferred
// during the attempt, in which case the caller keeps it.
func (s *proxySyncer) releaseUnlessDirty() bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.dirty {
		return false
	}
	<-s.sem
	return true
}

// attempt runs one bounded reconcile and records its status. The caller
// holds the semaphore.
func (s *proxySyncer) attempt(parent context.Context, reason string) (proxySyncOutcome, error) {
	s.mu.Lock()
	s.dirty = false // this attempt's snapshot covers every earlier change
	s.syncing = true
	s.lastTrigger = reason
	s.lastAttempt = s.now()
	s.mu.Unlock()

	ctx, cancel := context.WithTimeout(parent, s.attemptTimeout)
	result, err := s.reconciler.ReconcileProxyConfig(ctx)
	cancel()

	s.mu.Lock()
	defer s.mu.Unlock()

	s.syncing = false

	if err != nil {
		// A shutdown cancels the syncer's base context. That is not a
		// proxy failure, so it must not raise consecutive_failures or
		// change the reported error class.
		if parent.Err() != nil && errors.Is(err, context.Canceled) {
			log.Printf("proxy sync (%s) canceled: controller shutting down", reason)
			return proxySyncFailed, err
		}

		s.failures++
		s.errorClass = classifyProxyError(err)
		log.Printf("proxy sync (%s) failed [%s]: %v", reason, s.errorClass, err)
		return proxySyncFailed, err
	}

	s.failures = 0
	s.errorClass = proxyErrNone
	s.lastSuccess = s.now()
	s.routes = result.Routes
	s.skipped = slices.Clone(result.Skipped)

	if len(result.Skipped) > 0 {
		log.Printf("proxy sync (%s): %d managed containers skipped", reason, len(result.Skipped))
	}

	if result.Changed {
		log.Printf("proxy sync (%s): activated configuration with %d routes", reason, result.Routes)
		return proxySyncSynced, nil
	}
	return proxySyncUnchanged, nil
}

// Status returns a snapshot of the syncer state.
func (s *proxySyncer) Status() proxySyncStatus {
	s.mu.Lock()
	defer s.mu.Unlock()

	status := proxySyncStatus{
		Syncing:             s.syncing,
		LastTrigger:         s.lastTrigger,
		LastAttempt:         formatStatusTime(s.lastAttempt),
		LastSuccess:         formatStatusTime(s.lastSuccess),
		ConsecutiveFailures: s.failures,
		LastErrorClass:      s.errorClass,
		Routes:              s.routes,
		Skipped:             len(s.skipped),
		SkippedRoutes:       make([]proxySkippedRoute, 0, len(s.skipped)),
	}

	for _, skipped := range s.skipped {
		status.SkippedRoutes = append(status.SkippedRoutes, proxySkippedRoute{
			Container: skipped.Container,
			Reason:    skipped.Reason,
		})
	}

	return status
}

// formatStatusTime returns t as RFC 3339 UTC, or nil for the zero time.
func formatStatusTime(t time.Time) *string {
	if t.IsZero() {
		return nil
	}
	formatted := t.UTC().Format(time.RFC3339)
	return &formatted
}
