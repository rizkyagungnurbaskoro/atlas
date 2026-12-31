package main

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	atlasdocker "github.com/rizkyagungnurbaskoro/atlas/internal/docker"
)

// recordingManager is a goroutine-safe AppManager, ProgressAppManager and
// ProxyReconciler that records every call it receives. Security tests use
// it to prove that rejected requests never reach the Docker manager.
type recordingManager struct {
	mu    sync.Mutex
	calls []string
}

var (
	_ AppManager         = (*recordingManager)(nil)
	_ ProgressAppManager = (*recordingManager)(nil)
	_ ProxyReconciler    = (*recordingManager)(nil)
	_ RedeployAppManager = (*recordingManager)(nil)
)

func (m *recordingManager) record(op string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls = append(m.calls, op)
}

func (m *recordingManager) Calls() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.calls)
}

func (m *recordingManager) ListApps(ctx context.Context) ([]atlasdocker.App, error) {
	m.record("list")
	return []atlasdocker.App{}, nil
}

func (m *recordingManager) GetAppLogs(ctx context.Context, id string) (string, error) {
	m.record("logs " + id)
	return "log line", nil
}

func (m *recordingManager) InspectApp(ctx context.Context, id string) (*atlasdocker.AppDetail, error) {
	m.record("inspect " + id)
	return &atlasdocker.AppDetail{ID: "cid-" + id, Name: id, State: "running", Running: true}, nil
}

func (m *recordingManager) DeployFromSpec(ctx context.Context, spec atlasdocker.DeploySpec) (string, error) {
	m.record("deploy " + spec.Name)
	return "cid-" + spec.Name, nil
}

func (m *recordingManager) DeployFromSpecWithProgress(
	ctx context.Context,
	spec atlasdocker.DeploySpec,
	reporter atlasdocker.ProgressReporter,
) (string, error) {
	m.record("deploy-stream " + spec.Name)
	reporter(atlasdocker.DeployEvent{Type: "progress", Stage: "container", Message: "Container created"})
	return "cid-" + spec.Name, nil
}

func (m *recordingManager) StopApp(ctx context.Context, id string) error {
	m.record("stop " + id)
	return nil
}

func (m *recordingManager) StartApp(ctx context.Context, id string) error {
	m.record("start " + id)
	return nil
}

func (m *recordingManager) RestartApp(ctx context.Context, id string) error {
	m.record("restart " + id)
	return nil
}

func (m *recordingManager) DeleteApp(ctx context.Context, id string) error {
	m.record("delete " + id)
	return nil
}

func (m *recordingManager) BeginRedeploy(
	ctx context.Context,
	spec atlasdocker.DeploySpec,
	reporter atlasdocker.ProgressReporter,
) (atlasdocker.RedeployHandle, error) {
	m.record("redeploy " + spec.Name)
	reporter(atlasdocker.DeployEvent{Type: "progress", Stage: "redeploy", Message: "Redeploying application: " + spec.Name})
	return atlasdocker.RedeployHandle{App: spec.Name, CandidateID: "cid-new", PreviousID: "cid-old"}, nil
}

func (m *recordingManager) CommitRedeploy(ctx context.Context, h atlasdocker.RedeployHandle) error {
	m.record("commit " + h.App)
	return nil
}

func (m *recordingManager) RollbackRedeploy(
	ctx context.Context,
	h atlasdocker.RedeployHandle,
	reporter atlasdocker.ProgressReporter,
) error {
	m.record("rollback " + h.App)
	return nil
}

func (m *recordingManager) RollbackApp(ctx context.Context, app string) (atlasdocker.RollbackResult, error) {
	m.record("rollback-app " + app)
	return atlasdocker.RollbackResult{App: app, ContainerID: "cid-old"}, nil
}

func (m *recordingManager) IncompleteRedeploys(ctx context.Context) ([]atlasdocker.IncompleteRedeploy, error) {
	m.record("incomplete")
	return nil, nil
}

func (m *recordingManager) ReconcileProxyConfig(ctx context.Context) (atlasdocker.ProxyReconcileResult, error) {
	m.record("sync")
	return atlasdocker.ProxyReconcileResult{Changed: true}, nil
}

const securityValidSpec = `{"name":"demo","image":"nginx:alpine","host_port":8082,"container_port":80,"memory_mb":256,"cpus":0.5}`

const (
	forbiddenBody        = `{"error":"forbidden"}` + "\n"
	unsupportedMediaBody = `{"error":"content type must be application/json"}` + "\n"
)

// securityRoutes lists every registered method+path pair plus an unknown
// path, with the status a legitimate local request receives.
var securityRoutes = []struct {
	method     string
	path       string
	body       string
	wantStatus int
}{
	{http.MethodGet, "/health", "", http.StatusOK},
	{http.MethodGet, "/apps", "", http.StatusOK},
	{http.MethodPost, "/deploy", securityValidSpec, http.StatusCreated},
	{http.MethodPost, "/deploy/stream", securityValidSpec, http.StatusOK},
	{http.MethodPost, "/redeploy/stream", securityValidSpec, http.StatusOK},
	{http.MethodPost, "/apps/demo/rollback", "", http.StatusOK},
	{http.MethodPost, "/apps/demo/stop", "", http.StatusOK},
	{http.MethodPost, "/apps/demo/start", "", http.StatusOK},
	{http.MethodPost, "/apps/demo/restart", "", http.StatusOK},
	{http.MethodDelete, "/apps/demo", "", http.StatusOK},
	{http.MethodGet, "/apps/demo/logs", "", http.StatusOK},
	{http.MethodGet, "/apps/demo", "", http.StatusOK},
	{http.MethodGet, "/proxy/status", "", http.StatusOK},
	{http.MethodGet, "/no-such-path", "", http.StatusNotFound},
}

// newLocalRequest builds a request as the Atlas CLI would send it to
// 127.0.0.1:9000; a non-empty body is sent as application/json.
func newLocalRequest(method, path, body string) *http.Request {
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}

	req := httptest.NewRequest(method, "http://127.0.0.1:9000"+path, reader)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}

	return req
}

func assertNoCORSHeaders(t *testing.T, h http.Header) {
	t.Helper()
	for name := range h {
		if strings.HasPrefix(http.CanonicalHeaderKey(name), "Access-Control-") || name == "Vary" {
			t.Errorf("unexpected response header %s: %q", name, h.Values(name))
		}
	}
}

func assertRejected(t *testing.T, rec *httptest.ResponseRecorder, m *recordingManager, wantStatus int, wantBody string) {
	t.Helper()

	if rec.Code != wantStatus {
		t.Fatalf("status = %d, want %d (body %q)", rec.Code, wantStatus, rec.Body.String())
	}
	if got := rec.Body.String(); got != wantBody {
		t.Errorf("body = %q, want %q", got, wantBody)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}
	assertNoCORSHeaders(t, rec.Header())
	if calls := m.Calls(); len(calls) != 0 {
		t.Errorf("manager received calls %v, want none", calls)
	}
}

func TestIsLocalHost(t *testing.T) {
	tests := []struct {
		host string
		want bool
	}{
		// Accepted: exact loopback names, optional valid port.
		{"localhost", true},
		{"localhost:9000", true},
		{"localhost:19000", true},
		{"LOCALHOST:9000", true},
		{"LocalHost", true},
		{"localhost:1", true},
		{"localhost:65535", true},
		{"127.0.0.1", true},
		{"127.0.0.1:9000", true},
		{"[::1]", true},
		{"[::1]:9000", true},
		{"[::1]:19000", true},

		// Rejected: empty or malformed ports.
		{"", false},
		{"localhost:", false},
		{"localhost:0", false},
		{"localhost:65536", false},
		{"localhost:99999", false},
		{"localhost:123456", false},
		{"localhost:+9000", false},
		{"localhost:-1", false},
		{"localhost:09000", false},
		{"localhost: 9000", false},
		{"localhost:9000 ", false},
		{"localhost:9000:9000", false},
		{"localhost:９０００", false},
		{"[::1]:", false},
		{"[::1]:0", false},
		{"[::1]9000", false},
		{"127.0.0.1:", false},

		// Rejected: lookalike or alternate loopback spellings.
		{"localhost.", false},
		{"localhost.:9000", false},
		{"user@localhost", false},
		{"user@localhost:9000", false},
		{" localhost", false},
		{"localhost ", false},
		{"[localhost]", false},
		{"sub.localhost", false},
		{"localhost.evil.example", false},
		{"::1", false},
		{"::1:9000", false},
		{"[::1", false},
		{"::1]", false},
		{"[::1%25lo0]", false},
		{"[::1%25lo0]:9000", false},
		{"[::1%lo0]", false},
		{"[0:0:0:0:0:0:0:1]", false},
		{"[::ffff:127.0.0.1]", false},
		{"127.1", false},
		{"2130706433", false},
		{"0x7f.0.0.1", false},
		{"0177.0.0.1", false},
		{"127.0.0.2", false},
		{"127.0.0.1.", false},
		{"0.0.0.0", false},
		{"0.0.0.0:9000", false},
		{"[::]", false},
		{"host.docker.internal:9000", false},
		{"evil.example", false},
		{"evil.example:9000", false},
		{"127.0.0.1:9000/x", false},
	}

	for _, tt := range tests {
		t.Run(tt.host, func(t *testing.T) {
			if got := isLocalHost(tt.host); got != tt.want {
				t.Errorf("isLocalHost(%q) = %v, want %v", tt.host, got, tt.want)
			}
		})
	}
}

// TestSecurityLocalRequestsReachHandlers is the positive baseline: a
// legitimate local request on every route is not rejected.
func TestSecurityLocalRequestsReachHandlers(t *testing.T) {
	for _, route := range securityRoutes {
		t.Run(route.method+" "+route.path, func(t *testing.T) {
			rec := httptest.NewRecorder()
			newHandler(&recordingManager{}, authDisabled()).ServeHTTP(rec, newLocalRequest(route.method, route.path, route.body))

			if rec.Code != route.wantStatus {
				t.Fatalf("status = %d, want %d (body %q)", rec.Code, route.wantStatus, rec.Body.String())
			}
		})
	}
}

// TestSecurityRejectsCrossOriginAndRebinding sends DNS-rebinding and
// browser cross-origin requests to every route; each must be refused with
// 403 before any manager call.
func TestSecurityRejectsCrossOriginAndRebinding(t *testing.T) {
	attacks := []struct {
		name     string
		injected string
		apply    func(*http.Request)
	}{
		{"dns rebinding host", "evil.example", func(r *http.Request) { r.Host = "evil.example:9000" }},
		{"origin null", "null", func(r *http.Request) { r.Header.Set("Origin", "null") }},
		{"origin evil", "evil.example", func(r *http.Request) { r.Header.Set("Origin", "https://evil.example") }},
		{"sec-fetch-site cross-site", "cross-site", func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") }},
	}

	for _, route := range securityRoutes {
		for _, attack := range attacks {
			t.Run(route.method+" "+route.path+"/"+attack.name, func(t *testing.T) {
				m := &recordingManager{}
				req := newLocalRequest(route.method, route.path, route.body)
				attack.apply(req)

				rec := httptest.NewRecorder()
				newHandler(m, authDisabled()).ServeHTTP(rec, req)

				assertRejected(t, rec, m, http.StatusForbidden, forbiddenBody)
				if strings.Contains(rec.Body.String(), attack.injected) {
					t.Errorf("body %q echoes injected value %q", rec.Body.String(), attack.injected)
				}
			})
		}
	}
}

func TestSecurityBrowserHeaders(t *testing.T) {
	tests := []struct {
		name       string
		method     string
		header     http.Header
		wantStatus int
	}{
		{"empty origin", http.MethodGet, http.Header{"Origin": {""}}, http.StatusForbidden},
		{"multiple origins", http.MethodGet, http.Header{"Origin": {"https://a.example", "https://b.example"}}, http.StatusForbidden},
		{"same-origin looking origin", http.MethodGet, http.Header{"Origin": {"http://127.0.0.1:9000"}}, http.StatusForbidden},
		{"sec-fetch-site same-origin", http.MethodGet, http.Header{"Sec-Fetch-Site": {"same-origin"}}, http.StatusForbidden},
		{"sec-fetch-site same-site", http.MethodGet, http.Header{"Sec-Fetch-Site": {"same-site"}}, http.StatusForbidden},
		{"sec-fetch-site empty", http.MethodGet, http.Header{"Sec-Fetch-Site": {""}}, http.StatusForbidden},
		{"sec-fetch-site none twice", http.MethodGet, http.Header{"Sec-Fetch-Site": {"none", "none"}}, http.StatusForbidden},
		{"cors preflight", http.MethodOptions, http.Header{
			"Origin":                        {"https://evil.example"},
			"Access-Control-Request-Method": {"POST"},
		}, http.StatusForbidden},
		{"sec-fetch-site none", http.MethodGet, http.Header{"Sec-Fetch-Site": {"none"}}, http.StatusOK},
		{"sec-fetch-site NONE", http.MethodGet, http.Header{"Sec-Fetch-Site": {"NONE"}}, http.StatusOK},
		{"no browser headers", http.MethodGet, http.Header{}, http.StatusOK},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := &recordingManager{}
			req := newLocalRequest(tt.method, "/apps", "")
			for k, v := range tt.header {
				req.Header[k] = v
			}

			rec := httptest.NewRecorder()
			newHandler(m, authDisabled()).ServeHTTP(rec, req)

			if tt.wantStatus == http.StatusForbidden {
				assertRejected(t, rec, m, http.StatusForbidden, forbiddenBody)
				return
			}
			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d (body %q)", rec.Code, tt.wantStatus, rec.Body.String())
			}
		})
	}
}

// TestSecurityContentType covers cross-site "simple" requests (CSRF) that a
// browser may send without preflight, including from clients that strip
// Origin.
func TestSecurityContentType(t *testing.T) {
	const noCT = "\x00none" // sentinel: do not send a Content-Type header

	tests := []struct {
		name        string
		method      string
		path        string
		contentType string
		body        string
		chunked     bool
		origin      string
		wantStatus  int
		wantCall    string
	}{
		{name: "deploy text/plain", method: "POST", path: "/deploy", contentType: "text/plain", body: securityValidSpec, wantStatus: 415},
		{name: "deploy form", method: "POST", path: "/deploy", contentType: "application/x-www-form-urlencoded", body: securityValidSpec, wantStatus: 415},
		{name: "deploy multipart", method: "POST", path: "/deploy", contentType: "multipart/form-data; boundary=x", body: securityValidSpec, wantStatus: 415},
		{name: "stream text/plain", method: "POST", path: "/deploy/stream", contentType: "text/plain", body: securityValidSpec, wantStatus: 415},
		{name: "stream form", method: "POST", path: "/deploy/stream", contentType: "application/x-www-form-urlencoded", body: securityValidSpec, wantStatus: 415},
		{name: "stream multipart", method: "POST", path: "/deploy/stream", contentType: "multipart/form-data; boundary=x", body: securityValidSpec, wantStatus: 415},
		{name: "deploy text/plain with origin", method: "POST", path: "/deploy", contentType: "text/plain", body: securityValidSpec, origin: "https://evil.example", wantStatus: 403},
		{name: "stream text/plain with origin", method: "POST", path: "/deploy/stream", contentType: "text/plain", body: securityValidSpec, origin: "https://evil.example", wantStatus: 403},
		{name: "deploy missing content type", method: "POST", path: "/deploy", contentType: noCT, body: securityValidSpec, wantStatus: 415},
		{name: "deploy missing content type empty body", method: "POST", path: "/deploy", contentType: noCT, wantStatus: 415},
		{name: "stream missing content type empty body", method: "POST", path: "/deploy/stream", contentType: noCT, wantStatus: 415},
		{name: "deploy empty content type", method: "POST", path: "/deploy", contentType: "", body: securityValidSpec, wantStatus: 415},
		{name: "deploy malformed parameter", method: "POST", path: "/deploy", contentType: "application/json; charset", body: securityValidSpec, wantStatus: 415},
		{name: "deploy malformed media type", method: "POST", path: "/deploy", contentType: "application/json/x", body: securityValidSpec, wantStatus: 415},
		{name: "deploy json lookalike", method: "POST", path: "/deploy", contentType: "application/jsonx", body: securityValidSpec, wantStatus: 415},
		{name: "deploy json suffix type", method: "POST", path: "/deploy", contentType: "application/merge-patch+json", body: securityValidSpec, wantStatus: 415},
		{name: "deploy mixed case json with charset", method: "POST", path: "/deploy", contentType: "Application/JSON; charset=utf-8", body: securityValidSpec, wantStatus: 201, wantCall: "deploy demo"},
		{name: "stream json", method: "POST", path: "/deploy/stream", contentType: "application/json", body: securityValidSpec, wantStatus: 200, wantCall: "deploy-stream demo"},
		{name: "redeploy text/plain", method: "POST", path: "/redeploy/stream", contentType: "text/plain", body: securityValidSpec, wantStatus: 415},
		{name: "redeploy missing content type empty body", method: "POST", path: "/redeploy/stream", contentType: noCT, wantStatus: 415},
		{name: "redeploy json", method: "POST", path: "/redeploy/stream", contentType: "application/json", body: securityValidSpec, wantStatus: 200, wantCall: "redeploy demo"},
		{name: "stop text/plain body", method: "POST", path: "/apps/demo/stop", contentType: "text/plain", body: "x", wantStatus: 415},
		{name: "stop text/plain no body", method: "POST", path: "/apps/demo/stop", contentType: "text/plain", wantStatus: 415},
		{name: "restart form body", method: "POST", path: "/apps/demo/restart", contentType: "application/x-www-form-urlencoded", body: "a=b", wantStatus: 415},
		{name: "delete text/plain body", method: "DELETE", path: "/apps/demo", contentType: "text/plain", body: "x", wantStatus: 415},
		{name: "start body without content type", method: "POST", path: "/apps/demo/start", contentType: noCT, body: "x", wantStatus: 415},
		{name: "stop chunked without content type", method: "POST", path: "/apps/demo/stop", contentType: noCT, body: "x", chunked: true, wantStatus: 415},
		{name: "stop no body no content type", method: "POST", path: "/apps/demo/stop", contentType: noCT, wantStatus: 200, wantCall: "stop demo"},
		{name: "stop json empty body", method: "POST", path: "/apps/demo/stop", contentType: "application/json", wantStatus: 200, wantCall: "stop demo"},
		{name: "delete no body no content type", method: "DELETE", path: "/apps/demo", contentType: noCT, wantStatus: 200, wantCall: "delete demo"},
		{name: "get with text/plain is exempt", method: "GET", path: "/apps", contentType: "text/plain", wantStatus: 200, wantCall: "list"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := &recordingManager{}

			var reader io.Reader
			if tt.body != "" {
				reader = strings.NewReader(tt.body)
			}
			req := httptest.NewRequest(tt.method, "http://127.0.0.1:9000"+tt.path, reader)
			if tt.contentType != noCT {
				req.Header.Set("Content-Type", tt.contentType)
			}
			if tt.chunked {
				req.ContentLength = -1
				req.TransferEncoding = []string{"chunked"}
			}
			if tt.origin != "" {
				req.Header.Set("Origin", tt.origin)
			}

			rec := httptest.NewRecorder()
			newHandler(m, authDisabled()).ServeHTTP(rec, req)

			switch tt.wantStatus {
			case http.StatusForbidden:
				assertRejected(t, rec, m, http.StatusForbidden, forbiddenBody)
			case http.StatusUnsupportedMediaType:
				assertRejected(t, rec, m, http.StatusUnsupportedMediaType, unsupportedMediaBody)
			default:
				if rec.Code != tt.wantStatus {
					t.Fatalf("status = %d, want %d (body %q)", rec.Code, tt.wantStatus, rec.Body.String())
				}
				if calls := m.Calls(); !slices.Contains(calls, tt.wantCall) {
					t.Errorf("manager calls = %v, want %q", calls, tt.wantCall)
				}
			}
		})
	}
}

func TestSecurityIPv6LoopbackHost(t *testing.T) {
	tests := []struct {
		host       string
		wantStatus int
	}{
		{"[::1]:9000", http.StatusOK},
		{"[::1]", http.StatusOK},
		{"::1", http.StatusForbidden},
		{"[::1%25lo0]:9000", http.StatusForbidden},
	}

	for _, tt := range tests {
		t.Run(tt.host, func(t *testing.T) {
			m := &recordingManager{}
			req := newLocalRequest(http.MethodGet, "/apps", "")
			req.Host = tt.host

			rec := httptest.NewRecorder()
			newHandler(m, authDisabled()).ServeHTTP(rec, req)

			if tt.wantStatus == http.StatusForbidden {
				assertRejected(t, rec, m, http.StatusForbidden, forbiddenBody)
				return
			}
			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d (body %q)", rec.Code, tt.wantStatus, rec.Body.String())
			}
		})
	}
}

func TestSecurityNewHandlerNilManagerServesHealth(t *testing.T) {
	rec := httptest.NewRecorder()
	newHandler(nil, authDisabled()).ServeHTTP(rec, newLocalRequest(http.MethodGet, "/health", ""))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %q)", rec.Code, rec.Body.String())
	}
}

// TestSecurityServerIsHardenedAndLoopback guards newServer, which main
// must use: the server binds loopback only and serves the hardened
// handler. It fails if newServer changes; it cannot detect main building
// its own server, so reviewers must keep main calling newServer.
func TestSecurityServerIsHardenedAndLoopback(t *testing.T) {
	manager := &recordingManager{}
	server := newServer(defaultListenAddr(), 0, manager, authDisabled(), newProxySyncer(context.Background(), manager))

	if server.Addr != "127.0.0.1:9000" {
		t.Fatalf("server.Addr = %q, want loopback 127.0.0.1:9000", server.Addr)
	}
	if server.ReadHeaderTimeout <= 0 {
		t.Fatalf("server.ReadHeaderTimeout = %v, want a positive timeout", server.ReadHeaderTimeout)
	}
	if server.ReadTimeout <= 0 {
		t.Fatalf("server.ReadTimeout = %v, want a positive timeout", server.ReadTimeout)
	}

	rebinding := newLocalRequest(http.MethodPost, "/apps/demo/stop", "")
	rebinding.Host = "evil.example:9000"
	rec := httptest.NewRecorder()
	server.Handler.ServeHTTP(rec, rebinding)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("rebinding request status = %d, want 403", rec.Code)
	}

	local := newLocalRequest(http.MethodGet, "/health", "")
	rec = httptest.NewRecorder()
	server.Handler.ServeHTTP(rec, local)
	if rec.Code != http.StatusOK {
		t.Fatalf("local health status = %d, want 200", rec.Code)
	}

	if calls := manager.Calls(); len(calls) != 0 {
		t.Fatalf("manager calls = %v, want none", calls)
	}
}

// TestSecurityRejectionLogIsBoundedAndQuoted checks that a rejection logs
// exactly one line and does not let attacker-controlled values inject
// lines or grow without bound.
func TestSecurityRejectionLogIsBoundedAndQuoted(t *testing.T) {
	logs := captureLog(t)

	m := &recordingManager{}
	req := newLocalRequest(http.MethodGet, "/apps", "")
	req.Host = strings.Repeat("a", 500) + "\nforged line"
	req.Header.Set("Origin", "https://evil.example/"+strings.Repeat("o", 500))

	rec := httptest.NewRecorder()
	newHandler(m, authDisabled()).ServeHTTP(rec, req)
	assertRejected(t, rec, m, http.StatusForbidden, forbiddenBody)

	// Select this request's entries instead of the whole buffer, which a
	// line logged by another test's goroutine would break. Every line
	// holding the attacker's host must be the single rejection line.
	out := logs.String()
	rejections := logLinesContaining(out, "rejected request:")
	if len(rejections) != 1 {
		t.Fatalf("rejection log lines = %d, want 1: %q", len(rejections), out)
	}
	line := rejections[0]
	if !strings.HasPrefix(line, "rejected request: reason=") {
		t.Errorf("unexpected log line %q", line)
	}
	if got := logLinesContaining(out, "aaaaaaaa"); len(got) != 1 || got[0] != line {
		t.Errorf("log lines with the attacker host = %q, want only the rejection line", got)
	}
	if strings.Contains(out, "forged line") || strings.Contains(out, "evil.example") {
		t.Errorf("log contains untruncated or unexpected attacker data: %q", out)
	}
	if len(line)+1 > 600 {
		t.Errorf("log line length = %d, want bounded", len(line)+1)
	}
}

// TestCLICompatibility replays, over a real HTTP connection, exactly the
// requests cmd/atlas and the documented curl examples send. The requests
// are hand-copied because cmd/atlas is a separate main package; keep them
// in sync with cmd/atlas/main.go (getJSON), lifecycle.go (appActionAt) and
// deploy.go (deployApp, which sets Content-Type: application/json).
//
// Each request is replayed with authentication disabled, with
// authentication enabled and the CLI's "Authorization: Bearer <token>"
// header, and with authentication enabled but no header (always 401,
// never reaching the manager).
func TestCLICompatibility(t *testing.T) {
	token := randomTestToken(t)

	modes := []struct {
		name          string
		auth          authConfig
		authorization string // sent when non-empty
		unauthorized  bool
	}{
		{name: "auth disabled", auth: authDisabled()},
		{name: "auth enabled", auth: newAuthConfig(token, true), authorization: "Bearer " + token},
		{name: "auth enabled without token", auth: newAuthConfig(token, true), unauthorized: true},
	}

	for _, mode := range modes {
		t.Run(mode.name, func(t *testing.T) {
			testCLICompatibility(t, mode.auth, mode.authorization, mode.unauthorized)
		})
	}
}

func testCLICompatibility(t *testing.T, auth authConfig, authorization string, unauthorized bool) {
	m := &recordingManager{}
	srv := httptest.NewServer(newHandler(m, auth))
	t.Cleanup(srv.Close)

	client := &http.Client{Timeout: 10 * time.Second}

	tests := []struct {
		name       string
		method     string
		path       string
		host       string // overrides Host when set (SSH tunnel)
		body       string
		header     http.Header
		wantStatus int
		wantCall   string
		wantBody   string
	}{
		// getJSON: GET, no body, no extra headers.
		{name: "apps list", method: "GET", path: "/apps", wantStatus: 200, wantCall: "list"},
		{name: "apps inspect", method: "GET", path: "/apps/x", wantStatus: 200, wantCall: "inspect x"},
		{name: "apps logs", method: "GET", path: "/apps/x/logs", wantStatus: 200, wantCall: "logs x"},
		// appActionAt: POST/DELETE with nil body.
		{name: "apps stop", method: "POST", path: "/apps/x/stop", wantStatus: 200, wantCall: "stop x"},
		{name: "apps start", method: "POST", path: "/apps/x/start", wantStatus: 200, wantCall: "start x"},
		{name: "apps restart", method: "POST", path: "/apps/x/restart", wantStatus: 200, wantCall: "restart x"},
		{name: "apps delete", method: "DELETE", path: "/apps/x", wantStatus: 200, wantCall: "delete x"},
		// deployApp: JSON body to the NDJSON stream.
		{
			name: "apps deploy stream", method: "POST", path: "/deploy/stream", body: securityValidSpec,
			header:     http.Header{"Content-Type": {"application/json"}, "Accept": {"application/x-ndjson"}},
			wantStatus: 200, wantCall: "deploy-stream demo", wantBody: `"type":"success"`,
		},
		// Documented curl: curl -X POST -H "Content-Type: application/json" --data-binary @spec.
		{
			name: "curl deploy", method: "POST", path: "/deploy", body: securityValidSpec,
			header:     http.Header{"Content-Type": {"application/json"}, "User-Agent": {"curl/8.7.1"}, "Accept": {"*/*"}},
			wantStatus: 201, wantCall: "deploy demo", wantBody: `"status":"deployed"`,
		},
		// SSH tunnel: ssh -L 19000:127.0.0.1:9000, client targets localhost:19000.
		{name: "ssh tunnel health", method: "GET", path: "/health", host: "localhost:19000", wantStatus: 200},
		{name: "ssh tunnel apps", method: "GET", path: "/apps", host: "localhost:19000", wantStatus: 200, wantCall: "list"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()

			var reader io.Reader
			if tt.body != "" {
				reader = bytes.NewReader([]byte(tt.body))
			}
			req, err := http.NewRequestWithContext(ctx, tt.method, srv.URL+tt.path, reader)
			if err != nil {
				t.Fatalf("create request: %v", err)
			}
			for k, v := range tt.header {
				req.Header[k] = v
			}
			if authorization != "" {
				req.Header.Set("Authorization", authorization)
			}
			if tt.host != "" {
				req.Host = tt.host
			} else if !strings.HasPrefix(req.URL.Host, "127.0.0.1:") {
				t.Fatalf("test server host = %q, want 127.0.0.1:<port>", req.URL.Host)
			}

			before := len(m.Calls())
			resp, err := client.Do(req)
			if err != nil {
				t.Fatalf("request failed: %v", err)
			}
			defer resp.Body.Close()

			body, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatalf("read body: %v", err)
			}
			if unauthorized {
				if resp.StatusCode != http.StatusUnauthorized || string(body) != unauthorizedBody {
					t.Fatalf("status = %d body %q, want 401 %q", resp.StatusCode, body, unauthorizedBody)
				}
				if calls := m.Calls()[before:]; len(calls) != 0 {
					t.Errorf("manager calls = %v, want none", calls)
				}
				return
			}
			if resp.StatusCode != tt.wantStatus {
				t.Fatalf("status = %d, want %d (body %q)", resp.StatusCode, tt.wantStatus, body)
			}
			if tt.wantBody != "" && !strings.Contains(string(body), tt.wantBody) {
				t.Errorf("body %q does not contain %q", body, tt.wantBody)
			}
			if tt.wantCall != "" && !slices.Contains(m.Calls()[before:], tt.wantCall) {
				t.Errorf("manager calls = %v, want %q", m.Calls()[before:], tt.wantCall)
			}
		})
	}
}
