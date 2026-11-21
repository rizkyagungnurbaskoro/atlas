package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	atlasdocker "github.com/rizkyagungnurbaskoro/atlas/internal/docker"
)

// secretReadinessDetail marks readiness error text that must stay in
// the server log.
const secretReadinessDetail = "SECRET-readiness-detail"

// readinessFake is an AppManager with deploy progress, a readiness
// checker and a proxy reconciler. It records the call order and is
// goroutine-safe.
type readinessFake struct {
	*mockAppManager

	result  atlasdocker.ReadinessResult
	reports []string // sent through opts.Report before returning
	// block makes WaitForReady wait for ctx and report canceled.
	block    bool
	started  chan struct{}
	canceled chan struct{}

	mu       sync.Mutex
	calls    []string
	lastID   string
	lastOpts atlasdocker.ReadinessOptions
	deadline time.Duration // remaining time on the checker's ctx
	hasDL    bool
}

func newReadinessFake(result atlasdocker.ReadinessResult) *readinessFake {
	return &readinessFake{
		mockAppManager: &mockAppManager{deployedID: "cid-demo"},
		result:         result,
		started:        make(chan struct{}),
		canceled:       make(chan struct{}),
	}
}

func (f *readinessFake) record(call string) {
	f.mu.Lock()
	f.calls = append(f.calls, call)
	f.mu.Unlock()
}

func (f *readinessFake) callLog() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func (f *readinessFake) DeployFromSpec(ctx context.Context, spec atlasdocker.DeploySpec) (string, error) {
	f.record("deploy")
	return "cid-demo", nil
}

func (f *readinessFake) DeployFromSpecWithProgress(
	ctx context.Context,
	spec atlasdocker.DeploySpec,
	reporter atlasdocker.ProgressReporter,
) (string, error) {
	f.record("deploy")
	reporter(atlasdocker.DeployEvent{Type: "progress", Stage: "container", Message: "Container started: demo"})
	return "cid-demo", nil
}

func (f *readinessFake) StartApp(ctx context.Context, id string) error {
	f.record("start")
	return nil
}

func (f *readinessFake) RestartApp(ctx context.Context, id string) error {
	f.record("restart")
	return nil
}

func (f *readinessFake) StopApp(ctx context.Context, id string) error {
	f.record("stop")
	return nil
}

func (f *readinessFake) DeleteApp(ctx context.Context, id string) error {
	f.record("delete")
	return nil
}

func (f *readinessFake) WaitForReady(
	ctx context.Context,
	id string,
	opts atlasdocker.ReadinessOptions,
) atlasdocker.ReadinessResult {
	f.mu.Lock()
	f.calls = append(f.calls, "ready")
	f.lastID = id
	f.lastOpts = opts
	if dl, ok := ctx.Deadline(); ok {
		f.deadline, f.hasDL = time.Until(dl), true
	}
	f.mu.Unlock()

	for _, message := range f.reports {
		opts.Report(message)
	}

	if f.block {
		close(f.started)
		<-ctx.Done()
		close(f.canceled)
		return atlasdocker.ReadinessResult{
			Status: atlasdocker.ReadinessUnknown,
			Reason: atlasdocker.ReadinessReasonCanceled,
			Err:    ctx.Err(),
		}
	}
	return f.result
}

func (f *readinessFake) ReconcileProxyConfig(ctx context.Context) (atlasdocker.ProxyReconcileResult, error) {
	f.record("reconcile")
	return atlasdocker.ProxyReconcileResult{Changed: true}, nil
}

var (
	_ ReadinessChecker   = (*readinessFake)(nil)
	_ ProgressAppManager = (*readinessFake)(nil)
	_ ProxyReconciler    = (*readinessFake)(nil)
)

// sameReadinessOptions compares the comparable option fields.
func sameReadinessOptions(a, b atlasdocker.ReadinessOptions) bool {
	return a.Port == b.Port && a.Path == b.Path && a.Timeout == b.Timeout
}

// readinessCases covers every status and reason with its fixed message.
var readinessCases = []struct {
	name    string
	result  atlasdocker.ReadinessResult
	message string
}{
	{"ready", atlasdocker.ReadinessResult{Status: atlasdocker.ReadinessReady}, "Application is ready"},
	{"exited", atlasdocker.ReadinessResult{Status: atlasdocker.ReadinessNotReady, Reason: atlasdocker.ReadinessReasonExited, ExitCode: 3},
		"Application not ready: container exited (code 3)"},
	{"oom", atlasdocker.ReadinessResult{Status: atlasdocker.ReadinessNotReady, Reason: atlasdocker.ReadinessReasonOOMKilled, ExitCode: 137},
		"Application not ready: out of memory"},
	{"restarting", atlasdocker.ReadinessResult{Status: atlasdocker.ReadinessNotReady, Reason: atlasdocker.ReadinessReasonRestarting},
		"Application not ready: container is restarting"},
	{"unhealthy", atlasdocker.ReadinessResult{Status: atlasdocker.ReadinessNotReady, Reason: atlasdocker.ReadinessReasonUnhealthy},
		"Application not ready: health check reports unhealthy"},
	{"timeout", atlasdocker.ReadinessResult{Status: atlasdocker.ReadinessNotReady, Reason: atlasdocker.ReadinessReasonTimeout},
		"Application not ready: no HTTP response before the timeout"},
	{"http status", atlasdocker.ReadinessResult{Status: atlasdocker.ReadinessNotReady, Reason: atlasdocker.ReadinessReasonHTTPStatus, HTTPStatus: 503},
		"Application not ready: HTTP status 503"},
	{"proxy unavailable", atlasdocker.ReadinessResult{Status: atlasdocker.ReadinessUnknown, Reason: atlasdocker.ReadinessReasonProxyUnavailable},
		"Readiness unknown: proxy unavailable"},
	{"probe unavailable", atlasdocker.ReadinessResult{Status: atlasdocker.ReadinessUnknown, Reason: atlasdocker.ReadinessReasonProbeUnavailable},
		"Readiness unknown: HTTP probe unavailable in the proxy"},
	{"invalid metadata", atlasdocker.ReadinessResult{Status: atlasdocker.ReadinessUnknown, Reason: atlasdocker.ReadinessReasonInvalidRouteMetadata},
		"Readiness unknown: invalid routing metadata"},
	{"not on network", atlasdocker.ReadinessResult{Status: atlasdocker.ReadinessUnknown, Reason: atlasdocker.ReadinessReasonNotOnNetwork},
		"Readiness unknown: application has no atlas-network address"},
	{"docker unavailable", atlasdocker.ReadinessResult{Status: atlasdocker.ReadinessUnknown, Reason: atlasdocker.ReadinessReasonDockerUnavailable},
		"Readiness unknown: Docker unavailable"},
	{"canceled", atlasdocker.ReadinessResult{Status: atlasdocker.ReadinessUnknown, Reason: atlasdocker.ReadinessReasonCanceled},
		"Readiness unknown: check canceled"},
}

func TestDeployStreamReportsReadiness(t *testing.T) {
	for _, tc := range readinessCases {
		t.Run(tc.name, func(t *testing.T) {
			result := tc.result
			result.Err = errors.New(secretReadinessDetail)
			f := newReadinessFake(result)
			f.reports = []string{"Still waiting for application readiness (10s elapsed)"}

			rec := httptest.NewRecorder()
			newHandlerWithSyncer(f, authDisabled(), newTestSyncer(f)).
				ServeHTTP(rec, newLocalRequest(http.MethodPost, "/deploy/stream", securityValidSpec))

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d (body %q)", rec.Code, rec.Body.String())
			}
			events := readStreamEvents(t, rec.Body)

			want := []atlasdocker.DeployEvent{
				{Type: "progress", Stage: "deployment", Message: "Deployment accepted"},
				{Type: "progress", Stage: "container", Message: "Container started: demo"},
				{Type: "progress", Stage: "readiness", Message: "Waiting for application readiness (timeout 30s)"},
				{Type: "progress", Stage: "readiness", Message: "Still waiting for application readiness (10s elapsed)"},
				{Type: "progress", Stage: "readiness", Message: tc.message},
				{Type: "progress", Stage: "proxy", Message: "Proxy routes synchronized"},
				{
					Type: "success", Stage: "deployment", Message: "Application deployed successfully",
					ContainerID: "cid-demo", Readiness: string(tc.result.Status), ReadinessReason: tc.result.Reason,
				},
			}
			if !slices.Equal(events, want) {
				t.Fatalf("events:\n got %+v\nwant %+v", events, want)
			}

			// Readiness runs after the deploy and before the proxy sync.
			if calls := f.callLog(); !slices.Equal(calls, []string{"deploy", "ready", "reconcile"}) {
				t.Errorf("calls = %v, want deploy, ready, reconcile", calls)
			}
			if strings.Contains(rec.Body.String(), secretReadinessDetail) {
				t.Errorf("stream leaks readiness error text: %s", rec.Body.String())
			}
		})
	}
}

func TestDeployStreamReadinessOptions(t *testing.T) {
	tests := []struct {
		name        string
		spec        string
		wantOpts    atlasdocker.ReadinessOptions
		wantMessage string
	}{
		{
			name:        "default",
			spec:        securityValidSpec,
			wantOpts:    atlasdocker.ReadinessOptions{Port: 80, Timeout: 30 * time.Second},
			wantMessage: "Waiting for application readiness (timeout 30s)",
		},
		{
			name:        "configured",
			spec:        `{"name":"demo","image":"nginx:alpine","host_port":8082,"container_port":8081,"memory_mb":256,"cpus":0.5,"readiness":{"path":"/healthz","timeout_seconds":45}}`,
			wantOpts:    atlasdocker.ReadinessOptions{Port: 8081, Path: "/healthz", Timeout: 45 * time.Second},
			wantMessage: "Waiting for application readiness (timeout 45s)",
		},
		{
			name:        "short timeout is reported clamped",
			spec:        `{"name":"demo","image":"nginx:alpine","host_port":8082,"container_port":80,"memory_mb":256,"cpus":0.5,"readiness":{"timeout_seconds":2}}`,
			wantOpts:    atlasdocker.ReadinessOptions{Port: 80, Timeout: 4 * time.Second},
			wantMessage: "Waiting for application readiness (timeout 4s)",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newReadinessFake(atlasdocker.ReadinessResult{Status: atlasdocker.ReadinessReady})
			rec := httptest.NewRecorder()
			newHandlerWithSyncer(f, authDisabled(), newTestSyncer(f)).
				ServeHTTP(rec, newLocalRequest(http.MethodPost, "/deploy/stream", tt.spec))

			events := readStreamEvents(t, rec.Body)
			if len(events) < 3 || events[2].Message != tt.wantMessage {
				t.Fatalf("events = %+v, want readiness start %q", events, tt.wantMessage)
			}

			f.mu.Lock()
			opts, id, remaining, hasDL := f.lastOpts, f.lastID, f.deadline, f.hasDL
			f.mu.Unlock()

			if id != "cid-demo" {
				t.Errorf("checked %q, want the deployed container ID", id)
			}
			if opts.Report == nil {
				t.Error("stream deploy did not pass a heartbeat reporter")
			}
			if !sameReadinessOptions(opts, tt.wantOpts) {
				t.Errorf("opts = %+v, want %+v", opts, tt.wantOpts)
			}
			// Bounded by the timeout plus slack, within the deploy budget.
			if !hasDL || remaining > tt.wantOpts.Timeout+readinessContextSlack || remaining < tt.wantOpts.Timeout {
				t.Errorf("checker ctx deadline in %s (set %t), want about %s", remaining, hasDL, tt.wantOpts.Timeout+readinessContextSlack)
			}
		})
	}
}

// TestDeployNotReadyIsStillSuccess pins that a not-ready deploy keeps
// its success status code and response.
func TestDeployNotReadyIsStillSuccess(t *testing.T) {
	f := newReadinessFake(atlasdocker.ReadinessResult{
		Status:   atlasdocker.ReadinessNotReady,
		Reason:   atlasdocker.ReadinessReasonExited,
		ExitCode: 1,
		Err:      errors.New(secretReadinessDetail),
	})

	rec := httptest.NewRecorder()
	newHandlerWithSyncer(f, authDisabled(), newTestSyncer(f)).
		ServeHTTP(rec, newLocalRequest(http.MethodPost, "/deploy", securityValidSpec))

	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201 (body %q)", rec.Code, rec.Body.String())
	}
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}
	want := map[string]string{
		"status": "deployed", "app": "demo", "container_id": "cid-demo", "proxy_sync": "synced",
		"readiness": "not_ready", "readiness_reason": "exited",
	}
	if len(body) != len(want) {
		t.Errorf("body = %v, want %v", body, want)
	}
	for k, v := range want {
		if body[k] != v {
			t.Errorf("%s = %q, want %q", k, body[k], v)
		}
	}
	if calls := f.callLog(); !slices.Equal(calls, []string{"deploy", "ready", "reconcile"}) {
		t.Errorf("calls = %v, want deploy, ready, reconcile", calls)
	}
	if strings.Contains(rec.Body.String(), secretReadinessDetail) {
		t.Errorf("response leaks readiness error text: %s", rec.Body.String())
	}
}

func TestDeployStreamNotReadyIsStillSuccess(t *testing.T) {
	f := newReadinessFake(atlasdocker.ReadinessResult{
		Status: atlasdocker.ReadinessNotReady,
		Reason: atlasdocker.ReadinessReasonTimeout,
	})

	rec := httptest.NewRecorder()
	newHandlerWithSyncer(f, authDisabled(), newTestSyncer(f)).
		ServeHTTP(rec, newLocalRequest(http.MethodPost, "/deploy/stream", securityValidSpec))

	events := readStreamEvents(t, rec.Body)
	for _, e := range events {
		if e.Type == "error" {
			t.Fatalf("not-ready deploy emitted an error event: %+v", e)
		}
	}
	last := events[len(events)-1]
	if last.Type != "success" || last.Readiness != "not_ready" || last.ReadinessReason != "timeout" {
		t.Fatalf("last event = %+v, want success with not_ready/timeout", last)
	}
}

func TestLifecycleReportsReadiness(t *testing.T) {
	actions := []struct {
		name   string
		path   string
		status string
	}{
		{"start", "/apps/demo/start", "running"},
		{"restart", "/apps/demo/restart", "restarted"},
	}

	for _, action := range actions {
		for _, tc := range readinessCases {
			t.Run(action.name+"/"+tc.name, func(t *testing.T) {
				result := tc.result
				result.Err = errors.New(secretReadinessDetail)
				f := newReadinessFake(result)

				rec := httptest.NewRecorder()
				newHandlerWithSyncer(f, authDisabled(), newTestSyncer(f)).
					ServeHTTP(rec, newLocalRequest(http.MethodPost, action.path, ""))

				if rec.Code != http.StatusOK {
					t.Fatalf("status = %d (body %q)", rec.Code, rec.Body.String())
				}
				var body map[string]string
				if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
					t.Fatalf("decode: %v", err)
				}
				want := map[string]string{
					"status": action.status, "container_id": "demo", "proxy_sync": "synced",
					"readiness": string(tc.result.Status), "readiness_reason": tc.result.Reason,
				}
				if len(body) != len(want) {
					t.Errorf("body = %v, want %v", body, want)
				}
				for k, v := range want {
					if body[k] != v {
						t.Errorf("%s = %q, want %q", k, body[k], v)
					}
				}

				f.mu.Lock()
				opts, id, remaining := f.lastOpts, f.lastID, f.deadline
				f.mu.Unlock()
				if id != "demo" {
					t.Errorf("checked %q, want the path ID", id)
				}
				if opts.Report != nil || !sameReadinessOptions(opts, atlasdocker.ReadinessOptions{Timeout: 10 * time.Second}) {
					t.Errorf("opts = %+v, want the default probe with a 10s timeout", opts)
				}
				if remaining > 10*time.Second+readinessContextSlack {
					t.Errorf("checker ctx deadline in %s, want at most %s", remaining, 10*time.Second+readinessContextSlack)
				}
				if calls := f.callLog(); !slices.Equal(calls, []string{action.name, "ready", "reconcile"}) {
					t.Errorf("calls = %v, want %s, ready, reconcile", calls, action.name)
				}
				if strings.Contains(rec.Body.String(), secretReadinessDetail) {
					t.Errorf("response leaks readiness error text: %s", rec.Body.String())
				}
			})
		}
	}
}

// TestStopAndDeleteSkipReadiness pins that stop and delete never check
// readiness and keep their response shape.
func TestStopAndDeleteSkipReadiness(t *testing.T) {
	for _, req := range []struct{ method, path string }{
		{http.MethodPost, "/apps/demo/stop"},
		{http.MethodDelete, "/apps/demo"},
	} {
		f := newReadinessFake(atlasdocker.ReadinessResult{Status: atlasdocker.ReadinessReady})
		rec := httptest.NewRecorder()
		newHandlerWithSyncer(f, authDisabled(), newTestSyncer(f)).
			ServeHTTP(rec, newLocalRequest(req.method, req.path, ""))

		if rec.Code != http.StatusOK {
			t.Fatalf("%s %s = %d", req.method, req.path, rec.Code)
		}
		if strings.Contains(rec.Body.String(), "readiness") {
			t.Errorf("%s %s body has readiness: %s", req.method, req.path, rec.Body.String())
		}
		if slices.Contains(f.callLog(), "ready") {
			t.Errorf("%s %s checked readiness", req.method, req.path)
		}
	}
}

// TestLifecycleFailureSkipsReadiness pins that a failed start does not
// check readiness.
func TestLifecycleFailureSkipsReadiness(t *testing.T) {
	m := &readinessFailingStart{readinessFake: newReadinessFake(atlasdocker.ReadinessResult{Status: atlasdocker.ReadinessReady})}
	rec := httptest.NewRecorder()
	newHandlerWithSyncer(m, authDisabled(), newTestSyncer(m)).
		ServeHTTP(rec, newLocalRequest(http.MethodPost, "/apps/demo/start", ""))

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
	if slices.Contains(m.callLog(), "ready") {
		t.Error("failed start checked readiness")
	}
}

type readinessFailingStart struct{ *readinessFake }

func (m *readinessFailingStart) StartApp(ctx context.Context, id string) error {
	return atlasdocker.ErrNotFound
}

func TestDeployStreamClientDisconnectCancelsReadiness(t *testing.T) {
	f := newReadinessFake(atlasdocker.ReadinessResult{})
	f.block = true

	handlerDone := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		newRouter(f).ServeHTTP(w, r)
		close(handlerDone)
	}))
	defer server.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL+"/deploy/stream", strings.NewReader(securityValidSpec))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := server.Client().Do(req)
	if err != nil {
		t.Fatalf("send request: %v", err)
	}
	defer resp.Body.Close()

	select {
	case <-f.started:
	case <-time.After(3 * time.Second):
		t.Fatal("readiness check did not start")
	}

	cancel()
	resp.Body.Close()

	select {
	case <-f.canceled:
	case <-time.After(3 * time.Second):
		t.Fatal("client disconnect did not cancel the readiness check")
	}
	select {
	case <-handlerDone:
	case <-time.After(3 * time.Second):
		t.Fatal("streaming handler did not terminate")
	}
}

// TestCheckReadinessNormalizes covers the helper's defensive paths.
func TestCheckReadinessNormalizes(t *testing.T) {
	got := checkReadiness(context.Background(), nil, "demo", atlasdocker.ReadinessOptions{})
	if got.Status != atlasdocker.ReadinessUnknown || got.Reason != readinessReasonCheckerUnavailable {
		t.Errorf("nil checker = %+v, want unknown/checker_unavailable", got)
	}
	if msg := readinessMessage(got); msg != "Readiness unknown: readiness checks unavailable" {
		t.Errorf("message = %q", msg)
	}

	bogus := newReadinessFake(atlasdocker.ReadinessResult{Status: "maybe", Reason: "x"})
	got = checkReadiness(context.Background(), bogus, "demo", atlasdocker.ReadinessOptions{})
	if got.Status != atlasdocker.ReadinessUnknown || got.Reason != readinessReasonCheckerUnavailable {
		t.Errorf("invalid status = %+v, want unknown/checker_unavailable", got)
	}

	ready := newReadinessFake(atlasdocker.ReadinessResult{Status: atlasdocker.ReadinessReady, Reason: "stray"})
	if got = checkReadiness(context.Background(), ready, "demo", atlasdocker.ReadinessOptions{}); got.Reason != "" {
		t.Errorf("ready reason = %q, want empty", got.Reason)
	}
}

// TestDeployStreamConcurrentReadiness runs parallel streamed deploys
// against one shared fake to exercise the race detector. Each uses its
// own app name: since M9 a second operation on the same app is refused
// while one is running.
func TestDeployStreamConcurrentReadiness(t *testing.T) {
	f := newReadinessFake(atlasdocker.ReadinessResult{Status: atlasdocker.ReadinessReady})
	f.reports = []string{"Still waiting for application readiness (10s elapsed)"}
	handler := newHandlerWithSyncer(f, authDisabled(), newTestSyncer(f))

	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rec := httptest.NewRecorder()
			body := strings.Replace(securityValidSpec, `"name":"demo"`, fmt.Sprintf(`"name":"demo-%d"`, i), 1)
			handler.ServeHTTP(rec, newLocalRequest(http.MethodPost, "/deploy/stream", body))
			if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"readiness":"ready"`) {
				t.Errorf("deploy = %d %s", rec.Code, rec.Body.String())
			}
		}()
	}
	wg.Wait()
}
