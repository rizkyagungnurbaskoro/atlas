package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/client"

	atlasdocker "github.com/rizkyagungnurbaskoro/atlas/internal/docker"
)

// secretProxyDetail stands for raw error text (paths, names, Nginx
// output) that must stay in the server log.
const secretProxyDetail = "SECRET-proxy-detail /etc/nginx"

// fakeStep scripts one ReconcileProxyConfig call.
type fakeStep struct {
	result atlasdocker.ProxyReconcileResult
	err    error
	hold   chan struct{} // if non-nil, the call waits until it is closed or ctx ends
}

// fakeReconciler is a goroutine-safe ProxyReconciler. It embeds a
// recordingManager so it also serves every AppManager and
// ProgressAppManager method. Call n (1-based) uses steps[n-1], or the
// last step once the script is exhausted.
type fakeReconciler struct {
	*recordingManager

	mu          sync.Mutex
	steps       []fakeStep
	calls       int
	inFlight    int
	maxInFlight int
	ctxErrs     []error // ctx.Err() observed at the start of each call
	deadlines   []bool  // whether each call's ctx had a deadline

	started chan int // receives the call number when a call starts
}

var _ ProxyReconciler = (*fakeReconciler)(nil)

func newFakeReconciler(steps ...fakeStep) *fakeReconciler {
	if len(steps) == 0 {
		steps = []fakeStep{{result: atlasdocker.ProxyReconcileResult{Changed: true}}}
	}
	return &fakeReconciler{
		recordingManager: &recordingManager{},
		steps:            steps,
		started:          make(chan int, 64),
	}
}

func (f *fakeReconciler) ReconcileProxyConfig(ctx context.Context) (atlasdocker.ProxyReconcileResult, error) {
	f.mu.Lock()
	f.calls++
	n := f.calls
	step := f.steps[min(n, len(f.steps))-1]
	f.inFlight++
	f.maxInFlight = max(f.maxInFlight, f.inFlight)
	f.ctxErrs = append(f.ctxErrs, ctx.Err())
	_, hasDeadline := ctx.Deadline()
	f.deadlines = append(f.deadlines, hasDeadline)
	f.mu.Unlock()

	defer func() {
		f.mu.Lock()
		f.inFlight--
		f.mu.Unlock()
	}()

	select {
	case f.started <- n:
	case <-ctx.Done():
		return atlasdocker.ProxyReconcileResult{}, ctx.Err()
	}

	if step.hold != nil {
		select {
		case <-step.hold:
		case <-ctx.Done():
			return atlasdocker.ProxyReconcileResult{}, fmt.Errorf("reconcile: %w", ctx.Err())
		}
	}

	return step.result, step.err
}

func (f *fakeReconciler) Calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func (f *fakeReconciler) MaxInFlight() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.maxInFlight
}

// waitStarted waits for call n to start.
func waitStarted(t *testing.T, f *fakeReconciler, n int) {
	t.Helper()
	timeout := time.After(5 * time.Second)
	for {
		select {
		case got := <-f.started:
			if got == n {
				return
			}
		case <-timeout:
			t.Fatalf("reconcile call %d did not start", n)
		}
	}
}

var testNow = time.Date(2026, 11, 20, 8, 30, 0, 0, time.FixedZone("WIB", 7*3600))

// newTestSyncer returns a syncer with tiny, deterministic settings.
func newTestSyncer(manager AppManager) *proxySyncer {
	s := newProxySyncer(context.Background(), manager)
	s.lockWait = time.Millisecond
	s.attemptTimeout = 5 * time.Second
	s.now = func() time.Time { return testNow }
	return s
}

// triggerAsync runs Trigger in a goroutine and returns its outcome channel.
func triggerAsync(s *proxySyncer, reason string) <-chan proxySyncOutcome {
	done := make(chan proxySyncOutcome, 1)
	go func() { done <- s.Trigger(context.Background(), reason) }()
	return done
}

func receiveOutcome(t *testing.T, ch <-chan proxySyncOutcome) proxySyncOutcome {
	t.Helper()
	select {
	case outcome := <-ch:
		return outcome
	case <-time.After(5 * time.Second):
		t.Fatal("Trigger did not return")
		return ""
	}
}

func TestProxySyncerTriggerOutcomes(t *testing.T) {
	skipped := []atlasdocker.SkippedRoute{{Container: "0123456789ab", Reason: "invalid route port"}}

	tests := []struct {
		name        string
		manager     func() AppManager
		wantOutcome proxySyncOutcome
		wantCalls   int
		wantClass   string
		wantFails   int
		wantRoutes  int
		wantSkipped int
		wantSuccess bool
	}{
		{
			name: "changed config is synced",
			manager: func() AppManager {
				return newFakeReconciler(fakeStep{result: atlasdocker.ProxyReconcileResult{Changed: true, Routes: 3, Skipped: skipped}})
			},
			wantOutcome: proxySyncSynced, wantCalls: 1, wantRoutes: 3, wantSkipped: 1, wantSuccess: true,
		},
		{
			name: "converged config is unchanged",
			manager: func() AppManager {
				return newFakeReconciler(fakeStep{result: atlasdocker.ProxyReconcileResult{Routes: 2}})
			},
			wantOutcome: proxySyncUnchanged, wantCalls: 1, wantRoutes: 2, wantSuccess: true,
		},
		{
			name: "reconcile error fails",
			manager: func() AppManager {
				return newFakeReconciler(fakeStep{
					result: atlasdocker.ProxyReconcileResult{Routes: 9},
					err:    errors.New(secretProxyDetail),
				})
			},
			wantOutcome: proxySyncFailed, wantCalls: 1, wantClass: proxyErrSyncFailed, wantFails: 1,
		},
		{
			name:        "manager without reconciler is unavailable",
			manager:     func() AppManager { return &mockAppManager{} },
			wantOutcome: proxySyncUnavailable,
		},
		{
			name:        "nil manager is unavailable",
			manager:     func() AppManager { return nil },
			wantOutcome: proxySyncUnavailable,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			manager := tt.manager()
			s := newTestSyncer(manager)

			if got := s.Trigger(context.Background(), "deploy"); got != tt.wantOutcome {
				t.Fatalf("Trigger = %q, want %q", got, tt.wantOutcome)
			}

			if f, ok := manager.(*fakeReconciler); ok && f.Calls() != tt.wantCalls {
				t.Errorf("reconcile calls = %d, want %d", f.Calls(), tt.wantCalls)
			}

			st := s.Status()
			if st.Syncing {
				t.Errorf("syncing = true after Trigger returned")
			}
			if st.LastErrorClass != tt.wantClass || st.ConsecutiveFailures != tt.wantFails {
				t.Errorf("class/failures = %q/%d, want %q/%d", st.LastErrorClass, st.ConsecutiveFailures, tt.wantClass, tt.wantFails)
			}
			if st.Routes != tt.wantRoutes || st.Skipped != tt.wantSkipped || len(st.SkippedRoutes) != tt.wantSkipped {
				t.Errorf("routes/skipped = %d/%d/%v, want %d/%d", st.Routes, st.Skipped, st.SkippedRoutes, tt.wantRoutes, tt.wantSkipped)
			}
			if (st.LastSuccess != nil) != tt.wantSuccess {
				t.Errorf("last_success = %v, want set=%v", st.LastSuccess, tt.wantSuccess)
			}

			attempted := tt.wantCalls > 0
			if (st.LastAttempt != nil) != attempted {
				t.Errorf("last_attempt = %v, want set=%v", st.LastAttempt, attempted)
			}
			if attempted && st.LastTrigger != "deploy" {
				t.Errorf("last_trigger = %q, want deploy", st.LastTrigger)
			}
		})
	}
}

func TestProxySyncerFailureCountingAndRecovery(t *testing.T) {
	f := newFakeReconciler(
		fakeStep{result: atlasdocker.ProxyReconcileResult{Routes: 4}},
		fakeStep{err: fmt.Errorf("x: %w", context.DeadlineExceeded)},
		fakeStep{err: fmt.Errorf("x: %w", errdefs.ErrNotFound)},
		fakeStep{result: atlasdocker.ProxyReconcileResult{Changed: true, Routes: 5}},
	)
	s := newTestSyncer(f)

	s.Trigger(context.Background(), "deploy")
	s.Trigger(context.Background(), "stop")

	st := s.Status()
	if st.ConsecutiveFailures != 1 || st.LastErrorClass != proxyErrTimeout {
		t.Fatalf("after one failure: %d/%q, want 1/timeout", st.ConsecutiveFailures, st.LastErrorClass)
	}
	if st.Routes != 4 || st.LastSuccess == nil {
		t.Errorf("a failure must keep the last successful routes (got %d) and last_success", st.Routes)
	}

	s.Trigger(context.Background(), "start")
	st = s.Status()
	if st.ConsecutiveFailures != 2 || st.LastErrorClass != proxyErrProxyMissing || st.LastTrigger != "start" {
		t.Fatalf("after two failures: %+v", st)
	}

	if got := s.Trigger(context.Background(), "restart"); got != proxySyncSynced {
		t.Fatalf("Trigger = %q, want synced", got)
	}
	st = s.Status()
	if st.ConsecutiveFailures != 0 || st.LastErrorClass != "" || st.Routes != 5 {
		t.Errorf("after recovery: %+v", st)
	}
}

// TestProxySyncerDeferredRunsFollowUp covers the stale-snapshot case: a
// change made while another attempt is running is deferred, and the
// holder reconciles once more before releasing.
func TestProxySyncerDeferredRunsFollowUp(t *testing.T) {
	hold := make(chan struct{})
	f := newFakeReconciler(
		fakeStep{result: atlasdocker.ProxyReconcileResult{Changed: true}, hold: hold},
		fakeStep{result: atlasdocker.ProxyReconcileResult{}},
	)
	s := newTestSyncer(f)

	first := triggerAsync(s, "deploy")
	waitStarted(t, f, 1)

	if got := s.Trigger(context.Background(), "stop"); got != proxySyncDeferred {
		t.Fatalf("Trigger while busy = %q, want deferred", got)
	}
	if !s.Status().Syncing {
		t.Errorf("syncing = false during an attempt")
	}

	close(hold)
	// The follow-up was unchanged, but this call activated a new
	// configuration, so the caller sees synced.
	if got := receiveOutcome(t, first); got != proxySyncSynced {
		t.Errorf("holder outcome = %q, want synced", got)
	}
	if got := f.Calls(); got != 2 {
		t.Errorf("reconcile calls = %d, want 2 (attempt + one follow-up)", got)
	}

	s.mu.Lock()
	dirty := s.dirty
	s.mu.Unlock()
	if dirty {
		t.Errorf("dirty still set after the follow-up")
	}

	// The semaphore is free again.
	if got := s.Trigger(context.Background(), "start"); got != proxySyncUnchanged {
		t.Errorf("next Trigger = %q, want unchanged", got)
	}
}

func TestProxySyncerFollowUpRunsExactlyOnce(t *testing.T) {
	hold1, hold2 := make(chan struct{}), make(chan struct{})
	f := newFakeReconciler(
		fakeStep{hold: hold1},
		fakeStep{hold: hold2, err: errors.New(secretProxyDetail)},
		fakeStep{result: atlasdocker.ProxyReconcileResult{Changed: true}},
	)
	s := newTestSyncer(f)

	first := triggerAsync(s, "deploy")
	waitStarted(t, f, 1)
	if got := s.Trigger(context.Background(), "stop"); got != proxySyncDeferred {
		t.Fatalf("second Trigger = %q, want deferred", got)
	}

	close(hold1)
	waitStarted(t, f, 2)
	if got := s.Trigger(context.Background(), "start"); got != proxySyncDeferred {
		t.Fatalf("third Trigger = %q, want deferred", got)
	}

	close(hold2)
	// The follow-up's failure is what the holder reports.
	if got := receiveOutcome(t, first); got != proxySyncFailed {
		t.Errorf("holder outcome = %q, want failed", got)
	}
	if got := f.Calls(); got != 2 {
		t.Fatalf("reconcile calls = %d, want 2 (no second follow-up)", got)
	}

	s.mu.Lock()
	dirty := s.dirty
	s.mu.Unlock()
	if !dirty {
		t.Fatalf("dirty cleared without an attempt covering the third change")
	}

	// A periodic attempt picks the pending change up and clears dirty.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := s.runBlocking(ctx, "periodic"); err != nil {
		t.Fatalf("periodic attempt: %v", err)
	}
	s.mu.Lock()
	dirty = s.dirty
	s.mu.Unlock()
	if dirty || f.Calls() != 3 {
		t.Errorf("after periodic: dirty=%v calls=%d, want false/3", dirty, f.Calls())
	}
}

func TestProxySyncerSerializesConcurrentTriggers(t *testing.T) {
	f := newFakeReconciler()
	s := newTestSyncer(f)
	s.lockWait = time.Second

	const n = 16
	outcomes := make(chan proxySyncOutcome, n)
	var wg sync.WaitGroup
	for range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			outcomes <- s.Trigger(context.Background(), "deploy")
		}()
	}
	wg.Wait()
	close(outcomes)

	for outcome := range outcomes {
		if outcome != proxySyncSynced && outcome != proxySyncDeferred {
			t.Errorf("outcome = %q, want synced or deferred", outcome)
		}
	}
	if got := f.MaxInFlight(); got != 1 {
		t.Errorf("max concurrent reconciles = %d, want 1", got)
	}
}

// TestProxySyncerTriggerOutlivesRequest pins that a canceled request does
// not cancel the reconcile (the app change already happened), that the
// attempt is bounded, and that the syncer's base context does cancel it.
func TestProxySyncerTriggerOutlivesRequest(t *testing.T) {
	f := newFakeReconciler()
	s := newTestSyncer(f)

	reqCtx, cancelReq := context.WithCancel(context.Background())
	cancelReq()

	if got := s.Trigger(reqCtx, "delete"); got != proxySyncSynced {
		t.Fatalf("Trigger with canceled request = %q, want synced", got)
	}

	f.mu.Lock()
	ctxErr, hasDeadline := f.ctxErrs[0], f.deadlines[0]
	f.mu.Unlock()
	if ctxErr != nil {
		t.Errorf("reconcile ctx error = %v, want nil", ctxErr)
	}
	if !hasDeadline {
		t.Errorf("reconcile ctx has no deadline")
	}

	t.Run("base cancellation stops the attempt", func(t *testing.T) {
		base, cancelBase := context.WithCancel(context.Background())
		defer cancelBase()

		hold := make(chan struct{})
		defer close(hold)
		f := newFakeReconciler(fakeStep{hold: hold})
		s := newTestSyncer(f)
		s.base = base

		done := triggerAsync(s, "stop")
		waitStarted(t, f, 1)
		cancelBase()

		if got := receiveOutcome(t, done); got != proxySyncFailed {
			t.Errorf("Trigger = %q, want failed", got)
		}
		if got := s.Trigger(context.Background(), "start"); got != proxySyncDeferred {
			t.Errorf("Trigger after shutdown = %q, want deferred", got)
		}
	})
}

// recordedWaits replaces proxySyncer.wait and records requested delays.
type recordedWaits struct {
	mu     sync.Mutex
	delays []time.Duration
}

func (r *recordedWaits) wait(ctx context.Context, d time.Duration) bool {
	r.mu.Lock()
	r.delays = append(r.delays, d)
	r.mu.Unlock()
	return ctx.Err() == nil
}

func (r *recordedWaits) Delays() []time.Duration {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.delays)
}

func runAsync(ctx context.Context, s *proxySyncer) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.Run(ctx)
	}()
	return done
}

func waitDone(t *testing.T, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not exit after cancellation")
	}
}

func TestProxySyncerRunStartupBackoffThenPeriodic(t *testing.T) {
	fail := fakeStep{err: errors.New(secretProxyDetail)}
	f := newFakeReconciler(fail, fail, fail, fail,
		fakeStep{result: atlasdocker.ProxyReconcileResult{Changed: true}},
		fakeStep{result: atlasdocker.ProxyReconcileResult{}},
	)
	s := newTestSyncer(f)
	s.backoffMin = time.Millisecond
	s.backoffMax = 4 * time.Millisecond
	s.interval = time.Millisecond
	waits := &recordedWaits{}
	s.wait = waits.wait

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := runAsync(ctx, s)

	// Four failed startup attempts, the successful one, then at least
	// three periodic ticks.
	waitStarted(t, f, 8)
	cancel()
	waitDone(t, done)

	want := []time.Duration{time.Millisecond, 2 * time.Millisecond, 4 * time.Millisecond, 4 * time.Millisecond}
	if got := waits.Delays(); !slices.Equal(got, want) {
		t.Errorf("startup backoff = %v, want %v", got, want)
	}

	st := s.Status()
	if st.LastTrigger != "periodic" && st.LastTrigger != "startup" {
		t.Errorf("last_trigger = %q", st.LastTrigger)
	}
	if st.LastSuccess == nil {
		t.Errorf("last_success unset after a successful startup")
	}
}

func TestProxySyncerRunExitsOnCancel(t *testing.T) {
	t.Run("during startup backoff", func(t *testing.T) {
		f := newFakeReconciler(fakeStep{err: errors.New("down")})
		s := newTestSyncer(f)
		s.backoffMin = time.Hour

		ctx, cancel := context.WithCancel(context.Background())
		done := runAsync(ctx, s)
		waitStarted(t, f, 1)
		cancel()
		waitDone(t, done)
	})

	t.Run("between periodic ticks", func(t *testing.T) {
		f := newFakeReconciler()
		s := newTestSyncer(f)
		s.interval = time.Hour

		ctx, cancel := context.WithCancel(context.Background())
		done := runAsync(ctx, s)
		waitStarted(t, f, 1)
		cancel()
		waitDone(t, done)
	})

	t.Run("during an attempt", func(t *testing.T) {
		hold := make(chan struct{})
		defer close(hold)
		f := newFakeReconciler(fakeStep{hold: hold})
		s := newTestSyncer(f)

		ctx, cancel := context.WithCancel(context.Background())
		done := runAsync(ctx, s)
		waitStarted(t, f, 1)
		cancel()
		waitDone(t, done)
	})

	t.Run("waiting for the semaphore", func(t *testing.T) {
		f := newFakeReconciler()
		s := newTestSyncer(f)
		s.sem <- struct{}{} // another attempt holds it

		ctx, cancel := context.WithCancel(context.Background())
		done := runAsync(ctx, s)
		cancel()
		waitDone(t, done)
		if f.Calls() != 0 {
			t.Errorf("reconcile ran without the semaphore")
		}
	})

	t.Run("without a reconciler", func(t *testing.T) {
		s := newTestSyncer(&mockAppManager{})
		waitDone(t, runAsync(context.Background(), s))
	})
}

// connectionFailedError returns a real Docker client connection error
// by pinging a closed loopback listener. No Docker daemon is involved.
func connectionFailedError(t *testing.T) error {
	t.Helper()

	srv := httptest.NewServer(http.NotFoundHandler())
	addr := srv.Listener.Addr().String()
	srv.Close()

	cli, err := client.New(
		client.WithHost("tcp://"+addr),
		client.WithAPIVersion(client.MaxAPIVersion),
	)
	if err != nil {
		t.Fatalf("create client: %v", err)
	}
	defer cli.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	_, err = cli.Ping(ctx, client.PingOptions{})
	if !client.IsErrConnectionFailed(err) {
		t.Fatalf("ping closed listener: %v, want a connection failure", err)
	}
	return err
}

func TestClassifyProxyError(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want string
	}{
		{"nil", nil, ""},
		{"deadline", fmt.Errorf("read active proxy routes: %w", context.DeadlineExceeded), proxyErrTimeout},
		{"docker unreachable", fmt.Errorf("inspect proxy: %w", connectionFailedError(t)), proxyErrDockerUnavailable},
		{"proxy missing", fmt.Errorf("proxy does not exist: %w", errdefs.ErrNotFound), proxyErrProxyMissing},
		{"proxy unlabeled", fmt.Errorf("%w: not labeled", atlasdocker.ErrUnmanaged), proxyErrProxyUnmanaged},
		{"proxy not running (engine conflict)", fmt.Errorf("create proxy command: %w", errdefs.ErrConflict), proxyErrProxyUnavailable},
		{"engine unavailable", fmt.Errorf("x: %w", errdefs.ErrUnavailable), proxyErrProxyUnavailable},
		{"proxy stopped", fmt.Errorf("reconcile: %w: %q", atlasdocker.ErrProxyNotRunning, "atlas-proxy"), proxyErrProxyUnavailable},
		{"canceled", fmt.Errorf("x: %w", context.Canceled), proxyErrSyncFailed},
		{"nginx -t failure", errors.New("reconcile proxy configuration: nginx -t failed"), proxyErrSyncFailed},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := classifyProxyError(tt.err); got != tt.want {
				t.Errorf("classifyProxyError(%v) = %q, want %q", tt.err, got, tt.want)
			}
		})
	}
}

func getProxyStatus(t *testing.T, handler http.Handler) (map[string]json.RawMessage, string) {
	t.Helper()

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, newLocalRequest(http.MethodGet, "/proxy/status", ""))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %q)", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type = %q", got)
	}

	var fields map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &fields); err != nil {
		t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}

	keys := make([]string, 0, len(fields))
	for k := range fields {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	wantKeys := []string{
		"consecutive_failures", "last_attempt", "last_error_class", "last_success",
		"last_trigger", "routes", "skipped", "skipped_routes", "syncing",
	}
	if !slices.Equal(keys, wantKeys) {
		t.Errorf("keys = %v, want %v", keys, wantKeys)
	}

	return fields, rec.Body.String()
}

func TestProxyStatusEndpoint(t *testing.T) {
	t.Run("never attempted", func(t *testing.T) {
		f := newFakeReconciler()
		handler := newHandlerWithSyncer(f, authDisabled(), newTestSyncer(f))

		fields, _ := getProxyStatus(t, handler)
		for key, want := range map[string]string{
			"last_attempt": "null", "last_success": "null", "skipped_routes": "[]",
			"routes": "0", "skipped": "0", "consecutive_failures": "0",
			"last_error_class": `""`, "last_trigger": `""`, "syncing": "false",
		} {
			if got := string(fields[key]); got != want {
				t.Errorf("%s = %s, want %s", key, got, want)
			}
		}
		if f.Calls() != 0 {
			t.Errorf("GET /proxy/status reconciled the proxy")
		}
	})

	t.Run("after a successful sync with skipped routes", func(t *testing.T) {
		f := newFakeReconciler(fakeStep{result: atlasdocker.ProxyReconcileResult{
			Changed: true,
			Routes:  2,
			Skipped: []atlasdocker.SkippedRoute{
				{Container: "0123456789ab", Reason: "invalid route port"},
				{Container: "ba9876543210", Reason: "duplicate hostname"},
			},
		}})
		s := newTestSyncer(f)
		handler := newHandlerWithSyncer(f, authDisabled(), s)
		s.Trigger(context.Background(), "deploy")

		fields, _ := getProxyStatus(t, handler)
		wantTime := `"2026-11-20T01:30:00Z"`
		for key, want := range map[string]string{
			"last_attempt": wantTime, "last_success": wantTime,
			"routes": "2", "skipped": "2", "consecutive_failures": "0",
			"last_error_class": `""`, "last_trigger": `"deploy"`, "syncing": "false",
			"skipped_routes": `[{"container":"0123456789ab","reason":"invalid route port"},` +
				`{"container":"ba9876543210","reason":"duplicate hostname"}]`,
		} {
			if got := string(fields[key]); got != want {
				t.Errorf("%s = %s, want %s", key, got, want)
			}
		}
	})

	t.Run("after a failure", func(t *testing.T) {
		f := newFakeReconciler(fakeStep{err: fmt.Errorf("%s: %w", secretProxyDetail, atlasdocker.ErrUnmanaged)})
		s := newTestSyncer(f)
		handler := newHandlerWithSyncer(f, authDisabled(), s)
		s.Trigger(context.Background(), "restart")

		fields, body := getProxyStatus(t, handler)
		if got := string(fields["last_error_class"]); got != `"proxy_unmanaged"` {
			t.Errorf("last_error_class = %s", got)
		}
		if got := string(fields["consecutive_failures"]); got != "1" {
			t.Errorf("consecutive_failures = %s", got)
		}
		if got := string(fields["last_success"]); got != "null" {
			t.Errorf("last_success = %s, want null", got)
		}
		if strings.Contains(body, "SECRET") || strings.Contains(body, "/etc/nginx") || strings.Contains(body, "not managed") {
			t.Errorf("status leaks error text: %s", body)
		}
	})
}

func TestProxyStatusEndpointIsHardened(t *testing.T) {
	token := randomTestToken(t)
	m := &recordingManager{}
	handler := newHandlerWithSyncer(m, newAuthConfig(token, true), newProxySyncer(context.Background(), m))

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, newLocalRequest(http.MethodGet, "/proxy/status", ""))
	assertUnauthorized(t, rec, m)

	req := newLocalRequest(http.MethodGet, "/proxy/status", "")
	req.Header.Set("Authorization", "Bearer "+token)
	req.Host = "evil.example:9000"
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	assertRejected(t, rec, m, http.StatusForbidden, forbiddenBody)

	req = newLocalRequest(http.MethodGet, "/proxy/status", "")
	req.Header.Set("Authorization", "Bearer "+token)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("authenticated status = %d, want 200", rec.Code)
	}
}

// TestServerSharesSyncer pins that newServer serves the syncer main runs:
// a triggered change is visible through GET /proxy/status.
func TestServerSharesSyncer(t *testing.T) {
	f := newFakeReconciler()
	s := newTestSyncer(f)
	server := newServer(defaultListenAddr(), 0, f, authDisabled(), s)

	rec := httptest.NewRecorder()
	server.Handler.ServeHTTP(rec, newLocalRequest(http.MethodPost, "/apps/demo/stop", ""))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"proxy_sync":"synced"`) {
		t.Fatalf("stop = %d %s", rec.Code, rec.Body.String())
	}

	fields, _ := getProxyStatus(t, server.Handler)
	if got := string(fields["last_trigger"]); got != `"stop"` {
		t.Errorf("last_trigger = %s, want \"stop\"", got)
	}
}

// noChecker is the readiness reported by managers without a readiness
// checker (M8: deploy, start and restart add these keys).
var noChecker = map[string]string{"readiness": "unknown", "readiness_reason": "checker_unavailable"}

func withNoChecker(fields map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range fields {
		out[k] = v
	}
	for k, v := range noChecker {
		out[k] = v
	}
	return out
}

// lifecycleRequests are the change endpoints that trigger proxy sync,
// with their unchanged success fields plus the additive readiness keys.
var lifecycleRequests = []struct {
	name   string
	method string
	path   string
	body   string
	status int
	want   map[string]string
}{
	{"deploy", http.MethodPost, "/deploy", securityValidSpec, http.StatusCreated,
		withNoChecker(map[string]string{"status": "deployed", "app": "demo", "container_id": "cid-demo"})},
	{"stop", http.MethodPost, "/apps/demo/stop", "", http.StatusOK,
		map[string]string{"status": "stopped", "container_id": "demo"}},
	{"start", http.MethodPost, "/apps/demo/start", "", http.StatusOK,
		withNoChecker(map[string]string{"status": "running", "container_id": "demo"})},
	{"restart", http.MethodPost, "/apps/demo/restart", "", http.StatusOK,
		withNoChecker(map[string]string{"status": "restarted", "container_id": "demo"})},
	{"delete", http.MethodDelete, "/apps/demo", "", http.StatusOK,
		map[string]string{"status": "deleted", "container_id": "demo"}},
}

func TestLifecycleResponsesReportProxySync(t *testing.T) {
	scenarios := []struct {
		name    string
		manager func() AppManager
		busy    bool // another attempt holds the semaphore
		want    proxySyncOutcome
	}{
		{"synced", func() AppManager {
			return newFakeReconciler(fakeStep{result: atlasdocker.ProxyReconcileResult{Changed: true}})
		}, false, proxySyncSynced},
		{"unchanged", func() AppManager {
			return newFakeReconciler(fakeStep{result: atlasdocker.ProxyReconcileResult{}})
		}, false, proxySyncUnchanged},
		{"failed", func() AppManager {
			return newFakeReconciler(fakeStep{err: errors.New(secretProxyDetail)})
		}, false, proxySyncFailed},
		{"deferred", func() AppManager { return newFakeReconciler() }, true, proxySyncDeferred},
		{"unavailable", func() AppManager { return &mockAppManager{deployedID: "cid-demo"} }, false, proxySyncUnavailable},
	}

	for _, req := range lifecycleRequests {
		for _, sc := range scenarios {
			t.Run(req.name+"/"+sc.name, func(t *testing.T) {
				manager := sc.manager()
				s := newTestSyncer(manager)
				if sc.busy {
					s.sem <- struct{}{}
					defer func() { <-s.sem }()
				}

				rec := httptest.NewRecorder()
				newHandlerWithSyncer(manager, authDisabled(), s).
					ServeHTTP(rec, newLocalRequest(req.method, req.path, req.body))

				if rec.Code != req.status {
					t.Fatalf("status = %d, want %d (body %q)", rec.Code, req.status, rec.Body.String())
				}

				var body map[string]string
				if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
					t.Fatalf("decode %q: %v", rec.Body.String(), err)
				}

				want := map[string]string{"proxy_sync": string(sc.want)}
				for k, v := range req.want {
					want[k] = v
				}
				if len(body) != len(want) {
					t.Errorf("body = %v, want %v", body, want)
				}
				for k, v := range want {
					if body[k] != v {
						t.Errorf("%s = %q, want %q (body %v)", k, body[k], v, body)
					}
				}
				if strings.Contains(rec.Body.String(), "SECRET") {
					t.Errorf("response leaks error text: %s", rec.Body.String())
				}
			})
		}
	}
}

func readStreamEvents(t *testing.T, r io.Reader) []atlasdocker.DeployEvent {
	t.Helper()

	var events []atlasdocker.DeployEvent
	decoder := json.NewDecoder(r)
	for {
		var event atlasdocker.DeployEvent
		err := decoder.Decode(&event)
		if err == io.EOF {
			return events
		}
		if err != nil {
			t.Fatalf("decode stream event: %v", err)
		}
		events = append(events, event)
	}
}

func TestDeployStreamReportsProxySyncBeforeSuccess(t *testing.T) {
	scenarios := []struct {
		name    string
		manager func() AppManager
		busy    bool
		want    string
	}{
		{"synced", func() AppManager {
			return newFakeReconciler(fakeStep{result: atlasdocker.ProxyReconcileResult{Changed: true}})
		}, false, "Proxy routes synchronized"},
		{"unchanged", func() AppManager {
			return newFakeReconciler(fakeStep{result: atlasdocker.ProxyReconcileResult{}})
		}, false, "Proxy routes already up to date"},
		{"failed", func() AppManager {
			return newFakeReconciler(fakeStep{err: errors.New(secretProxyDetail)})
		}, false, "Proxy sync failed; it will be retried automatically"},
		{"deferred", func() AppManager { return newFakeReconciler() }, true,
			"Proxy sync deferred; it will be retried automatically"},
		{"unavailable", func() AppManager { return &streamingTestManager{} }, false, "Proxy sync unavailable"},
	}

	allowedTypes := []string{"progress", "error", "success"}

	for _, sc := range scenarios {
		t.Run(sc.name, func(t *testing.T) {
			manager := sc.manager()
			s := newTestSyncer(manager)
			if sc.busy {
				s.sem <- struct{}{}
				defer func() { <-s.sem }()
			}

			rec := httptest.NewRecorder()
			newHandlerWithSyncer(manager, authDisabled(), s).
				ServeHTTP(rec, newLocalRequest(http.MethodPost, "/deploy/stream", securityValidSpec))

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d (body %q)", rec.Code, rec.Body.String())
			}

			events := readStreamEvents(t, rec.Body)
			if len(events) < 3 {
				t.Fatalf("events = %+v, want at least 3", events)
			}

			proxyEvents := 0
			for _, e := range events {
				if !slices.Contains(allowedTypes, e.Type) {
					t.Errorf("event type %q is not one the CLI accepts", e.Type)
				}
				if e.Type == "error" {
					t.Errorf("unexpected error event %+v", e)
				}
				if e.Stage == "proxy" {
					proxyEvents++
				}
			}
			if proxyEvents != 1 {
				t.Errorf("proxy events = %d, want 1", proxyEvents)
			}

			proxy, last := events[len(events)-2], events[len(events)-1]
			if proxy != (atlasdocker.DeployEvent{Type: "progress", Stage: "proxy", Message: sc.want}) {
				t.Errorf("event before success = %+v, want proxy progress %q", proxy, sc.want)
			}
			if last.Type != "success" || last.ContainerID == "" {
				t.Errorf("last event = %+v, want success with container ID", last)
			}
			if strings.Contains(rec.Body.String(), "SECRET") {
				t.Errorf("stream leaks error text: %s", rec.Body.String())
			}
		})
	}
}

// TestProxySyncerShutdownCancelIsNotAFailure checks that an attempt cut
// short by controller shutdown does not count as a proxy failure.
func TestProxySyncerShutdownCancelIsNotAFailure(t *testing.T) {
	rec := newFakeReconciler(fakeStep{err: fmt.Errorf("reconcile: %w", context.Canceled)})
	s := newTestSyncer(rec)

	parent, cancel := context.WithCancel(context.Background())
	cancel()

	outcome, err := s.attempt(parent, "periodic")
	if outcome != proxySyncFailed || !errors.Is(err, context.Canceled) {
		t.Fatalf("attempt = (%q, %v), want failed with context.Canceled", outcome, err)
	}

	status := s.Status()
	if status.ConsecutiveFailures != 0 {
		t.Errorf("consecutive_failures = %d, want 0 after a shutdown cancel", status.ConsecutiveFailures)
	}
	if status.LastErrorClass != proxyErrNone {
		t.Errorf("last_error_class = %q, want empty after a shutdown cancel", status.LastErrorClass)
	}
}
