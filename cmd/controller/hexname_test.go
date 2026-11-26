package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	atlasdocker "github.com/rizkyagungnurbaskoro/atlas/internal/docker"
)

// A reference that is a valid app name made only of hex digits ("a",
// "be", "cafe") is also a Docker ID prefix. When no container has that
// name, Docker resolves it by ID prefix to some other container; Atlas
// must answer 404 instead of acting on that container.

var (
	hexWebID  = strings.Repeat("a", 64)                                            // container /web
	hexCafeID = "1111111111111111111111111111111111111111111111111111111111111111" // container /cafe
)

// resolvingManager resolves references like Docker (exact ID, exact
// name, unique ID prefix) and records every call. Safe for concurrent
// use.
type resolvingManager struct {
	*mockAppManager

	mu    sync.Mutex
	calls []string
}

var hexContainers = []atlasdocker.AppDetail{
	{ID: hexWebID, Name: "/web", State: "running", Running: true},
	{ID: hexCafeID, Name: "/cafe", State: "running", Running: true},
}

func newResolvingManager() *resolvingManager {
	return &resolvingManager{mockAppManager: &mockAppManager{}}
}

func (m *resolvingManager) record(call string) {
	m.mu.Lock()
	m.calls = append(m.calls, call)
	m.mu.Unlock()
}

func (m *resolvingManager) callLog() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.calls...)
}

func (m *resolvingManager) resolve(ref string) (*atlasdocker.AppDetail, error) {
	for i := range hexContainers {
		if hexContainers[i].ID == ref || hexContainers[i].Name == "/"+ref {
			d := hexContainers[i]
			return &d, nil
		}
	}
	var match *atlasdocker.AppDetail
	for i := range hexContainers {
		if strings.HasPrefix(hexContainers[i].ID, ref) {
			if match != nil {
				return nil, atlasdocker.ErrNotFound
			}
			d := hexContainers[i]
			match = &d
		}
	}
	if match == nil {
		return nil, atlasdocker.ErrNotFound
	}
	return match, nil
}

func (m *resolvingManager) InspectApp(ctx context.Context, ref string) (*atlasdocker.AppDetail, error) {
	m.record("inspect " + ref)
	return m.resolve(ref)
}

func (m *resolvingManager) GetAppLogs(ctx context.Context, ref string) (string, error) {
	m.record("logs " + ref)
	d, err := m.resolve(ref)
	if err != nil {
		return "", err
	}
	return "log line of " + d.Name + "\n", nil
}

func (m *resolvingManager) mutate(op, ref string) error {
	m.record(op + " " + ref)
	_, err := m.resolve(ref)
	return err
}

func (m *resolvingManager) StopApp(ctx context.Context, ref string) error {
	return m.mutate("stop", ref)
}

func (m *resolvingManager) StartApp(ctx context.Context, ref string) error {
	return m.mutate("start", ref)
}

func (m *resolvingManager) RestartApp(ctx context.Context, ref string) error {
	return m.mutate("restart", ref)
}

func (m *resolvingManager) DeleteApp(ctx context.Context, ref string) error {
	return m.mutate("delete", ref)
}

type hexRoute struct {
	name   string
	method string
	path   func(ref string) string
	// op is the manager call that acts on the container ("" for inspect).
	op string
}

var hexRoutes = []hexRoute{
	{"stop", http.MethodPost, func(r string) string { return "/apps/" + r + "/stop" }, "stop"},
	{"start", http.MethodPost, func(r string) string { return "/apps/" + r + "/start" }, "start"},
	{"restart", http.MethodPost, func(r string) string { return "/apps/" + r + "/restart" }, "restart"},
	{"delete", http.MethodDelete, func(r string) string { return "/apps/" + r }, "delete"},
	{"inspect", http.MethodGet, func(r string) string { return "/apps/" + r }, ""},
	{"logs", http.MethodGet, func(r string) string { return "/apps/" + r + "/logs" }, "logs"},
}

// TestHexAppNameNeverResolvesToAnotherApp: `a`, `aa` and an 11-digit
// hex name resolve by ID prefix to /web in Docker. Every app route
// answers 404 Not Found and never calls a mutating (or log-reading)
// manager method; `be` matches nothing and is 404 too.
func TestHexAppNameNeverResolvesToAnotherApp(t *testing.T) {
	for _, ref := range []string{"a", "aa", "be", strings.Repeat("a", 11)} {
		for _, route := range hexRoutes {
			t.Run(route.name+"/"+ref, func(t *testing.T) {
				m := newResolvingManager()
				rec := httptest.NewRecorder()
				newHandlerWithSyncer(m, authDisabled(), newTestSyncer(m)).
					ServeHTTP(rec, newLocalRequest(route.method, route.path(ref), ""))

				var body map[string]string
				if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
					t.Fatalf("decode %q: %v", rec.Body.String(), err)
				}
				if rec.Code != http.StatusNotFound || body["error"] != "Not Found" {
					t.Fatalf("%s %s = %d %q, want 404 Not Found", route.method, route.path(ref), rec.Code, rec.Body.String())
				}
				if strings.Contains(rec.Body.String(), "web") || strings.Contains(rec.Body.String(), hexWebID) {
					t.Errorf("response reveals the other app: %q", rec.Body.String())
				}
				for _, c := range m.callLog() {
					if !strings.HasPrefix(c, "inspect ") {
						t.Errorf("manager call %q for an app that does not exist", c)
					}
				}
			})
		}
	}
}

// TestHexReferencesThatStillResolve: an exact-name hex app (/cafe), a
// digit-first ID prefix of 12+ characters, a hex app-name-shaped prefix
// of 12+ characters (Docker's short ID length) and a full ID still reach
// their container, and the operation addresses the resolved container.
func TestHexReferencesThatStillResolve(t *testing.T) {
	tests := []struct {
		ref    string
		wantID string
		name   string
	}{
		{ref: "cafe", wantID: hexCafeID, name: "/cafe"},
		{ref: hexCafeID[:12], wantID: hexCafeID, name: "/cafe"},
		{ref: hexWebID[:12], wantID: hexWebID, name: "/web"},
		{ref: hexWebID, wantID: hexWebID, name: "/web"},
	}
	for _, tt := range tests {
		for _, route := range hexRoutes {
			t.Run(route.name+"/"+tt.ref, func(t *testing.T) {
				m := newResolvingManager()
				rec := httptest.NewRecorder()
				newHandlerWithSyncer(m, authDisabled(), newTestSyncer(m)).
					ServeHTTP(rec, newLocalRequest(route.method, route.path(tt.ref), ""))

				if rec.Code != http.StatusOK {
					t.Fatalf("%s %s = %d %q, want 200", route.method, route.path(tt.ref), rec.Code, rec.Body.String())
				}
				var body map[string]string
				switch route.name {
				case "inspect":
					var detail atlasdocker.AppDetail
					if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
						t.Fatal(err)
					}
					if detail.ID != tt.wantID || detail.Name != tt.name {
						t.Errorf("inspect = %+v, want %s %s", detail, tt.wantID, tt.name)
					}
					return
				default:
					if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
						t.Fatal(err)
					}
				}
				if route.name == "logs" {
					if body["app"] != tt.ref || body["logs"] != "log line of "+tt.name+"\n" {
						t.Errorf("logs body = %v, want app %q and the logs of %s", body, tt.ref, tt.name)
					}
					return
				}
				if body["container_id"] != tt.ref {
					t.Errorf("container_id = %q, want the reference as sent %q", body["container_id"], tt.ref)
				}
				wantCall := route.op + " " + tt.wantID
				found := false
				for _, c := range m.callLog() {
					if c == wantCall {
						found = true
					}
				}
				if !found {
					t.Errorf("calls = %q, want %q", m.callLog(), wantCall)
				}
			})
		}
	}
}

// notFoundRefManager answers with the manager's real not-found error
// shape, which names the reference (quoted, since F3).
type notFoundRefManager struct {
	*mockAppManager
}

func notFoundFor(ref string) error {
	return fmt.Errorf("%w: %q", atlasdocker.ErrNotFound, ref)
}

func (m *notFoundRefManager) InspectApp(ctx context.Context, ref string) (*atlasdocker.AppDetail, error) {
	return nil, notFoundFor(ref)
}

func (m *notFoundRefManager) GetAppLogs(ctx context.Context, ref string) (string, error) {
	return "", notFoundFor(ref)
}

func (m *notFoundRefManager) StopApp(ctx context.Context, ref string) error {
	return notFoundFor(ref)
}

// TestLifecycleLogQuotesManagerError: with the manager's real error
// shape (the reference inside the error), a reference holding a newline
// still produces exactly one log line. The manager side is pinned by
// TestNotFoundErrorsQuoteTheReference in internal/docker.
func TestLifecycleLogQuotesManagerError(t *testing.T) {
	for _, tc := range []struct{ method, path string }{
		{http.MethodPost, "/apps/web%0Aforged%20entry/stop"},
		{http.MethodGet, "/apps/web%0Aforged%20entry/logs"},
		{http.MethodGet, "/apps/web%0Aforged%20entry"},
	} {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			logs := captureLog(t)
			m := &notFoundRefManager{mockAppManager: &mockAppManager{}}
			rec := httptest.NewRecorder()
			newRouter(m).ServeHTTP(rec, newLocalRequest(tc.method, tc.path, ""))

			if rec.Code != http.StatusNotFound {
				t.Fatalf("status = %d %q, want 404", rec.Code, rec.Body.String())
			}
			// The reference appears in the message and in the manager's
			// error; an unquoted newline in either would put "forged" on a
			// second line.
			out := logs.String()
			if got := logLinesContaining(out, "forged"); len(got) != 1 || strings.Count(got[0], `\nforged entry`) != 2 {
				t.Errorf("log lines with the reference = %q, want exactly one with both references quoted; full log %q", got, out)
			}
		})
	}
}
