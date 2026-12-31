package main

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	atlasdocker "github.com/rizkyagungnurbaskoro/atlas/internal/docker"
)

// Controller shutdown during a redeploy (ADR-0005, ADR-0009 SC3): the
// drain start cancels redeploys that have not committed, so they roll
// back inside the shutdown budget; new redeploys are refused; manual
// rollbacks and deploys drain as before. Fake managers only; no Docker.
//
// The rollback itself is the manager's RollbackRedeploy, unchanged: R1
// removes the candidate (checked against its nonce) before R2 starts the
// previous version, so two versions never run, and no volume, label or
// nonce is touched (internal/docker redeploy tests pin that order).

// lockedLog is a goroutine-safe log sink.
type lockedLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *lockedLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *lockedLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

// captureLockedLog redirects the standard logger for the test.
func captureLockedLog(t *testing.T) *lockedLog {
	t.Helper()
	out := &lockedLog{}
	prevOut, prevFlags := log.Writer(), log.Flags()
	log.SetOutput(out)
	log.SetFlags(0)
	t.Cleanup(func() {
		log.SetOutput(prevOut)
		log.SetFlags(prevFlags)
	})
	return out
}

// longDrain never expires in a passing test: whatever finishes did so
// because the drain start canceled it, not the forced close.
var longDrain = shutdownTimeouts{drain: time.Minute, handlerExit: testWait, syncerStop: testWait}

func TestRunServerShutdownCancelsRedeployGateAtDrainStart(t *testing.T) {
	logs := captureLockedLog(t)
	f := newRedeployControllerFake()
	f.blockCandidate = true
	rs := startRunServer(t, f, longDrain, nil)

	stream, closeStream := openRedeployStream(t, rs.url)
	defer closeStream()
	waitClosed(t, f.gateStarted, "the readiness gate")

	start := time.Now()
	rs.shutdown()
	events := drainEvents(t, stream)
	if err := rs.waitReturn(t); err != nil {
		t.Fatalf("runServer = %v, want nil", err)
	}
	if elapsed := time.Since(start); elapsed >= testWait {
		t.Errorf("runServer returned after %s, want well before the %s drain timeout", elapsed, longDrain.drain)
	}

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

	if len(events) == 0 {
		t.Fatal("stream ended without events")
	}
	assertNDJSONTypes(t, events)
	last := events[len(events)-1]
	if last.Type != "error" || last.Stage != "rollback" || last.Rollback != atlasdocker.RollbackRestored {
		t.Errorf("final event = %+v, want error/rollback with rollback=restored", last)
	}
	if last.ContainerID != rdPreviousID {
		t.Errorf("final container_id = %q, want the previous version %q", last.ContainerID, rdPreviousID)
	}
	if !contains(eventLines(events), "progress/rollback: "+msgShutdownRollback) {
		t.Errorf("events = %q, want progress %q", eventLines(events), msgShutdownRollback)
	}
	if got := logs.String(); !strings.Contains(got, "redeploy of demo canceled by controller shutdown; rolling back") {
		t.Errorf("log = %q, want the shutdown cancellation", got)
	}
}

func TestRedeployRefusedWhileShuttingDown(t *testing.T) {
	f := newRedeployControllerFake()
	stopping, beginShutdown := context.WithCancel(context.Background())
	beginShutdown()
	handler := newHandlerReserving(f, authDisabled(), newTestSyncer(f), reservedHostPortsFor(defaultListenAddr(), 0), stopping)

	// The second request proves the refusal left the app lock free: a
	// held lock would answer 409 busy.
	for i := range 2 {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, newLocalRequest(http.MethodPost, "/redeploy/stream", securityValidSpec))

		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("request %d: status = %d, want 503 (body %q)", i, rec.Code, rec.Body.String())
		}
		var body map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("request %d: decode body %q: %v", i, rec.Body.String(), err)
		}
		if body["error"] != msgShuttingDown {
			t.Errorf("request %d: error = %q, want %q", i, body["error"], msgShuttingDown)
		}
	}
	if calls := f.callLog(); len(calls) != 0 {
		t.Errorf("calls = %q, want none", calls)
	}
}

// prepareBlockingFake blocks BeginRedeploy in the prepare stage (an
// image pull) until its context ends, then fails with nothing changed.
type prepareBlockingFake struct {
	*redeployControllerFake
	prepareStarted chan struct{}
}

func (f *prepareBlockingFake) BeginRedeploy(
	ctx context.Context,
	spec atlasdocker.DeploySpec,
	reporter atlasdocker.ProgressReporter,
) (atlasdocker.RedeployHandle, error) {
	f.record("begin " + spec.Name)
	reporter(atlasdocker.DeployEvent{Type: "progress", Stage: "redeploy", Message: "Redeploying application: " + spec.Name})
	close(f.prepareStarted)
	<-ctx.Done()
	return atlasdocker.RedeployHandle{}, &atlasdocker.RedeployError{
		Stage: atlasdocker.RedeployStagePrepare, Rollback: atlasdocker.RollbackNotNeeded, Err: ctx.Err(),
	}
}

func TestRedeployShutdownDuringPrepareReportsNothingChanged(t *testing.T) {
	tests := []struct {
		name        string
		shutdown    bool // cancel through stopping, else through the request
		wantMessage string
	}{
		{name: "controller shutdown", shutdown: true, wantMessage: msgRedeployShutdown},
		{name: "client gone", shutdown: false, wantMessage: "Redeploy canceled"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := &prepareBlockingFake{redeployControllerFake: newRedeployControllerFake(), prepareStarted: make(chan struct{})}
			stopping, beginShutdown := context.WithCancel(context.Background())
			defer beginShutdown()
			handler := newHandlerReserving(f, authDisabled(), newTestSyncer(f), reservedHostPortsFor(defaultListenAddr(), 0), stopping)

			reqCtx, cancelRequest := context.WithCancel(context.Background())
			defer cancelRequest()
			req := newLocalRequest(http.MethodPost, "/redeploy/stream", securityValidSpec).WithContext(reqCtx)
			rec := httptest.NewRecorder()

			done := make(chan struct{})
			go func() {
				defer close(done)
				handler.ServeHTTP(rec, req)
			}()
			waitClosed(t, f.prepareStarted, "the prepare stage")
			if tt.shutdown {
				beginShutdown()
			} else {
				cancelRequest()
			}
			waitClosed(t, done, "the handler to return")

			events := readStreamEvents(t, rec.Body)
			assertNDJSONTypes(t, events)
			want := []string{
				"progress/redeploy: Redeploying application: demo",
				"error/redeploy: " + tt.wantMessage,
			}
			if got := eventLines(events); !reflect.DeepEqual(got, want) {
				t.Errorf("events:\n got %q\nwant %q", got, want)
			}
			if last := events[len(events)-1]; last.Rollback != "" {
				t.Errorf("rollback = %q, want none", last.Rollback)
			}
			if got := f.callLog(); !reflect.DeepEqual(got, []string{"begin demo"}) {
				t.Errorf("calls = %q, want only begin", got)
			}
		})
	}
}

// blockingRollbackAppFake blocks the manual rollback until release is
// closed or its context ends.
type blockingRollbackAppFake struct {
	*redeployControllerFake
	rollbackAppStarted chan struct{}
	release            chan struct{}
}

func (f *blockingRollbackAppFake) RollbackApp(ctx context.Context, app string) (atlasdocker.RollbackResult, error) {
	f.record("rollback-app " + app)
	close(f.rollbackAppStarted)
	select {
	case <-f.release:
		return f.rollbackApp, nil
	case <-ctx.Done():
		return atlasdocker.RollbackResult{}, ctx.Err()
	}
}

func TestRunServerShutdownDoesNotCancelManualRollback(t *testing.T) {
	base := newRedeployControllerFake()
	base.blockCandidate = true
	f := &blockingRollbackAppFake{
		redeployControllerFake: base,
		rollbackAppStarted:     make(chan struct{}),
		release:                make(chan struct{}),
	}
	rs := startRunServer(t, f, longDrain, nil)

	rollback := sendAsync(t, http.MethodPost, rs.url+"/apps/demo/rollback", "")
	waitClosed(t, f.rollbackAppStarted, "the manual rollback to reach the manager")

	// A redeploy of another app in its readiness gate shows when the
	// shutdown signal has reached the handlers.
	other := sendAsync(t, http.MethodPost, rs.url+"/redeploy/stream",
		strings.Replace(securityValidSpec, `"demo"`, `"other"`, 1))
	waitClosed(t, base.gateStarted, "the redeploy's readiness gate")

	rs.shutdown()
	if res := receiveResult(t, other); res.err != nil || !strings.Contains(res.body, msgShutdownRollback) {
		t.Fatalf("redeploy = %d %q %v, want it rolled back by the shutdown", res.status, res.body, res.err)
	}

	close(f.release)
	res := receiveResult(t, rollback)
	if res.err != nil || res.status != http.StatusOK || !strings.Contains(res.body, `"status":"rolled_back"`) {
		t.Fatalf("manual rollback = %d %q %v, want 200 rolled_back", res.status, res.body, res.err)
	}
	if err := rs.waitReturn(t); err != nil {
		t.Fatalf("runServer = %v, want nil", err)
	}
}

func TestNewServerShutdownSignalsRedeploys(t *testing.T) {
	serve := func(server *http.Server) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		server.Handler.ServeHTTP(rec, newLocalRequest(http.MethodPost, "/redeploy/stream", securityValidSpec))
		return rec
	}

	t.Run("Close alone", func(t *testing.T) {
		f := newRedeployControllerFake()
		server := newServer(defaultListenAddr(), 0, f, authDisabled(), newTestSyncer(f))
		if err := server.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		// Shutdown hooks run asynchronously; give a wrong one time to.
		time.Sleep(20 * time.Millisecond)

		rec := serve(server)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200: Close must not signal shutdown (body %q)", rec.Code, rec.Body.String())
		}
		events := readStreamEvents(t, rec.Body)
		if last := events[len(events)-1]; last.Type != "success" {
			t.Errorf("final event = %+v, want success", last)
		}
	})

	t.Run("Shutdown", func(t *testing.T) {
		f := newRedeployControllerFake()
		server := newServer(defaultListenAddr(), 0, f, authDisabled(), newTestSyncer(f))
		ctx, cancel := context.WithTimeout(context.Background(), testWait)
		defer cancel()
		if err := server.Shutdown(ctx); err != nil {
			t.Fatalf("Shutdown: %v", err)
		}

		// RegisterOnShutdown hooks run in their own goroutines.
		deadline := time.Now().Add(testWait)
		for {
			rec := serve(server)
			if rec.Code == http.StatusServiceUnavailable {
				if !strings.Contains(rec.Body.String(), msgShuttingDown) {
					t.Errorf("body = %q, want %q", rec.Body.String(), msgShuttingDown)
				}
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("status = %d after Shutdown, want 503", rec.Code)
			}
			// The redeploy ran: free its slot in the fake's buffered
			// channel so the next attempt cannot block on it.
			select {
			case <-f.beginStarted:
			default:
			}
			time.Sleep(5 * time.Millisecond)
		}
	})
}

// preconditionBlockingFake blocks BeginRedeploy before it reports
// anything and then fails with ctx.Err(), like a precondition inspect
// canceled by a shutdown that began after the handler's stopping check.
type preconditionBlockingFake struct {
	*redeployControllerFake
	beginEntered chan struct{}
}

func (f *preconditionBlockingFake) BeginRedeploy(
	ctx context.Context,
	spec atlasdocker.DeploySpec,
	reporter atlasdocker.ProgressReporter,
) (atlasdocker.RedeployHandle, error) {
	f.record("begin " + spec.Name)
	close(f.beginEntered)
	<-ctx.Done()
	return atlasdocker.RedeployHandle{}, ctx.Err()
}

func TestRedeployShutdownBeforeStreamAnswers503(t *testing.T) {
	f := &preconditionBlockingFake{redeployControllerFake: newRedeployControllerFake(), beginEntered: make(chan struct{})}
	stopping, beginShutdown := context.WithCancel(context.Background())
	defer beginShutdown()
	handler := newHandlerReserving(f, authDisabled(), newTestSyncer(f), reservedHostPortsFor(defaultListenAddr(), 0), stopping)

	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		handler.ServeHTTP(rec, newLocalRequest(http.MethodPost, "/redeploy/stream", securityValidSpec))
	}()
	waitClosed(t, f.beginEntered, "the precondition checks")
	beginShutdown()
	waitClosed(t, done, "the handler to return")

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503 (body %q)", rec.Code, rec.Body.String())
	}
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body %q: %v", rec.Body.String(), err)
	}
	if body["error"] != msgShuttingDown {
		t.Errorf("error = %q, want %q", body["error"], msgShuttingDown)
	}
	// Only the read-only precondition step ran: no commit, rollback,
	// stop, start, delete or proxy sync.
	if got := f.callLog(); !reflect.DeepEqual(got, []string{"begin demo"}) {
		t.Errorf("calls = %q, want only begin", got)
	}
}

// readyAfterShutdownFake's candidate becomes ready only after the
// redeploy's context was canceled: the race between a passing gate and
// beginShutdown.
type readyAfterShutdownFake struct {
	*redeployControllerFake
}

func (f *readyAfterShutdownFake) WaitForReady(
	ctx context.Context,
	id string,
	opts atlasdocker.ReadinessOptions,
) atlasdocker.ReadinessResult {
	f.record("ready " + id)
	if id == rdCandidateID {
		close(f.gateStarted)
		<-ctx.Done()
	}
	return atlasdocker.ReadinessResult{Status: atlasdocker.ReadinessReady}
}

var _ ReadinessChecker = (*readyAfterShutdownFake)(nil)

func TestRedeployGateReadyAfterShutdownRollsBack(t *testing.T) {
	f := &readyAfterShutdownFake{redeployControllerFake: newRedeployControllerFake()}
	stopping, beginShutdown := context.WithCancel(context.Background())
	defer beginShutdown()
	handler := newHandlerReserving(f, authDisabled(), newTestSyncer(f), reservedHostPortsFor(defaultListenAddr(), 0), stopping)

	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		handler.ServeHTTP(rec, newLocalRequest(http.MethodPost, "/redeploy/stream", securityValidSpec))
	}()
	waitClosed(t, f.gateStarted, "the readiness gate")
	beginShutdown()
	waitClosed(t, done, "the handler to return")

	calls := f.callLog()
	if !contains(calls, "rollback "+rdCandidateID) {
		t.Fatalf("calls = %q, want a rollback: SC3 fails once shutdown canceled the request", calls)
	}
	for _, c := range calls {
		if strings.HasPrefix(c, "commit") {
			t.Fatalf("committed a gate that became ready after shutdown began: %q", calls)
		}
	}
	events := readStreamEvents(t, rec.Body)
	assertNDJSONTypes(t, events)
	if !contains(eventLines(events), "progress/rollback: "+msgShutdownRollback) {
		t.Errorf("events = %q, want progress %q", eventLines(events), msgShutdownRollback)
	}
	if last := events[len(events)-1]; last.Type != "error" || last.Rollback != atlasdocker.RollbackRestored {
		t.Errorf("final event = %+v, want error with rollback=restored", last)
	}
}
