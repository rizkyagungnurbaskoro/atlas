package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rizkyagungnurbaskoro/atlas/internal/apiauth"
)

const unauthorizedBody = `{"error":"unauthorized"}` + "\n"

// randomTestToken returns a fresh 64-character hex token generated at run
// time, so no secret-looking literal is committed.
func randomTestToken(t *testing.T) string {
	t.Helper()
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		t.Fatalf("generate token: %v", err)
	}
	return hex.EncodeToString(b)
}

// unreadableBody is a request body that records any read and fails it. It
// proves authentication rejects a request before the body is consumed.
type unreadableBody struct {
	t    *testing.T
	read atomic.Bool
}

func (b *unreadableBody) Read([]byte) (int, error) {
	b.read.Store(true)
	b.t.Errorf("request body was read before authentication")
	return 0, errors.New("body must not be read")
}

// captureLog redirects the standard logger for the duration of the test.
// Controller tests are not parallel, so this is race-free.
func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prevOut, prevFlags := log.Writer(), log.Flags()
	log.SetOutput(&buf)
	log.SetFlags(0)
	t.Cleanup(func() {
		log.SetOutput(prevOut)
		log.SetFlags(prevFlags)
	})
	return &buf
}

// logLinesContaining returns the lines of captured log output that
// contain substr. The standard logger is process-global, so assertions
// about a test's own entries select them with this instead of comparing
// the whole buffer, which a line logged by another goroutine would break.
// Checks that something must never be logged still scan the whole output.
func logLinesContaining(out, substr string) []string {
	var lines []string
	for line := range strings.Lines(out) {
		if strings.Contains(line, substr) {
			lines = append(lines, strings.TrimSuffix(line, "\n"))
		}
	}
	return lines
}

// assertNoToken fails if the token appears in the response body, any
// response header or the captured log.
func assertNoToken(t *testing.T, token string, rec *httptest.ResponseRecorder, logs *bytes.Buffer) {
	t.Helper()
	if strings.Contains(rec.Body.String(), token) {
		t.Errorf("response body contains the token")
	}
	for name, values := range rec.Header() {
		for _, v := range values {
			if strings.Contains(v, token) {
				t.Errorf("response header %s contains the token", name)
			}
		}
	}
	if logs != nil && strings.Contains(logs.String(), token) {
		t.Errorf("log output contains the token")
	}
}

func assertUnauthorized(t *testing.T, rec *httptest.ResponseRecorder, m *recordingManager) {
	t.Helper()
	assertRejected(t, rec, m, http.StatusUnauthorized, unauthorizedBody)
	if got := rec.Header().Get("WWW-Authenticate"); got != `Bearer realm="atlas"` {
		t.Errorf("WWW-Authenticate = %q, want %q", got, `Bearer realm="atlas"`)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}
}

// TestAuthRejectsMissingOrInvalidCredentials sends every route, plus an
// unknown path, with each kind of bad credential. All must get 401 before
// routing, without reading the body or calling the manager.
func TestAuthRejectsMissingOrInvalidCredentials(t *testing.T) {
	token := randomTestToken(t)
	other := randomTestToken(t)
	auth := newAuthConfig(token, true)

	credentials := []struct {
		name  string
		apply func(*http.Request)
	}{
		{"no header", func(*http.Request) {}},
		{"wrong token", func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+other) }},
		{"prefix of valid token", func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+token[:len(token)-1]) }},
		{"valid token with suffix", func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+token+"a") }},
		{"over-long token", func(r *http.Request) {
			r.Header.Set("Authorization", "Bearer "+token+strings.Repeat("a", 513))
		}},
		{"basic scheme", func(r *http.Request) { r.Header.Set("Authorization", "Basic "+token) }},
		{"token scheme", func(r *http.Request) { r.Header.Set("Authorization", "Token "+token) }},
		{"bearer alone", func(r *http.Request) { r.Header.Set("Authorization", "Bearer") }},
		{"bearer empty", func(r *http.Request) { r.Header.Set("Authorization", "Bearer ") }},
		{"double space", func(r *http.Request) { r.Header.Set("Authorization", "Bearer  "+token) }},
		{"tab separator", func(r *http.Request) { r.Header.Set("Authorization", "Bearer\t"+token) }},
		{"no separator", func(r *http.Request) { r.Header.Set("Authorization", "Bearer"+token) }},
		{"two authorization headers", func(r *http.Request) {
			r.Header["Authorization"] = []string{"Bearer " + token, "Bearer " + token}
		}},
		{"comma-joined values", func(r *http.Request) {
			r.Header.Set("Authorization", "Bearer "+token+", Bearer "+token)
		}},
		{"non-ASCII token", func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+token+"é") }},
		{"non-ASCII scheme", func(r *http.Request) { r.Header.Set("Authorization", "Bеarer "+token) }},
		{"equals in middle", func(r *http.Request) {
			r.Header.Set("Authorization", "Bearer "+token[:16]+"="+token[16:])
		}},
		{"proxy-authorization only", func(r *http.Request) { r.Header.Set("Proxy-Authorization", "Bearer "+token) }},
		{"query string only", func(r *http.Request) {
			q := r.URL.Query()
			q.Set("access_token", token)
			r.URL.RawQuery = q.Encode()
		}},
	}

	for _, route := range securityRoutes {
		for _, cred := range credentials {
			t.Run(route.method+" "+route.path+"/"+cred.name, func(t *testing.T) {
				logs := captureLog(t)
				m := &recordingManager{}
				body := &unreadableBody{t: t}

				req := httptest.NewRequest(route.method, "http://127.0.0.1:9000"+route.path, body)
				req.ContentLength = int64(len(securityValidSpec))
				req.Header.Set("Content-Type", "application/json")
				cred.apply(req)

				rec := httptest.NewRecorder()
				newHandler(m, auth).ServeHTTP(rec, req)

				assertUnauthorized(t, rec, m)
				if body.read.Load() {
					t.Errorf("request body was read")
				}
				assertNoToken(t, token, rec, logs)
			})
		}
	}
}

// TestAuthCoversMethodsAndPathsOutsideRouter pins that authentication runs
// before routing for methods and paths the router does not register
// (preflights, HEAD, unsupported methods, paths the mux would clean or
// redirect): without a token they all get 401 and never reach the manager.
func TestAuthCoversMethodsAndPathsOutsideRouter(t *testing.T) {
	auth := newAuthConfig(randomTestToken(t), true)

	cases := []struct{ method, path string }{
		{http.MethodOptions, "/apps"},
		{http.MethodOptions, "/deploy"},
		{http.MethodHead, "/health"},
		{http.MethodHead, "/apps"},
		{http.MethodPut, "/apps/demo"},
		{http.MethodPatch, "/apps/demo"},
		{http.MethodGet, "/apps/../health"},
		{http.MethodGet, "//apps"},
		{http.MethodGet, "/health/"},
	}

	for _, tt := range cases {
		t.Run(tt.method+" "+tt.path, func(t *testing.T) {
			m := &recordingManager{}
			rec := httptest.NewRecorder()
			newHandler(m, auth).ServeHTTP(rec, newLocalRequest(tt.method, tt.path, ""))
			assertUnauthorized(t, rec, m)
		})
	}
}

// TestAuthValidTokenReachesHandlers is the positive baseline with
// authentication enabled: the scheme is case-insensitive.
func TestAuthValidTokenReachesHandlers(t *testing.T) {
	token := randomTestToken(t)
	auth := newAuthConfig(token, true)

	for _, scheme := range []string{"Bearer", "bearer", "BEARER"} {
		for _, route := range securityRoutes {
			t.Run(scheme+"/"+route.method+" "+route.path, func(t *testing.T) {
				logs := captureLog(t)
				m := &recordingManager{}
				req := newLocalRequest(route.method, route.path, route.body)
				req.Header.Set("Authorization", scheme+" "+token)

				rec := httptest.NewRecorder()
				newHandler(m, auth).ServeHTTP(rec, req)

				if rec.Code != route.wantStatus {
					t.Fatalf("status = %d, want %d (body %q)", rec.Code, route.wantStatus, rec.Body.String())
				}
				if rec.Header().Get("WWW-Authenticate") != "" {
					t.Errorf("unexpected WWW-Authenticate on an authenticated request")
				}
				if strings.Contains(logs.String(), "reason=auth") {
					t.Errorf("authenticated request logged as rejected: %q", logs.String())
				}
				assertNoToken(t, token, rec, logs)
			})
		}
	}
}

// TestAuthLocalChecksRunFirst proves the M0 checks precede authentication:
// a forged Host, browser Origin or wrong Content-Type is refused with the
// M0 status whether or not a valid token is sent.
func TestAuthLocalChecksRunFirst(t *testing.T) {
	token := randomTestToken(t)
	auth := newAuthConfig(token, true)

	tests := []struct {
		name       string
		path       string
		method     string
		withToken  bool
		apply      func(*http.Request)
		wantStatus int
		wantBody   string
	}{
		{"bad host with valid token", "/apps", "GET", true,
			func(r *http.Request) { r.Host = "evil.example:9000" }, 403, forbiddenBody},
		{"bad host without token", "/apps", "GET", false,
			func(r *http.Request) { r.Host = "evil.example:9000" }, 403, forbiddenBody},
		{"origin with valid token", "/apps/demo/stop", "POST", true,
			func(r *http.Request) { r.Header.Set("Origin", "https://evil.example") }, 403, forbiddenBody},
		{"origin without token", "/apps/demo/stop", "POST", false,
			func(r *http.Request) { r.Header.Set("Origin", "https://evil.example") }, 403, forbiddenBody},
		{"cross-site fetch with valid token", "/apps", "GET", true,
			func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") }, 403, forbiddenBody},
		{"text/plain deploy with valid token", "/deploy", "POST", true,
			func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") }, 415, unsupportedMediaBody},
		{"text/plain deploy without token", "/deploy", "POST", false,
			func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") }, 415, unsupportedMediaBody},
		{"valid local request without token", "/deploy", "POST", false,
			func(*http.Request) {}, 401, unauthorizedBody},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			logs := captureLog(t)
			m := &recordingManager{}
			req := newLocalRequest(tt.method, tt.path, securityValidSpec)
			if tt.withToken {
				req.Header.Set("Authorization", "Bearer "+token)
			}
			tt.apply(req)

			rec := httptest.NewRecorder()
			newHandler(m, auth).ServeHTTP(rec, req)

			if tt.wantStatus == http.StatusUnauthorized {
				assertUnauthorized(t, rec, m)
			} else {
				assertRejected(t, rec, m, tt.wantStatus, tt.wantBody)
				if rec.Header().Get("WWW-Authenticate") != "" {
					t.Errorf("M0 rejection carries WWW-Authenticate; auth ran before the local checks")
				}
				if strings.Contains(logs.String(), "reason=auth") {
					t.Errorf("auth rejection logged for an M0 rejection: %q", logs.String())
				}
			}
			assertNoToken(t, token, rec, logs)
		})
	}
}

func TestAuthDisabledServesWithoutAuthorization(t *testing.T) {
	m := &recordingManager{}
	rec := httptest.NewRecorder()
	newHandler(m, authDisabled()).ServeHTTP(rec, newLocalRequest(http.MethodGet, "/apps", ""))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %q)", rec.Code, rec.Body.String())
	}
	if calls := m.Calls(); !slices.Equal(calls, []string{"list"}) {
		t.Errorf("manager calls = %v, want [list]", calls)
	}
}

// TestAuthZeroConfigPanics guards against an authConfig{} literal being
// mistaken for "authentication disabled".
func TestAuthZeroConfigPanics(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("newHandler with a zero authConfig did not panic")
		}
	}()
	newHandler(&recordingManager{}, authConfig{})
}

func TestLoadAuthConfig(t *testing.T) {
	token := randomTestToken(t)

	t.Run("valid token enables", func(t *testing.T) {
		auth, err := loadAuthConfig(envLookup(map[string]string{apiauth.EnvToken: token}))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !auth.configured || !auth.enabled || !auth.matches(token) || auth.matches(token[1:]) {
			t.Fatalf("auth enabled=%v configured=%v does not match exactly the token", auth.enabled, auth.configured)
		}
	})

	disabled := []struct {
		name string
		env  map[string]string
	}{
		{"explicit opt-out", map[string]string{envAuthMode: "disabled"}},
		{"explicit opt-out with empty token", map[string]string{envAuthMode: "disabled", apiauth.EnvToken: ""}},
	}
	for _, tt := range disabled {
		t.Run(tt.name, func(t *testing.T) {
			auth, err := loadAuthConfig(envLookup(tt.env))
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !auth.configured || auth.enabled {
				t.Fatalf("auth configured=%v enabled=%v, want configured and disabled", auth.configured, auth.enabled)
			}
		})
	}

	refused := []struct {
		name    string
		env     map[string]string
		wantErr error  // nil: only a substring is checked
		wantSub string // substring of the error
	}{
		{"unset token fails closed", map[string]string{}, errTokenMissing, "openssl rand -hex 32"},
		{"empty token fails closed", map[string]string{apiauth.EnvToken: ""}, errTokenMissing, "ATLAS_API_AUTH=disabled"},
		{"empty mode is unset", map[string]string{envAuthMode: ""}, errTokenMissing, "ATLAS_API_TOKEN is not set"},
		{"token and opt-out are ambiguous", map[string]string{apiauth.EnvToken: token, envAuthMode: "disabled"}, errAuthAmbiguous, "set only one"},
		{"invalid token and opt-out are ambiguous", map[string]string{apiauth.EnvToken: "short", envAuthMode: "disabled"}, errAuthAmbiguous, "set only one"},
		{"unknown mode", map[string]string{envAuthMode: "off"}, errAuthModeInvalid, "invalid ATLAS_API_AUTH"},
		{"mode is case-sensitive", map[string]string{envAuthMode: "Disabled"}, errAuthModeInvalid, "invalid ATLAS_API_AUTH"},
		{"unknown mode with token", map[string]string{envAuthMode: "enabled", apiauth.EnvToken: token}, errAuthModeInvalid, "invalid ATLAS_API_AUTH"},
		{"whitespace token", map[string]string{apiauth.EnvToken: strings.Repeat(" ", 40)}, nil, "invalid ATLAS_API_TOKEN"},
		{"short token", map[string]string{apiauth.EnvToken: token[:31]}, nil, "invalid ATLAS_API_TOKEN"},
		{"token with newline", map[string]string{apiauth.EnvToken: token + "\n"}, nil, "invalid ATLAS_API_TOKEN"},
		{"token with space", map[string]string{apiauth.EnvToken: token + " "}, nil, "invalid ATLAS_API_TOKEN"},
	}
	for _, tt := range refused {
		t.Run(tt.name, func(t *testing.T) {
			auth, err := loadAuthConfig(envLookup(tt.env))
			if err == nil {
				t.Fatalf("configuration accepted, want an error")
			}
			if tt.wantErr != nil && !errors.Is(err, tt.wantErr) {
				t.Errorf("error = %v, want %v", err, tt.wantErr)
			}
			if !strings.Contains(err.Error(), tt.wantSub) {
				t.Errorf("error = %q, want substring %q", err, tt.wantSub)
			}
			if auth.configured {
				t.Errorf("refused configuration is usable")
			}
			for k, v := range tt.env {
				if k == envAuthMode && v == authModeDisabled {
					continue // the documented literal, not a secret
				}
				if trimmed := strings.TrimSpace(v); len(trimmed) >= 4 && strings.Contains(err.Error(), trimmed) {
					t.Errorf("error %q contains a configured value", err)
				}
			}
		})
	}
}

// TestAuthServerRequiresToken guards newServer, which main uses, with
// authentication enabled. The loopback pin is covered by
// TestSecurityServerIsHardenedAndLoopback.
func TestAuthServerRequiresToken(t *testing.T) {
	token := randomTestToken(t)
	m := &recordingManager{}
	server := newServer(defaultListenAddr(), 0, m, newAuthConfig(token, true), newProxySyncer(context.Background(), m))

	if server.Addr != "127.0.0.1:9000" {
		t.Fatalf("server.Addr = %q, want loopback 127.0.0.1:9000", server.Addr)
	}

	rec := httptest.NewRecorder()
	server.Handler.ServeHTTP(rec, newLocalRequest(http.MethodGet, "/health", ""))
	assertUnauthorized(t, rec, m)

	req := newLocalRequest(http.MethodGet, "/health", "")
	req.Header.Set("Authorization", "Bearer "+token)
	rec = httptest.NewRecorder()
	server.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("authenticated health status = %d, want 200", rec.Code)
	}
}

// TestAuthDeployStreamEndToEnd drives the NDJSON endpoint over a real
// connection, as the CLI does.
func TestAuthDeployStreamEndToEnd(t *testing.T) {
	token := randomTestToken(t)
	m := &recordingManager{}
	srv := httptest.NewServer(newHandler(m, newAuthConfig(token, true)))
	t.Cleanup(srv.Close)

	client := &http.Client{Timeout: 10 * time.Second}

	send := func(t *testing.T, authorization string) *http.Response {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		t.Cleanup(cancel)

		req, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/deploy/stream",
			strings.NewReader(securityValidSpec))
		if err != nil {
			t.Fatalf("create request: %v", err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/x-ndjson")
		if authorization != "" {
			req.Header.Set("Authorization", authorization)
		}

		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("request failed: %v", err)
		}
		t.Cleanup(func() { resp.Body.Close() })
		return resp
	}

	t.Run("with token", func(t *testing.T) {
		resp := send(t, "Bearer "+token)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}

		var success bool
		scanner := bufio.NewScanner(resp.Body)
		for scanner.Scan() {
			var event struct {
				Type        string `json:"type"`
				ContainerID string `json:"container_id"`
			}
			if err := json.Unmarshal(scanner.Bytes(), &event); err != nil {
				t.Fatalf("decode event %q: %v", scanner.Text(), err)
			}
			if event.Type == "success" && event.ContainerID == "cid-demo" {
				success = true
			}
		}
		if err := scanner.Err(); err != nil {
			t.Fatalf("read stream: %v", err)
		}
		if !success {
			t.Fatal("no success event in stream")
		}
		if !slices.Contains(m.Calls(), "deploy-stream demo") {
			t.Errorf("manager calls = %v, want deploy-stream demo", m.Calls())
		}
	})

	t.Run("without token", func(t *testing.T) {
		before := len(m.Calls())
		resp := send(t, "")
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("read body: %v", err)
		}
		if resp.StatusCode != http.StatusUnauthorized || string(body) != unauthorizedBody {
			t.Fatalf("status = %d body %q, want 401 %q", resp.StatusCode, body, unauthorizedBody)
		}
		if ct := resp.Header.Get("Content-Type"); ct != "application/json" {
			t.Errorf("Content-Type = %q, want application/json (no stream started)", ct)
		}
		if calls := m.Calls()[before:]; len(calls) != 0 {
			t.Errorf("manager calls = %v, want none", calls)
		}
	})
}

// TestAuthRejectionLog checks that an auth failure logs exactly one
// reason=auth line with method, path and host, and never the credential.
func TestAuthRejectionLog(t *testing.T) {
	token := randomTestToken(t)
	logs := captureLog(t)
	m := &recordingManager{}

	req := newLocalRequest(http.MethodPost, "/apps/demo/stop", "")
	req.Header.Set("Authorization", "Bearer "+token[:40])

	rec := httptest.NewRecorder()
	newHandler(m, newAuthConfig(token, true)).ServeHTTP(rec, req)
	assertUnauthorized(t, rec, m)

	// Only this test's own entry is compared, so a line logged by another
	// test's goroutine cannot fail it; any other rejection line, such as a
	// duplicate, still does.
	out := logs.String()
	want := `rejected request: reason=auth method="POST" path="/apps/demo/stop" host="127.0.0.1:9000"`
	if got := logLinesContaining(out, "rejected request:"); len(got) != 1 || got[0] != want {
		t.Errorf("rejection log lines = %q, want exactly [%q]; full log %q", got, want, out)
	}
	if got := logLinesContaining(out, "reason=auth"); len(got) != 1 {
		t.Errorf("reason=auth log lines = %q, want exactly one; full log %q", got, out)
	}
	// The credential check scans the whole output, not just this entry.
	if strings.Contains(out, token[:40]) || strings.Contains(out, "Bearer") {
		t.Errorf("log contains the credential: %q", out)
	}
}
