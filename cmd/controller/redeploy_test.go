package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	atlasdocker "github.com/rizkyagungnurbaskoro/atlas/internal/docker"
)

// Redeploy and rollback handlers (M9, ADR-0009) against a scripted,
// goroutine-safe fake manager. No Docker.

const (
	rdCandidateID = "cid-new"
	rdPreviousID  = "cid-old"
	rdSecret      = "SECRET-redeploy-detail"
	// rdPreviousFullID is the previous version's full container ID.
	rdPreviousFullID = "3333333333333333333333333333333333333333333333333333333333333333"
	// rdCurrentFullID is the current version's full container ID.
	rdCurrentFullID = "4444444444444444444444444444444444444444444444444444444444444444"
	// rdOtherFullID is the full container ID of the unrelated app "other".
	rdOtherFullID = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
)

// rdContainers is what the fake's InspectApp reports, by full ID or ID
// prefix, like Docker resolves a reference.
var rdContainers = []atlasdocker.AppDetail{
	{ID: rdCurrentFullID, Name: "/demo", State: "running", Running: true},
	{ID: rdPreviousFullID, Name: "/demo_previous", State: "exited"},
	{ID: rdOtherFullID, Name: "/other", State: "running", Running: true},
}

type redeployControllerFake struct {
	*mockAppManager

	// beginEvents are reported before BeginRedeploy returns beginErr.
	beginEvents []atlasdocker.DeployEvent
	beginErr    error
	// readiness maps a container ID to its readiness result.
	readiness map[string]atlasdocker.ReadinessResult
	// blockCandidate makes WaitForReady on the candidate wait for ctx.
	blockCandidate bool
	gateStarted    chan struct{}
	// beginBlock, when set, makes BeginRedeploy wait for it to close.
	beginBlock   chan struct{}
	beginStarted chan struct{}

	commitErr      error
	rollbackErr    error
	rollbackApp    atlasdocker.RollbackResult
	rollbackAppErr error
	incomplete     []atlasdocker.IncompleteRedeploy

	mu sync.Mutex
	// calls records the order of manager calls.
	calls []string
	// rollbackCtxErr is ctx.Err() seen by RollbackRedeploy.
	rollbackCtxErr error
}

func newRedeployControllerFake() *redeployControllerFake {
	return &redeployControllerFake{
		mockAppManager: &mockAppManager{},
		readiness: map[string]atlasdocker.ReadinessResult{
			rdCandidateID: {Status: atlasdocker.ReadinessReady},
			rdPreviousID:  {Status: atlasdocker.ReadinessReady},
		},
		gateStarted:  make(chan struct{}),
		beginStarted: make(chan struct{}, 16),
		rollbackApp:  atlasdocker.RollbackResult{App: "demo", ContainerID: rdPreviousID, RemovedContainerID: rdCandidateID},
	}
}

func (f *redeployControllerFake) record(call string) {
	f.mu.Lock()
	f.calls = append(f.calls, call)
	f.mu.Unlock()
}

func (f *redeployControllerFake) callLog() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func (f *redeployControllerFake) handle() atlasdocker.RedeployHandle {
	return atlasdocker.RedeployHandle{
		App: "demo", CandidateID: rdCandidateID, PreviousID: rdPreviousID, PreviousWasRunning: true,
	}
}

func (f *redeployControllerFake) BeginRedeploy(
	ctx context.Context,
	spec atlasdocker.DeploySpec,
	reporter atlasdocker.ProgressReporter,
) (atlasdocker.RedeployHandle, error) {
	f.record("begin " + spec.Name)
	f.beginStarted <- struct{}{}
	if f.beginBlock != nil {
		<-f.beginBlock
	}
	for _, e := range f.beginEvents {
		reporter(e)
	}
	if f.beginErr != nil {
		return f.handle(), f.beginErr
	}
	reporter(atlasdocker.DeployEvent{Type: "progress", Stage: "container", Message: "Container started: " + spec.Name})
	return f.handle(), nil
}

func (f *redeployControllerFake) CommitRedeploy(ctx context.Context, h atlasdocker.RedeployHandle) error {
	f.record("commit " + h.PreviousID)
	return f.commitErr
}

func (f *redeployControllerFake) RollbackRedeploy(
	ctx context.Context,
	h atlasdocker.RedeployHandle,
	reporter atlasdocker.ProgressReporter,
) error {
	f.mu.Lock()
	f.calls = append(f.calls, "rollback "+h.CandidateID)
	f.rollbackCtxErr = ctx.Err()
	f.mu.Unlock()
	if reporter != nil {
		reporter(atlasdocker.DeployEvent{Type: "progress", Stage: "rollback", Message: "Removing new version: demo"})
	}
	return f.rollbackErr
}

func (f *redeployControllerFake) RollbackApp(ctx context.Context, app string) (atlasdocker.RollbackResult, error) {
	f.record("rollback-app " + app)
	return f.rollbackApp, f.rollbackAppErr
}

func (f *redeployControllerFake) IncompleteRedeploys(ctx context.Context) ([]atlasdocker.IncompleteRedeploy, error) {
	f.record("incomplete")
	return f.incomplete, nil
}

func (f *redeployControllerFake) WaitForReady(
	ctx context.Context,
	id string,
	opts atlasdocker.ReadinessOptions,
) atlasdocker.ReadinessResult {
	f.record("ready " + id)
	if id == rdCandidateID && f.blockCandidate {
		close(f.gateStarted)
		<-ctx.Done()
		return atlasdocker.ReadinessResult{Status: atlasdocker.ReadinessUnknown, Reason: atlasdocker.ReadinessReasonCanceled, Err: ctx.Err()}
	}
	return f.readiness[id]
}

func (f *redeployControllerFake) ReconcileProxyConfig(ctx context.Context) (atlasdocker.ProxyReconcileResult, error) {
	f.record("reconcile")
	return atlasdocker.ProxyReconcileResult{Changed: true}, nil
}

// DeleteApp behaves like the real manager for the previous version: by
// its full ID it is refused (only <name>_previous may manage it).
func (f *redeployControllerFake) DeleteApp(ctx context.Context, id string) error {
	f.record("delete " + id)
	if id == rdPreviousFullID {
		return fmt.Errorf("%w: %w", atlasdocker.ErrConflict, atlasdocker.ErrPreviousByNameOnly)
	}
	return nil
}

func (f *redeployControllerFake) StopApp(ctx context.Context, id string) error {
	f.record("stop " + id)
	return nil
}

func (f *redeployControllerFake) StartApp(ctx context.Context, id string) error {
	f.record("start " + id)
	return nil
}

func (f *redeployControllerFake) RestartApp(ctx context.Context, id string) error {
	f.record("restart " + id)
	return nil
}

// InspectApp resolves a full ID or a unique ID prefix in rdContainers;
// any other reference is answered by the embedded mock.
func (f *redeployControllerFake) InspectApp(ctx context.Context, id string) (*atlasdocker.AppDetail, error) {
	f.record("inspect " + id)
	var match *atlasdocker.AppDetail
	for i := range rdContainers {
		if strings.HasPrefix(rdContainers[i].ID, id) {
			if match != nil {
				return nil, atlasdocker.ErrNotFound
			}
			d := rdContainers[i]
			match = &d
		}
	}
	if match != nil {
		return match, nil
	}
	return f.mockAppManager.InspectApp(ctx, id)
}

func (f *redeployControllerFake) DeployFromSpecWithProgress(
	ctx context.Context,
	spec atlasdocker.DeploySpec,
	reporter atlasdocker.ProgressReporter,
) (string, error) {
	f.record("deploy-stream " + spec.Name)
	return "cid-deploy", nil
}

func (f *redeployControllerFake) DeployFromSpec(ctx context.Context, spec atlasdocker.DeploySpec) (string, error) {
	f.record("deploy " + spec.Name)
	return "cid-deploy", nil
}

var (
	_ RedeployAppManager = (*redeployControllerFake)(nil)
	_ ReadinessChecker   = (*redeployControllerFake)(nil)
	_ ProxyReconciler    = (*redeployControllerFake)(nil)
)

func serveRedeploy(t *testing.T, f *redeployControllerFake, body string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	newHandlerWithSyncer(f, authDisabled(), newTestSyncer(f)).
		ServeHTTP(rec, newLocalRequest(http.MethodPost, "/redeploy/stream", body))
	return rec
}

func eventLines(events []atlasdocker.DeployEvent) []string {
	out := make([]string, 0, len(events))
	for _, e := range events {
		out = append(out, e.Type+"/"+e.Stage+": "+e.Message)
	}
	return out
}

// assertNDJSONTypes checks that only the existing event types are used
// and that exactly one final event ends the stream.
func assertNDJSONTypes(t *testing.T, events []atlasdocker.DeployEvent) {
	t.Helper()
	for i, e := range events {
		switch e.Type {
		case "progress":
		case "error", "success":
			if i != len(events)-1 {
				t.Errorf("final event %d of %d: %+v", i, len(events), e)
			}
		default:
			t.Errorf("event type %q is not progress, error or success", e.Type)
		}
	}
	if len(events) == 0 || events[len(events)-1].Type == "progress" {
		t.Errorf("stream has no final event: %q", eventLines(events))
	}
}

func TestRedeployStreamSuccess(t *testing.T) {
	f := newRedeployControllerFake()
	rec := serveRedeploy(t, f, securityValidSpec)

	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/x-ndjson" {
		t.Fatalf("status = %d, Content-Type %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	events := readStreamEvents(t, rec.Body)
	assertNDJSONTypes(t, events)

	want := []string{
		"progress/container: Container started: demo",
		"progress/readiness: Waiting for application readiness (timeout 30s)",
		"progress/readiness: Application is ready",
		"progress/redeploy: Previous version removed",
		"progress/proxy: Proxy routes synchronized",
		"success/redeploy: Application redeployed successfully",
	}
	if got := eventLines(events); !reflect.DeepEqual(got, want) {
		t.Errorf("events:\n got %q\nwant %q", got, want)
	}
	last := events[len(events)-1]
	if last.ContainerID != rdCandidateID || last.PreviousContainerID != rdPreviousID ||
		last.Readiness != "ready" || last.ReadinessReason != "" || last.Rollback != "" {
		t.Errorf("success event = %+v", last)
	}

	// The proxy is reconciled only after the commit.
	wantCalls := []string{"begin demo", "ready " + rdCandidateID, "commit " + rdPreviousID, "reconcile"}
	if got := f.callLog(); !reflect.DeepEqual(got, wantCalls) {
		t.Errorf("calls = %q, want %q", got, wantCalls)
	}
}

func TestRedeployStreamCommitFailureIsStillSuccess(t *testing.T) {
	f := newRedeployControllerFake()
	f.commitErr = errors.New(rdSecret)
	rec := serveRedeploy(t, f, securityValidSpec)

	events := readStreamEvents(t, rec.Body)
	assertNDJSONTypes(t, events)
	if last := events[len(events)-1]; last.Type != "success" {
		t.Fatalf("last event = %+v, want success", last)
	}
	warning := events[len(events)-3]
	if warning.Stage != "redeploy" ||
		warning.Message != "Warning: previous version kept; remove it with: atlas apps delete demo_previous --yes" {
		t.Errorf("warning event = %+v", warning)
	}
	if strings.Contains(rec.Body.String(), rdSecret) {
		t.Error("response contains raw error text")
	}
}

// TestRedeployStreamRollsBackUnlessReady pins the strict gate: every
// result other than ready rolls back, and the previous version is never
// committed.
func TestRedeployStreamRollsBackUnlessReady(t *testing.T) {
	for _, tc := range readinessCases {
		if tc.result.Status == atlasdocker.ReadinessReady {
			continue
		}
		t.Run(tc.name, func(t *testing.T) {
			f := newRedeployControllerFake()
			result := tc.result
			result.Err = errors.New(rdSecret)
			f.readiness[rdCandidateID] = result

			rec := serveRedeploy(t, f, securityValidSpec)
			events := readStreamEvents(t, rec.Body)
			assertNDJSONTypes(t, events)

			want := []string{
				"progress/container: Container started: demo",
				"progress/readiness: Waiting for application readiness (timeout 30s)",
				"progress/readiness: " + tc.message,
				"progress/rollback: New version did not pass the readiness check; rolling back",
				"progress/rollback: Removing new version: demo",
				"progress/readiness: Previous version: Application is ready",
				"progress/proxy: Proxy routes synchronized",
				"error/rollback: Redeploy failed; the previous version was restored",
			}
			if got := eventLines(events); !reflect.DeepEqual(got, want) {
				t.Errorf("events:\n got %q\nwant %q", got, want)
			}
			last := events[len(events)-1]
			if last.Rollback != "restored" || last.Readiness != "ready" || last.ContainerID != rdPreviousID {
				t.Errorf("error event = %+v, want rollback restored with the previous version's readiness", last)
			}

			wantCalls := []string{
				"begin demo", "ready " + rdCandidateID, "rollback " + rdCandidateID,
				"ready " + rdPreviousID, "reconcile",
			}
			if got := f.callLog(); !reflect.DeepEqual(got, wantCalls) {
				t.Errorf("calls = %q, want %q", got, wantCalls)
			}
			if strings.Contains(rec.Body.String(), rdSecret) {
				t.Error("response contains raw error text")
			}
		})
	}
}

func TestRedeployStreamRollbackFailed(t *testing.T) {
	f := newRedeployControllerFake()
	f.readiness[rdCandidateID] = atlasdocker.ReadinessResult{Status: atlasdocker.ReadinessNotReady, Reason: atlasdocker.ReadinessReasonTimeout}
	f.rollbackErr = errors.New(rdSecret)

	rec := serveRedeploy(t, f, securityValidSpec)
	events := readStreamEvents(t, rec.Body)
	assertNDJSONTypes(t, events)

	last := events[len(events)-1]
	if last.Type != "error" || last.Stage != "rollback" || last.Rollback != "failed" ||
		last.Message != "Redeploy failed and the previous version was not restored; run: atlas apps rollback demo --yes" ||
		last.Readiness != "" || last.ContainerID != "" {
		t.Errorf("error event = %+v", last)
	}
	// The proxy is still reconciled: the containers changed.
	if got := f.callLog(); got[len(got)-1] != "reconcile" {
		t.Errorf("calls = %q, want a final reconcile", got)
	}
	if strings.Contains(rec.Body.String(), rdSecret) {
		t.Error("response contains raw error text")
	}
}

func TestRedeployStreamPreconditionStatuses(t *testing.T) {
	precondition := func(err error) error {
		return &atlasdocker.RedeployError{Stage: atlasdocker.RedeployStagePrecondition, Rollback: atlasdocker.RollbackNotNeeded, Err: err}
	}
	tests := []struct {
		name       string
		err        error
		wantStatus int
		wantError  string
	}{
		{"missing", precondition(fmt.Errorf("%w: demo", atlasdocker.ErrNotFound)), http.StatusNotFound, "Not Found"},
		{"unmanaged", precondition(atlasdocker.ErrUnmanaged), http.StatusForbidden, "Forbidden"},
		{"previous exists", precondition(fmt.Errorf("%w: %w: demo", atlasdocker.ErrConflict, atlasdocker.ErrPreviousExists)),
			http.StatusConflict, msgPreviousExists},
		{"anonymous volume", precondition(fmt.Errorf("%w: %w: /data", atlasdocker.ErrConflict, atlasdocker.ErrAnonymousVolume)),
			http.StatusConflict, msgAnonymousVol},
		{"docker failure", precondition(errors.New(rdSecret)), http.StatusInternalServerError, "Internal Server Error"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newRedeployControllerFake()
			f.beginErr = tt.err
			rec := serveRedeploy(t, f, securityValidSpec)

			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d (body %q)", rec.Code, tt.wantStatus, rec.Body.String())
			}
			var body map[string]string
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body["error"] != tt.wantError {
				t.Errorf("body = %q, want error %q", rec.Body.String(), tt.wantError)
			}
			if got := f.callLog(); !reflect.DeepEqual(got, []string{"begin demo"}) {
				t.Errorf("calls = %q, want only begin (no readiness, rollback or sync)", got)
			}
		})
	}
}

func TestRedeployStreamRejectsBadRequests(t *testing.T) {
	for _, body := range []string{`{"name":`, `{} {}`, strings.Replace(securityValidSpec, `}`, `,"privileged":true}`, 1),
		strings.Replace(securityValidSpec, `"demo"`, `"Demo"`, 1)} {
		f := newRedeployControllerFake()
		rec := serveRedeploy(t, f, body)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("body %q: status = %d, want 400", body, rec.Code)
		}
		if calls := f.callLog(); len(calls) != 0 {
			t.Errorf("body %q: calls = %q, want none", body, calls)
		}
	}
}

func TestRedeployStreamFailureAfterStreamStarted(t *testing.T) {
	started := []atlasdocker.DeployEvent{{Type: "progress", Stage: "redeploy", Message: "Redeploying application: demo"}}

	t.Run("nothing changed", func(t *testing.T) {
		f := newRedeployControllerFake()
		f.beginEvents = started
		f.beginErr = &atlasdocker.RedeployError{
			Stage: atlasdocker.RedeployStagePrepare, Rollback: atlasdocker.RollbackNotNeeded,
			Err: fmt.Errorf("prepare image: %w: %s", atlasdocker.ErrImageNotFound, rdSecret),
		}
		rec := serveRedeploy(t, f, securityValidSpec)
		events := readStreamEvents(t, rec.Body)
		assertNDJSONTypes(t, events)

		want := []string{
			"progress/redeploy: Redeploying application: demo",
			"error/redeploy: Docker image not found in registry",
		}
		if got := eventLines(events); !reflect.DeepEqual(got, want) {
			t.Errorf("events:\n got %q\nwant %q", got, want)
		}
		if events[len(events)-1].Rollback != "" {
			t.Errorf("rollback = %q, want none", events[len(events)-1].Rollback)
		}
		if got := f.callLog(); !reflect.DeepEqual(got, []string{"begin demo"}) {
			t.Errorf("calls = %q, want only begin", got)
		}
		if strings.Contains(rec.Body.String(), rdSecret) {
			t.Error("response contains raw error text")
		}
	})

	for _, outcome := range []string{atlasdocker.RollbackRestored, atlasdocker.RollbackFailed} {
		t.Run("rolled back inside begin "+outcome, func(t *testing.T) {
			f := newRedeployControllerFake()
			f.beginEvents = started
			f.beginErr = &atlasdocker.RedeployError{
				Stage: atlasdocker.RedeployStageContainer, Rollback: outcome, Err: errors.New(rdSecret),
			}
			rec := serveRedeploy(t, f, securityValidSpec)
			events := readStreamEvents(t, rec.Body)
			assertNDJSONTypes(t, events)

			last := events[len(events)-1]
			if last.Type != "error" || last.Stage != "rollback" || last.Rollback != outcome {
				t.Errorf("last event = %+v, want error/rollback with %s", last, outcome)
			}
			calls := f.callLog()
			if calls[len(calls)-1] != "reconcile" {
				t.Errorf("calls = %q, want a final reconcile", calls)
			}
			for _, c := range calls {
				if strings.HasPrefix(c, "commit") || strings.HasPrefix(c, "rollback ") {
					t.Errorf("unexpected call %q after begin already rolled back", c)
				}
			}
			if strings.Contains(rec.Body.String(), rdSecret) {
				t.Error("response contains raw error text")
			}
		})
	}
}

// TestRedeployStreamClientDisconnectRollsBack disconnects during the
// readiness gate: SC3 fails, so the handler rolls back on a context
// that is not canceled and never commits.
func TestRedeployStreamClientDisconnectRollsBack(t *testing.T) {
	f := newRedeployControllerFake()
	f.blockCandidate = true

	handlerDone := make(chan struct{})
	handler := newHandlerWithSyncer(f, authDisabled(), newTestSyncer(f))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(handlerDone)
		handler.ServeHTTP(w, r)
	}))
	defer server.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL+"/redeploy/stream", strings.NewReader(securityValidSpec))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Host = "127.0.0.1:9000"

	resp, err := server.Client().Do(req)
	if err != nil {
		t.Fatalf("send request: %v", err)
	}
	defer resp.Body.Close()

	select {
	case <-f.gateStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("readiness gate did not start")
	}
	cancel()
	resp.Body.Close()

	select {
	case <-handlerDone:
	case <-time.After(5 * time.Second):
		t.Fatal("handler did not finish")
	}

	calls := f.callLog()
	if !contains(calls, "rollback "+rdCandidateID) {
		t.Fatalf("calls = %q, want a rollback", calls)
	}
	for _, c := range calls {
		if strings.HasPrefix(c, "commit") {
			t.Errorf("committed after a disconnect: %q", calls)
		}
	}
	f.mu.Lock()
	rbErr := f.rollbackCtxErr
	f.mu.Unlock()
	if rbErr != nil {
		t.Errorf("rollback ctx.Err() = %v, want a context that is not canceled", rbErr)
	}
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// TestAppLockRefusesConcurrentOperations holds a redeploy of demo
// inside BeginRedeploy and checks which other requests are refused.
func TestAppLockRefusesConcurrentOperations(t *testing.T) {
	f := newRedeployControllerFake()
	f.beginBlock = make(chan struct{})
	handler := newHandlerWithSyncer(f, authDisabled(), newTestSyncer(f))

	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, newLocalRequest(http.MethodPost, "/redeploy/stream", securityValidSpec))
		done <- rec
	}()
	select {
	case <-f.beginStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("redeploy did not start")
	}

	busy := []struct {
		method, path, body string
	}{
		{http.MethodPost, "/redeploy/stream", securityValidSpec},
		{http.MethodPost, "/deploy", securityValidSpec},
		{http.MethodPost, "/deploy/stream", securityValidSpec},
		{http.MethodPost, "/apps/demo/rollback", ""},
		{http.MethodPost, "/apps/demo/stop", ""},
		{http.MethodPost, "/apps/demo_previous/stop", ""},
		{http.MethodPost, "/apps/demo/start", ""},
		{http.MethodPost, "/apps/demo/restart", ""},
		{http.MethodDelete, "/apps/demo", ""},
		{http.MethodDelete, "/apps/demo_previous", ""},
	}
	for _, b := range busy {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, newLocalRequest(b.method, b.path, b.body))
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), msgAppBusy) {
			t.Errorf("%s %s = %d %q, want 409 busy", b.method, b.path, rec.Code, rec.Body.String())
		}
	}

	// Other apps (also by full container ID) and reads are not locked.
	free := []struct {
		method, path, body string
		want               int
	}{
		{http.MethodPost, "/deploy", strings.Replace(securityValidSpec, `"demo"`, `"other"`, 1), http.StatusCreated},
		{http.MethodPost, "/apps/other/stop", "", http.StatusOK},
		{http.MethodPost, "/apps/" + rdOtherFullID + "/stop", "", http.StatusOK},
		{http.MethodGet, "/apps/demo", "", http.StatusOK},
	}
	for _, fr := range free {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, newLocalRequest(fr.method, fr.path, fr.body))
		if rec.Code != fr.want {
			t.Errorf("%s %s = %d %q, want %d", fr.method, fr.path, rec.Code, rec.Body.String(), fr.want)
		}
	}

	close(f.beginBlock)
	select {
	case rec := <-done:
		if rec.Code != http.StatusOK {
			t.Errorf("held redeploy = %d", rec.Code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("held redeploy did not finish")
	}

	// The lock is released afterwards.
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, newLocalRequest(http.MethodPost, "/apps/demo/stop", ""))
	if rec.Code != http.StatusOK {
		t.Errorf("stop after the redeploy = %d %q, want 200", rec.Code, rec.Body.String())
	}
}

// TestAppLockParallelApps runs redeploys of different apps at once.
func TestAppLockParallelApps(t *testing.T) {
	f := newRedeployControllerFake()
	handler := newHandlerWithSyncer(f, authDisabled(), newTestSyncer(f))

	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			body := strings.Replace(securityValidSpec, `"demo"`, fmt.Sprintf(`"app-%d"`, i), 1)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, newLocalRequest(http.MethodPost, "/redeploy/stream", body))
			if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"type":"success"`) {
				t.Errorf("redeploy app-%d = %d %s", i, rec.Code, rec.Body.String())
			}
		}()
	}
	wg.Wait()
}

func TestAppLocker(t *testing.T) {
	l := newAppLocker()
	if !l.TryLock("a") || l.TryLock("a") || !l.TryLock("b") {
		t.Fatal("TryLock did not hold per-app locks")
	}
	l.Unlock("a")
	if !l.TryLock("a") {
		t.Error("TryLock after Unlock = false")
	}
}

func TestRollbackEndpoint(t *testing.T) {
	tests := []struct {
		name       string
		path       string
		err        error
		wantStatus int
		wantError  string
		wantCalls  []string
	}{
		{name: "restored", path: "/apps/demo/rollback", wantStatus: http.StatusOK,
			wantCalls: []string{"rollback-app demo", "ready " + rdPreviousID, "reconcile"}},
		{name: "no previous version", path: "/apps/demo/rollback", err: fmt.Errorf("%w: demo", atlasdocker.ErrNoPreviousVersion),
			wantStatus: http.StatusNotFound, wantError: msgNoPrevious, wantCalls: []string{"rollback-app demo"}},
		{name: "anomaly", path: "/apps/demo/rollback", err: fmt.Errorf("%w: %s", atlasdocker.ErrConflict, rdSecret),
			wantStatus: http.StatusConflict, wantError: "Conflict", wantCalls: []string{"rollback-app demo"}},
		{name: "previous name is not an app", path: "/apps/demo_previous/rollback",
			wantStatus: http.StatusNotFound, wantError: msgNoPrevious},
		{name: "container ID is not an app", path: "/apps/" + strings.Repeat("a", 64) + "/rollback",
			wantStatus: http.StatusNotFound, wantError: msgNoPrevious},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newRedeployControllerFake()
			f.rollbackAppErr = tt.err

			rec := httptest.NewRecorder()
			newHandlerWithSyncer(f, authDisabled(), newTestSyncer(f)).
				ServeHTTP(rec, newLocalRequest(http.MethodPost, tt.path, ""))

			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d (body %q)", rec.Code, tt.wantStatus, rec.Body.String())
			}
			var body map[string]string
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("decode body %q: %v", rec.Body.String(), err)
			}
			if tt.wantError != "" && body["error"] != tt.wantError {
				t.Errorf("error = %q, want %q", body["error"], tt.wantError)
			}
			if tt.wantStatus == http.StatusOK {
				want := map[string]string{
					"status":               "rolled_back",
					"container_id":         rdPreviousID,
					"removed_container_id": rdCandidateID,
					"proxy_sync":           "synced",
					"readiness":            "ready",
					"readiness_reason":     "",
				}
				if !reflect.DeepEqual(body, want) {
					t.Errorf("body = %v, want %v", body, want)
				}
			}
			if got := f.callLog(); !reflect.DeepEqual(got, tt.wantCalls) {
				t.Errorf("calls = %q, want %q", got, tt.wantCalls)
			}
			if strings.Contains(rec.Body.String(), rdSecret) {
				t.Error("response contains raw error text")
			}
		})
	}
}

func TestRedeployRoutesUnavailableWithoutSupport(t *testing.T) {
	m := &mockAppManager{}
	for _, path := range []string{"/redeploy/stream", "/apps/demo/rollback"} {
		body := ""
		if path == "/redeploy/stream" {
			body = securityValidSpec
		}
		rec := httptest.NewRecorder()
		newHandler(m, authDisabled()).ServeHTTP(rec, newLocalRequest(http.MethodPost, path, body))
		if rec.Code != http.StatusNotImplemented {
			t.Errorf("%s = %d, want 501", path, rec.Code)
		}
	}
}

func TestDeployRefusesWhilePreviousExists(t *testing.T) {
	m := &mockAppManager{err: fmt.Errorf("%w: %w: demo", atlasdocker.ErrConflict, atlasdocker.ErrPreviousExists)}
	rec := httptest.NewRecorder()
	newHandler(m, authDisabled()).ServeHTTP(rec, newLocalRequest(http.MethodPost, "/deploy", securityValidSpec))
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), msgPreviousExists) {
		t.Errorf("deploy = %d %q, want 409 with the previous-version message", rec.Code, rec.Body.String())
	}
}

func TestLogIncompleteRedeploys(t *testing.T) {
	logs := captureLog(t)
	f := newRedeployControllerFake()
	f.incomplete = []atlasdocker.IncompleteRedeploy{
		{App: "alpha", State: atlasdocker.RedeployStateRenamed, PreviousID: "p1"},
		{App: "beta", State: atlasdocker.RedeployStateCandidateRunning, PreviousID: "p2", CandidateID: "c2"},
		{App: "gamma", State: atlasdocker.RedeployStateAnomaly, PreviousID: "p3", CandidateID: "c3"},
	}

	logIncompleteRedeploys(context.Background(), f)

	out := logs.String()
	for _, want := range []string{
		"incomplete redeploy of alpha (state D2): restore the previous version with `atlas apps rollback alpha --yes`",
		"incomplete redeploy of beta (state D5): restore the previous version with `atlas apps rollback beta --yes`, " +
			"or keep the new one with `atlas apps delete beta_previous --yes`",
		"incomplete redeploy of gamma (state D7): changed outside Atlas",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("log lacks %q:\n%s", want, out)
		}
	}
	// Read-only: only the scan was called.
	if got := f.callLog(); !reflect.DeepEqual(got, []string{"incomplete"}) {
		t.Errorf("calls = %q, want only the scan", got)
	}
}

func TestDeployStreamPreviousExistsMessage(t *testing.T) {
	manager := &failingStreamingTestManager{
		failure: fmt.Errorf("%w: %w: application demo", atlasdocker.ErrConflict, atlasdocker.ErrPreviousExists),
	}
	rec := httptest.NewRecorder()
	newRouter(manager).ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/deploy/stream", strings.NewReader(securityValidSpec)))

	events := readStreamEvents(t, rec.Body)
	last := events[len(events)-1]
	if last.Type != "error" || last.Message != msgPreviousExists {
		t.Errorf("last event = %+v, want error %q", last, msgPreviousExists)
	}
}

func TestWriteAppErrorRedeploySentinels(t *testing.T) {
	tests := []struct {
		err        error
		wantStatus int
		wantError  string
	}{
		{fmt.Errorf("%w: demo", atlasdocker.ErrNoPreviousVersion), http.StatusNotFound, msgNoPrevious},
		{fmt.Errorf("%w: %w: demo", atlasdocker.ErrConflict, atlasdocker.ErrPreviousExists), http.StatusConflict, msgPreviousExists},
		{fmt.Errorf("%w: %w: /data", atlasdocker.ErrConflict, atlasdocker.ErrAnonymousVolume), http.StatusConflict, msgAnonymousVol},
		{fmt.Errorf("%w: %w", atlasdocker.ErrConflict, atlasdocker.ErrPreviousByNameOnly), http.StatusConflict, msgPreviousByName},
		{fmt.Errorf("%w: %w: demo", atlasdocker.ErrConflict, atlasdocker.ErrPreviousUnmanaged), http.StatusConflict, msgPreviousUnmanagedGeneric},
		{fmt.Errorf("%w: %w: application demo", atlasdocker.ErrConflict, atlasdocker.ErrTwoVersions), http.StatusConflict, msgTwoVersionsGeneric},
	}
	for _, tt := range tests {
		rec := httptest.NewRecorder()
		writeAppError(rec, tt.err)
		var body map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if rec.Code != tt.wantStatus || body["error"] != tt.wantError {
			t.Errorf("writeAppError(%v) = %d %q, want %d %q", tt.err, rec.Code, body["error"], tt.wantStatus, tt.wantError)
		}
		if strings.Contains(rec.Body.String(), "demo") || strings.Contains(rec.Body.String(), "/data") {
			t.Errorf("body %q leaks error detail", rec.Body.String())
		}
	}
}

// TestStartTwoVersionsMessage checks that a start or restart refused by
// I1 answers 409 with a fixed message naming the locked application and
// the rollback command.
func TestStartTwoVersionsMessage(t *testing.T) {
	for _, path := range []string{"/apps/web_previous/start", "/apps/web/start", "/apps/web_previous/restart", "/apps/web/restart"} {
		t.Run(path, func(t *testing.T) {
			m := &mockAppManager{err: fmt.Errorf("%w: %w: application web", atlasdocker.ErrConflict, atlasdocker.ErrTwoVersions)}
			rec := httptest.NewRecorder()
			newRouter(m).ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, nil))

			var body map[string]string
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			want := "Starting this container would run two versions of web; nothing changed; " +
				"restore the previous version with: atlas apps rollback web --yes"
			if rec.Code != http.StatusConflict || body["error"] != want {
				t.Errorf("POST %s = %d %q, want 409 %q", path, rec.Code, body["error"], want)
			}
		})
	}
}

// TestLifecycleByIDTakesAppLock holds a redeploy of demo and checks that
// lifecycle calls addressing demo or demo_previous by full container ID
// or ID prefix are refused as busy without any mutating manager call,
// while the redeploy goes on to commit. An ID resolves to its
// application before the lock is taken.
func TestLifecycleByIDTakesAppLock(t *testing.T) {
	f := newRedeployControllerFake()
	f.beginBlock = make(chan struct{})
	handler := newHandlerWithSyncer(f, authDisabled(), newTestSyncer(f))

	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, newLocalRequest(http.MethodPost, "/redeploy/stream", securityValidSpec))
		done <- rec
	}()
	select {
	case <-f.beginStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("redeploy did not start")
	}

	type request struct{ method, path string }
	var busy []request
	for _, ref := range []string{rdCurrentFullID, rdPreviousFullID, rdCurrentFullID[:12], rdPreviousFullID[:12]} {
		busy = append(busy,
			request{http.MethodDelete, "/apps/" + ref},
			request{http.MethodPost, "/apps/" + ref + "/stop"},
			request{http.MethodPost, "/apps/" + ref + "/start"},
			request{http.MethodPost, "/apps/" + ref + "/restart"},
		)
	}
	for _, b := range busy {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, newLocalRequest(b.method, b.path, ""))
		var body map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode %q: %v", rec.Body.String(), err)
		}
		if rec.Code != http.StatusConflict || body["error"] != msgAppBusy {
			t.Errorf("%s %s = %d %q, want 409 %q", b.method, b.path, rec.Code, body["error"], msgAppBusy)
		}
	}

	for _, call := range f.callLog() {
		op, _, _ := strings.Cut(call, " ")
		switch op {
		case "stop", "start", "restart", "delete":
			t.Errorf("mutating manager call %q while the app is locked", call)
		}
	}

	close(f.beginBlock)
	select {
	case rec := <-done:
		if !strings.Contains(rec.Body.String(), `"type":"success"`) {
			t.Errorf("redeploy = %s, want success", rec.Body.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("redeploy did not finish")
	}
}

// TestLifecycleByIDActsOnResolvedID checks the unlocked path: the
// reference is resolved, the operation addresses the full ID, the
// response echoes the reference as sent, and the manager's refusal to
// manage a previous version by ID is still mapped to 409.
func TestLifecycleByIDActsOnResolvedID(t *testing.T) {
	tests := []struct {
		name       string
		method     string
		path       string
		notFound   bool
		wantStatus int
		wantCalls  []string
		wantError  string
	}{
		{
			name: "stop by ID prefix", method: http.MethodPost, path: "/apps/" + rdCurrentFullID[:12] + "/stop",
			wantStatus: http.StatusOK,
			wantCalls:  []string{"inspect " + rdCurrentFullID[:12], "stop " + rdCurrentFullID, "reconcile"},
		},
		{
			name: "delete previous by full ID", method: http.MethodDelete, path: "/apps/" + rdPreviousFullID,
			wantStatus: http.StatusConflict, wantError: msgPreviousByName,
			wantCalls: []string{"inspect " + rdPreviousFullID, "delete " + rdPreviousFullID},
		},
		{
			name: "unknown ID", method: http.MethodPost, path: "/apps/" + strings.Repeat("9", 64) + "/stop",
			notFound: true, wantStatus: http.StatusNotFound,
			wantCalls: []string{"inspect " + strings.Repeat("9", 64)},
		},
		{
			// A hex-only name is also an ID prefix, so it is resolved.
			name: "hex name resolves", method: http.MethodPost, path: "/apps/4444/restart",
			wantStatus: http.StatusOK,
			wantCalls:  []string{"inspect 4444", "restart " + rdCurrentFullID, "reconcile"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newRedeployControllerFake()
			if tt.notFound {
				f.mockAppManager.err = atlasdocker.ErrNotFound
			}
			rec := httptest.NewRecorder()
			newHandlerWithSyncer(f, authDisabled(), newTestSyncer(f)).
				ServeHTTP(rec, newLocalRequest(tt.method, tt.path, ""))

			if rec.Code != tt.wantStatus {
				t.Fatalf("%s %s = %d %q, want %d", tt.method, tt.path, rec.Code, rec.Body.String(), tt.wantStatus)
			}
			var body map[string]string
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("decode %q: %v", rec.Body.String(), err)
			}
			if tt.wantError != "" && body["error"] != tt.wantError {
				t.Errorf("error = %q, want %q", body["error"], tt.wantError)
			}
			if tt.wantStatus == http.StatusOK {
				ref, _, _ := strings.Cut(strings.TrimPrefix(tt.path, "/apps/"), "/")
				if body["container_id"] != ref {
					t.Errorf("container_id = %q, want the reference as sent %q", body["container_id"], ref)
				}
			}
			var calls []string
			for _, c := range f.callLog() {
				if !strings.HasPrefix(c, "ready ") {
					calls = append(calls, c)
				}
			}
			if !reflect.DeepEqual(calls, tt.wantCalls) {
				t.Errorf("calls = %q, want %q", calls, tt.wantCalls)
			}
		})
	}
}

func TestRollbackEndpointRefusalMessages(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want string
	}{
		{"previous unmanaged", fmt.Errorf("%w: %w: demo", atlasdocker.ErrConflict, atlasdocker.ErrPreviousUnmanaged),
			"A container named demo_previous exists that Atlas does not manage; resolve it manually"},
		{"current unmanaged", &atlasdocker.RollbackRefusedError{Reason: atlasdocker.RollbackRefusedCurrentUnmanaged},
			"The container named demo is not an Atlas-managed version of this application; nothing changed; resolve it manually"},
		{"no distinct deploy ID", &atlasdocker.RollbackRefusedError{Reason: atlasdocker.RollbackRefusedNoDistinctDeployID},
			"The container named demo has no deploy ID distinct from the previous version; nothing changed; resolve it manually"},
		{"both running", &atlasdocker.RollbackRefusedError{Reason: atlasdocker.RollbackRefusedBothRunning},
			"Both versions exist and the previous one is running; nothing changed; resolve it manually"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newRedeployControllerFake()
			f.rollbackApp = atlasdocker.RollbackResult{}
			f.rollbackAppErr = tt.err

			rec := httptest.NewRecorder()
			newHandlerWithSyncer(f, authDisabled(), newTestSyncer(f)).
				ServeHTTP(rec, newLocalRequest(http.MethodPost, "/apps/demo/rollback", ""))

			var body map[string]string
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if rec.Code != http.StatusConflict || body["error"] != tt.want {
				t.Errorf("rollback = %d %q, want 409 %q", rec.Code, body["error"], tt.want)
			}
			// Nothing changed, so no proxy sync.
			if got := f.callLog(); !reflect.DeepEqual(got, []string{"rollback-app demo"}) {
				t.Errorf("calls = %q, want only the rollback", got)
			}
		})
	}
}

func TestRollbackEndpointSyncsAfterPartialChange(t *testing.T) {
	f := newRedeployControllerFake()
	f.rollbackApp = atlasdocker.RollbackResult{App: "demo", ContainerID: rdPreviousID, Changed: true}
	f.rollbackAppErr = errors.New(rdSecret)

	rec := httptest.NewRecorder()
	newHandlerWithSyncer(f, authDisabled(), newTestSyncer(f)).
		ServeHTTP(rec, newLocalRequest(http.MethodPost, "/apps/demo/rollback", ""))

	if rec.Code != http.StatusInternalServerError || strings.Contains(rec.Body.String(), rdSecret) {
		t.Errorf("rollback = %d %q, want 500 without detail", rec.Code, rec.Body.String())
	}
	if got := f.callLog(); !reflect.DeepEqual(got, []string{"rollback-app demo", "reconcile"}) {
		t.Errorf("calls = %q, want the rollback then a reconcile", got)
	}
}

func TestRedeployStreamUnmanagedPreviousMessage(t *testing.T) {
	f := newRedeployControllerFake()
	f.beginErr = &atlasdocker.RedeployError{
		Stage: atlasdocker.RedeployStagePrecondition, Rollback: atlasdocker.RollbackNotNeeded,
		Err: fmt.Errorf("%w: %w: application demo", atlasdocker.ErrConflict, atlasdocker.ErrPreviousUnmanaged),
	}
	rec := serveRedeploy(t, f, securityValidSpec)

	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if want := "A container named demo_previous exists that Atlas does not manage; resolve it manually"; rec.Code != http.StatusConflict || body["error"] != want {
		t.Errorf("redeploy = %d %q, want 409 %q", rec.Code, body["error"], want)
	}
}

// TestLifecycleRejectsSlashInReference checks that an escaped "/" in the
// container reference is refused before any lock or manager call, so it
// cannot bypass the per-app lock.
func TestLifecycleRejectsSlashInReference(t *testing.T) {
	f := newRedeployControllerFake()
	handler := newHandlerWithSyncer(f, authDisabled(), newTestSyncer(f))

	for _, tc := range []struct{ method, path string }{
		{http.MethodPost, "/apps/%2Fweb/stop"},
		{http.MethodPost, "/apps/%2Fweb/start"},
		{http.MethodPost, "/apps/%2Fweb/restart"},
		{http.MethodDelete, "/apps/%2Fweb"},
		{http.MethodGet, "/apps/%2Fweb/logs"},
		{http.MethodGet, "/apps/%2Fweb"},
		{http.MethodGet, "/apps/web%2F..%2F..%2Fsecret"},
		{http.MethodGet, "/apps/..%2F..%2Fcontainers"},
		{http.MethodDelete, "/apps/web%2F..%2Fother"},
	} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, newLocalRequest(tc.method, tc.path, ""))
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalid container reference") {
			t.Errorf("%s %s = %d %q, want 400 invalid container reference", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}
	if calls := f.callLog(); len(calls) != 0 {
		t.Errorf("manager calls = %v, want none", calls)
	}
}

// TestLifecycleLogQuotesReference checks that a reference carrying an
// encoded newline is logged quoted on one line, so it cannot forge a log
// entry.
func TestLifecycleLogQuotesReference(t *testing.T) {
	for _, tc := range []struct{ method, path string }{
		{http.MethodPost, "/apps/web%0Aforged%20entry/stop"},
		{http.MethodGet, "/apps/web%0Aforged%20entry/logs"},
		{http.MethodGet, "/apps/web%0Aforged%20entry"},
	} {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			logs := captureLog(t)
			m := &mockAppManager{err: atlasdocker.ErrNotFound}
			rec := httptest.NewRecorder()
			newRouter(m).ServeHTTP(rec, newLocalRequest(tc.method, tc.path, ""))

			if rec.Code != http.StatusNotFound {
				t.Fatalf("status = %d %q, want 404", rec.Code, rec.Body.String())
			}
			// Every line holding the attacker's text must be the one quoted
			// entry: an injected newline would put "forged" on a second line.
			out := logs.String()
			if got := logLinesContaining(out, "forged"); len(got) != 1 || !strings.Contains(got[0], `"web\nforged entry"`) {
				t.Errorf("log lines with the reference = %q, want one line with the quoted reference; full log %q", got, out)
			}
		})
	}
}
