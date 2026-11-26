package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	atlasdocker "github.com/rizkyagungnurbaskoro/atlas/internal/docker"
)

// Recovery paths of a redeploy (ADR-0009): shutdown during the readiness
// gate, proxy sync failures after a commit or rollback, and the startup
// scan's hints. Fake managers only; no Docker.

// failingProxyRedeployFake is a redeployControllerFake whose proxy
// reconcile always fails.
type failingProxyRedeployFake struct {
	*redeployControllerFake
}

func (f *failingProxyRedeployFake) ReconcileProxyConfig(ctx context.Context) (atlasdocker.ProxyReconcileResult, error) {
	f.record("reconcile")
	return atlasdocker.ProxyReconcileResult{}, errors.New(rdSecret + ": nginx -t failed")
}

var _ ProxyReconciler = (*failingProxyRedeployFake)(nil)

// slowRollbackRedeployFake is a redeployControllerFake whose post-gate
// rollback blocks until release is closed, like a rollback that outlives
// the shutdown bounds.
type slowRollbackRedeployFake struct {
	*redeployControllerFake
	rollbackStarted chan struct{}
	release         chan struct{}
	rollbackDone    chan struct{}
}

func (f *slowRollbackRedeployFake) RollbackRedeploy(
	ctx context.Context,
	h atlasdocker.RedeployHandle,
	reporter atlasdocker.ProgressReporter,
) error {
	defer close(f.rollbackDone)
	f.record("rollback " + h.CandidateID)
	close(f.rollbackStarted)
	<-f.release
	return nil
}

// openRedeployStream starts POST /redeploy/stream against a running
// server and returns a reader over its NDJSON events.
func openRedeployStream(t *testing.T, url string) (*bufio.Reader, func()) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*testWait)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url+"/redeploy/stream", strings.NewReader(securityValidSpec))
	if err != nil {
		cancel()
		t.Fatalf("build request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/x-ndjson")

	transport := &http.Transport{DisableKeepAlives: true}
	resp, err := (&http.Client{Transport: transport}).Do(req)
	if err != nil {
		cancel()
		t.Fatalf("redeploy stream: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		cancel()
		t.Fatalf("redeploy stream status = %d, want 200", resp.StatusCode)
	}
	return bufio.NewReader(resp.Body), func() {
		resp.Body.Close()
		transport.CloseIdleConnections()
		cancel()
	}
}

// drainEvents reads events until the stream ends.
func drainEvents(t *testing.T, r *bufio.Reader) []atlasdocker.DeployEvent {
	t.Helper()
	var events []atlasdocker.DeployEvent
	for {
		line, err := r.ReadBytes('\n')
		if err != nil {
			return events
		}
		var e atlasdocker.DeployEvent
		if err := json.Unmarshal(line, &e); err != nil {
			t.Fatalf("decode event %q: %v", line, err)
		}
		events = append(events, e)
	}
}

// TestRunServerShutdownDuringRedeployGateRollsBack sends SIGTERM (the
// runServer context) while the candidate is in the readiness gate. The
// drain start (or, at the latest, the forced close after its short drain)
// cancels the request, and the handler
// rolls back on a context that is not canceled, never commits, and
// still reconciles the proxy before runServer returns. The client never
// sees a success event.
func TestRunServerShutdownDuringRedeployGateRollsBack(t *testing.T) {
	f := newRedeployControllerFake()
	f.blockCandidate = true
	rs := startRunServer(t, f, forcedTimeouts, nil)

	events, closeStream := openRedeployStream(t, rs.url)
	defer closeStream()
	waitClosed(t, f.gateStarted, "the readiness gate")

	rs.shutdown()
	if err := rs.waitReturn(t); err != nil {
		t.Fatalf("runServer = %v, want nil", err)
	}

	// runServer waited for the handler, so the rollback has run.
	calls := f.callLog()
	if !contains(calls, "rollback "+rdCandidateID) {
		t.Fatalf("calls = %q, want a rollback of the candidate", calls)
	}
	for _, c := range calls {
		if strings.HasPrefix(c, "commit") {
			t.Fatalf("committed during shutdown: %q", calls)
		}
	}
	f.mu.Lock()
	rbErr := f.rollbackCtxErr
	f.mu.Unlock()
	if rbErr != nil {
		t.Errorf("rollback ctx.Err() = %v, want a context that is not canceled", rbErr)
	}
	// The containers changed, so the routes are reconciled before the
	// syncer is stopped (the startup sync may also appear earlier).
	rolledBack := false
	reconciled := false
	for _, c := range calls {
		switch {
		case c == "rollback "+rdCandidateID:
			rolledBack = true
		case c == "reconcile" && rolledBack:
			reconciled = true
		}
	}
	if !reconciled {
		t.Errorf("calls = %q, want a reconcile after the rollback", calls)
	}

	for _, e := range drainEvents(t, events) {
		if e.Type == "success" {
			t.Fatalf("stream reported success after shutdown: %+v", e)
		}
	}
}

// TestRunServerShutdownBoundsSlowRedeployRollback: a rollback that
// outlives the drain and handler-exit bounds does not hold the process;
// runServer returns once the bounds pass. The state it leaves is then
// reported by the startup scan (TestShutdownDuringGateLeavesScannableState
// in internal/docker, TestLogIncompleteRedeploysHintPerState here).
func TestRunServerShutdownBoundsSlowRedeployRollback(t *testing.T) {
	base := newRedeployControllerFake()
	base.blockCandidate = true
	f := &slowRollbackRedeployFake{
		redeployControllerFake: base,
		rollbackStarted:        make(chan struct{}),
		release:                make(chan struct{}),
		rollbackDone:           make(chan struct{}),
	}
	timeouts := shutdownTimeouts{drain: 50 * time.Millisecond, handlerExit: 100 * time.Millisecond, syncerStop: 100 * time.Millisecond}
	rs := startRunServer(t, f, timeouts, nil)
	// Registered after startRunServer, so it runs first: let the handler
	// finish so no goroutine outlives the test.
	t.Cleanup(func() {
		close(f.release)
		waitClosed(t, f.rollbackDone, "the rollback to return")
	})

	_, closeStream := openRedeployStream(t, rs.url)
	defer closeStream()
	waitClosed(t, base.gateStarted, "the readiness gate")

	start := time.Now()
	rs.shutdown()
	waitClosed(t, f.rollbackStarted, "the rollback to start")
	if err := rs.waitReturn(t); err != nil {
		t.Fatalf("runServer = %v, want nil", err)
	}
	if elapsed := time.Since(start); elapsed > testWait {
		t.Errorf("runServer returned after %s, want it bounded by the shutdown timeouts", elapsed)
	}
	select {
	case <-f.rollbackDone:
		t.Fatal("rollback finished before release; the bound was not exercised")
	default:
	}
	for _, c := range f.callLog() {
		if strings.HasPrefix(c, "commit") {
			t.Fatalf("committed during shutdown: %q", f.callLog())
		}
	}
}

// TestRedeployStreamProxySyncFailure: a proxy activation failure after
// the commit or after a rollback is reported on the stream (never hidden
// behind a plain success), names which version now serves, keeps the
// secret error detail out of the response, and is recorded in the
// syncer status so the periodic sync retries it.
func TestRedeployStreamProxySyncFailure(t *testing.T) {
	const proxyFailed = "progress/proxy: Proxy sync failed; it will be retried automatically"

	tests := []struct {
		name  string
		setup func(*redeployControllerFake)
		// wantType/wantRollback/wantContainer describe the final event.
		wantType      string
		wantRollback  string
		wantContainer string
		wantCalls     []string
	}{
		{
			name:          "after commit",
			wantType:      "success",
			wantContainer: rdCandidateID,
			wantCalls:     []string{"begin demo", "ready " + rdCandidateID, "commit " + rdPreviousID, "reconcile"},
		},
		{
			name: "after a restored rollback",
			setup: func(f *redeployControllerFake) {
				f.readiness[rdCandidateID] = atlasdocker.ReadinessResult{
					Status: atlasdocker.ReadinessNotReady, Reason: atlasdocker.ReadinessReasonTimeout,
				}
			},
			wantType:      "error",
			wantRollback:  atlasdocker.RollbackRestored,
			wantContainer: rdPreviousID,
			wantCalls: []string{
				"begin demo", "ready " + rdCandidateID, "rollback " + rdCandidateID, "ready " + rdPreviousID, "reconcile",
			},
		},
		{
			name: "after a failed rollback",
			setup: func(f *redeployControllerFake) {
				f.readiness[rdCandidateID] = atlasdocker.ReadinessResult{
					Status: atlasdocker.ReadinessNotReady, Reason: atlasdocker.ReadinessReasonTimeout,
				}
				f.rollbackErr = errors.New(rdSecret)
			},
			wantType:     "error",
			wantRollback: atlasdocker.RollbackFailed,
			wantCalls:    []string{"begin demo", "ready " + rdCandidateID, "rollback " + rdCandidateID, "reconcile"},
		},
		{
			name: "after a rollback inside begin",
			setup: func(f *redeployControllerFake) {
				f.beginEvents = []atlasdocker.DeployEvent{{Type: "progress", Stage: "redeploy", Message: "Redeploying application: demo"}}
				f.beginErr = &atlasdocker.RedeployError{
					Stage: atlasdocker.RedeployStageContainer, Rollback: atlasdocker.RollbackRestored, Err: errors.New(rdSecret),
				}
			},
			wantType:      "error",
			wantRollback:  atlasdocker.RollbackRestored,
			wantContainer: rdPreviousID,
			wantCalls:     []string{"begin demo", "ready " + rdPreviousID, "reconcile"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			base := newRedeployControllerFake()
			if tt.setup != nil {
				tt.setup(base)
			}
			f := &failingProxyRedeployFake{redeployControllerFake: base}
			syncer := newTestSyncer(f)

			rec := httptest.NewRecorder()
			newHandlerWithSyncer(f, authDisabled(), syncer).
				ServeHTTP(rec, newLocalRequest(http.MethodPost, "/redeploy/stream", securityValidSpec))

			events := readStreamEvents(t, rec.Body)
			assertNDJSONTypes(t, events)
			lines := eventLines(events)
			if len(lines) < 2 || lines[len(lines)-2] != proxyFailed {
				t.Errorf("events = %q, want %q right before the final event", lines, proxyFailed)
			}
			for _, l := range lines {
				if l == "progress/proxy: Proxy routes synchronized" {
					t.Errorf("events claim a synchronized proxy: %q", lines)
				}
			}

			last := events[len(events)-1]
			if last.Type != tt.wantType || last.Rollback != tt.wantRollback || last.ContainerID != tt.wantContainer {
				t.Errorf("final event = %+v, want type %s, rollback %q, container %q",
					last, tt.wantType, tt.wantRollback, tt.wantContainer)
			}
			if got := base.callLog(); !reflect.DeepEqual(got, tt.wantCalls) {
				t.Errorf("calls = %q, want %q", got, tt.wantCalls)
			}

			status := syncer.Status()
			if status.ConsecutiveFailures != 1 || status.LastErrorClass != proxyErrSyncFailed {
				t.Errorf("proxy status = %+v, want one sync_failed failure recorded for retry", status)
			}
			if strings.Contains(rec.Body.String(), rdSecret) {
				t.Error("response contains raw error text")
			}
		})
	}
}

// TestRollbackEndpointProxySyncFailure: a manual rollback that restored
// the previous version but could not activate the proxy routes answers
// 200 with proxy_sync "failed", not "synced".
func TestRollbackEndpointProxySyncFailure(t *testing.T) {
	f := &failingProxyRedeployFake{redeployControllerFake: newRedeployControllerFake()}
	syncer := newTestSyncer(f)

	rec := httptest.NewRecorder()
	newHandlerWithSyncer(f, authDisabled(), syncer).
		ServeHTTP(rec, newLocalRequest(http.MethodPost, "/apps/demo/rollback", ""))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %q)", rec.Code, rec.Body.String())
	}
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body %q: %v", rec.Body.String(), err)
	}
	if body["status"] != "rolled_back" || body["container_id"] != rdPreviousID || body["proxy_sync"] != string(proxySyncFailed) {
		t.Errorf("body = %v, want rolled_back of %s with proxy_sync failed", body, rdPreviousID)
	}
	if status := syncer.Status(); status.ConsecutiveFailures != 1 || status.LastErrorClass != proxyErrSyncFailed {
		t.Errorf("proxy status = %+v, want one sync_failed failure", status)
	}
	if strings.Contains(rec.Body.String(), rdSecret) {
		t.Error("response contains raw error text")
	}
}

// TestLogIncompleteRedeploysHintPerState pins the startup hint for every
// ADR-0009 state. Only D5 has a running new version, so only D5 offers
// keeping it; D2, D3, D4 and D6 suggest the rollback only (deleting
// <app>_previous there would discard the last working version); D7 is
// manual.
func TestLogIncompleteRedeploysHintPerState(t *testing.T) {
	rollbackOnly := func(state string) string {
		return "incomplete redeploy of demo (state " + state + "): restore the previous version with `atlas apps rollback demo --yes`"
	}
	both := func(state string) string {
		return rollbackOnly(state) + ", or keep the new one with `atlas apps delete demo_previous --yes`"
	}

	tests := []struct {
		state    string
		want     string
		noDelete bool
	}{
		{atlasdocker.RedeployStateRenamed, rollbackOnly("D2"), true},
		{atlasdocker.RedeployStateStopped, rollbackOnly("D3"), true},
		{atlasdocker.RedeployStateCandidateCreated, rollbackOnly("D4"), true},
		{atlasdocker.RedeployStateCandidateRunning, both("D5"), false},
		{atlasdocker.RedeployStateCandidateFailed, rollbackOnly("D6"), true},
		{atlasdocker.RedeployStateAnomaly,
			"incomplete redeploy of demo (state D7): changed outside Atlas; inspect demo and demo_previous manually", true},
	}

	for _, tt := range tests {
		t.Run(tt.state, func(t *testing.T) {
			logs := captureLog(t)
			f := newRedeployControllerFake()
			f.incomplete = []atlasdocker.IncompleteRedeploy{{App: "demo", State: tt.state, PreviousID: "p", CandidateID: "c"}}

			logIncompleteRedeploys(context.Background(), f)

			out := logs.String()
			if !strings.Contains(out, tt.want) {
				t.Errorf("log lacks %q:\n%s", tt.want, out)
			}
			if tt.noDelete && strings.Contains(out, "atlas apps delete") {
				t.Errorf("state %s suggests deleting the previous version:\n%s", tt.state, out)
			}
			if tt.state == atlasdocker.RedeployStateAnomaly && strings.Contains(out, "atlas apps rollback") {
				t.Errorf("state D7 suggests a rollback that would be refused:\n%s", out)
			}
			if got := f.callLog(); !reflect.DeepEqual(got, []string{"incomplete"}) {
				t.Errorf("calls = %q, want only the read-only scan", got)
			}
		})
	}
}

// failingScanFinder fails the startup scan.
type failingScanFinder struct{}

func (failingScanFinder) IncompleteRedeploys(ctx context.Context) ([]atlasdocker.IncompleteRedeploy, error) {
	return nil, errors.New("daemon unavailable")
}

// TestLogIncompleteRedeploysScanFailure: a failed scan is logged and
// does not stop startup.
func TestLogIncompleteRedeploysScanFailure(t *testing.T) {
	logs := captureLog(t)
	logIncompleteRedeploys(context.Background(), failingScanFinder{})
	if !strings.Contains(logs.String(), "check for incomplete redeploys: daemon unavailable") {
		t.Errorf("log = %q, want the scan failure", logs.String())
	}
}
