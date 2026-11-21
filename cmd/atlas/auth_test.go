package main

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/rizkyagungnurbaskoro/atlas/internal/apiauth"
)

// These tests use t.Setenv and must not call t.Parallel.

func randomCLIToken(t *testing.T) string {
	t.Helper()
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		t.Fatalf("generate token: %v", err)
	}
	return hex.EncodeToString(b)
}

// unsetToken makes ATLAS_API_TOKEN unset for the test and restores it
// afterwards.
func unsetToken(t *testing.T) {
	t.Helper()
	t.Setenv(apiauth.EnvToken, "")
	if err := os.Unsetenv(apiauth.EnvToken); err != nil {
		t.Fatalf("unset %s: %v", apiauth.EnvToken, err)
	}
}

// controllerStub is an httptest Controller that records the Authorization
// header of every request and answers each CLI path with a success body,
// or with 401 when unauthorized is set.
type controllerStub struct {
	mu           sync.Mutex
	auth         [][]string
	unauthorized bool
	server       *httptest.Server
}

func newControllerStub(t *testing.T, unauthorized bool) *controllerStub {
	t.Helper()
	s := &controllerStub{unauthorized: unauthorized}
	s.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.auth = append(s.auth, slices.Clone(r.Header.Values("Authorization")))
		s.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		if s.unauthorized {
			w.Header().Set("WWW-Authenticate", `Bearer realm="atlas"`)
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprint(w, `{"error":"unauthorized"}`+"\n")
			return
		}

		switch {
		case r.URL.Path == "/redeploy/stream":
			w.Header().Set("Content-Type", "application/x-ndjson")
			fmt.Fprint(w, `{"type":"success","stage":"redeploy","message":"Application redeployed successfully","container_id":"0123456789ab"}`+"\n")
		case r.URL.Path == "/deploy/stream":
			w.Header().Set("Content-Type", "application/x-ndjson")
			fmt.Fprint(w, `{"type":"progress","stage":"container","message":"Container created"}`+"\n")
			fmt.Fprint(w, `{"type":"success","message":"Application deployed","container_id":"cid-demo"}`+"\n")
		case r.Method == http.MethodGet:
			fmt.Fprint(w, `[]`)
		default:
			fmt.Fprint(w, `{"status":"success","container_id":"123"}`)
		}
	}))
	t.Cleanup(s.server.Close)
	return s
}

func (s *controllerStub) requests() [][]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.auth)
}

func writeDeployFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "app.json")
	spec := `{"name":"demo","image":"nginx:alpine","host_port":8082,"container_port":80}`
	if err := os.WriteFile(path, []byte(spec), 0o600); err != nil {
		t.Fatalf("write deploy file: %v", err)
	}
	return path
}

// cliCalls exercises each request path of the CLI against baseURL.
func cliCalls(t *testing.T) []struct {
	name string
	call func(baseURL string) error
} {
	deployFile := writeDeployFile(t)
	return []struct {
		name string
		call func(baseURL string) error
	}{
		{"getJSONAt", func(u string) error {
			var apps []App
			return getJSONAt(u, "/apps", &apps)
		}},
		{"appActionAt stop", func(u string) error { return appActionAt(u, "demo", "stop") }},
		{"appActionAt delete", func(u string) error { return appActionAt(u, "demo", "delete") }},
		{"deployAppAt", func(u string) error { return deployAppAt(u, deployFile) }},
		{"redeployAppAt", func(u string) error { return redeployAppAt(io.Discard, u, deployFile) }},
		{"rollbackAppTo", func(u string) error { return rollbackAppTo(io.Discard, u, "demo") }},
	}
}

func TestCLISendsBearerToken(t *testing.T) {
	token := randomCLIToken(t)
	t.Setenv(apiauth.EnvToken, token)

	for _, tc := range cliCalls(t) {
		t.Run(tc.name, func(t *testing.T) {
			stub := newControllerStub(t, false)
			if err := tc.call(stub.server.URL); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			got := stub.requests()
			want := [][]string{{"Bearer " + token}}
			if !slices.EqualFunc(got, want, slices.Equal[[]string]) {
				t.Fatalf("Authorization headers = %d requests, want exactly one Bearer header on one request", len(got))
			}
		})
	}
}

func TestCLIWithoutTokenSendsNoAuthorization(t *testing.T) {
	unsetToken(t)

	for _, tc := range cliCalls(t) {
		t.Run(tc.name, func(t *testing.T) {
			stub := newControllerStub(t, false)
			if err := tc.call(stub.server.URL); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			got := stub.requests()
			if len(got) != 1 || len(got[0]) != 0 {
				t.Fatalf("Authorization headers = %q, want one request without the header", got)
			}
		})
	}
}

func TestCLIInvalidTokenSendsNoRequest(t *testing.T) {
	valid := randomCLIToken(t)
	invalid := map[string]string{
		"empty":            "",
		"whitespace only":  strings.Repeat(" ", 40),
		"too short":        valid[:31],
		"trailing newline": valid + "\n",
		"trailing CR":      valid + "\r",
		"inner space":      valid[:20] + " " + valid[20:],
	}

	for name, value := range invalid {
		for _, tc := range cliCalls(t) {
			t.Run(name+"/"+tc.name, func(t *testing.T) {
				t.Setenv(apiauth.EnvToken, value)
				stub := newControllerStub(t, false)

				err := tc.call(stub.server.URL)
				if err == nil {
					t.Fatal("expected an error for an invalid token")
				}
				if !strings.Contains(err.Error(), apiauth.EnvToken) {
					t.Errorf("error %q does not name %s", err, apiauth.EnvToken)
				}
				if trimmed := strings.TrimSpace(value); trimmed != "" && strings.Contains(err.Error(), trimmed) {
					t.Errorf("error contains the token value")
				}
				if n := len(stub.requests()); n != 0 {
					t.Errorf("controller received %d requests, want 0", n)
				}
			})
		}
	}
}

func TestCLIUnauthorizedHint(t *testing.T) {
	token := randomCLIToken(t)

	for _, tokenSet := range []bool{true, false} {
		for _, tc := range cliCalls(t) {
			t.Run(fmt.Sprintf("token set %v/%s", tokenSet, tc.name), func(t *testing.T) {
				if tokenSet {
					t.Setenv(apiauth.EnvToken, token)
				} else {
					unsetToken(t)
				}
				stub := newControllerStub(t, true)

				err := tc.call(stub.server.URL)
				if err == nil {
					t.Fatal("expected an error for HTTP 401")
				}
				if !strings.Contains(err.Error(), "HTTP 401") {
					t.Errorf("error %q does not report HTTP 401", err)
				}
				if !strings.Contains(err.Error(), unauthorizedHint) {
					t.Errorf("error %q does not contain the hint %q", err, unauthorizedHint)
				}
				if strings.Contains(err.Error(), token) {
					t.Errorf("error contains the token")
				}
			})
		}
	}
}
