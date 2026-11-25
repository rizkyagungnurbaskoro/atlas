package main

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/rizkyagungnurbaskoro/atlas/internal/apiauth"
	"github.com/rizkyagungnurbaskoro/atlas/internal/controladdr"
)

// These tests use t.Setenv and must not call t.Parallel.

// unsetEnv makes name unset for the test and restores it afterwards.
func unsetEnv(t *testing.T, name string) {
	t.Helper()
	t.Setenv(name, "")
	if err := os.Unsetenv(name); err != nil {
		t.Fatalf("unset %s: %v", name, err)
	}
}

// countingTransport replaces http.DefaultTransport for the test and counts
// every round trip, failing each one, so a test can prove no request left
// the CLI.
type countingTransport struct {
	calls atomic.Int32
}

func (c *countingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	c.calls.Add(1)
	return nil, errors.New("countingTransport: no request expected")
}

func installCountingTransport(t *testing.T) *countingTransport {
	t.Helper()
	ct := &countingTransport{}
	prev := http.DefaultTransport
	http.DefaultTransport = ct
	t.Cleanup(func() { http.DefaultTransport = prev })
	return ct
}

// topLevelCalls exercises the env-resolving wrappers used by main.
func topLevelCalls(t *testing.T) []struct {
	name string
	call func() error
} {
	deployFile := writeDeployFile(t)
	return []struct {
		name string
		call func() error
	}{
		{"apps list", listApps},
		{"apps deploy", func() error { return deployApp(deployFile) }},
		{"apps stop", func() error { return appAction("demo", "stop") }},
	}
}

func TestControllerBaseURLDefault(t *testing.T) {
	unsetEnv(t, controladdr.EnvURL)

	got, err := controllerBaseURL()
	if err != nil || got != "http://127.0.0.1:9000" {
		t.Fatalf("controllerBaseURL() = (%q, %v), want default http://127.0.0.1:9000", got, err)
	}
}

func TestCLIUsesControllerURLFromEnv(t *testing.T) {
	for _, withToken := range []bool{false, true} {
		for _, tc := range topLevelCalls(t) {
			t.Run(tc.name, func(t *testing.T) {
				token := randomCLIToken(t)
				if withToken {
					t.Setenv(apiauth.EnvToken, token)
				} else {
					unsetToken(t)
				}
				stub := newControllerStub(t, false)
				// A trailing slash is normalized away, so paths stay "/apps", not "//apps".
				t.Setenv(controladdr.EnvURL, stub.server.URL+"/")

				if err := tc.call(); err != nil {
					t.Fatalf("unexpected error: %v", err)
				}

				got := stub.requests()
				if len(got) != 1 {
					t.Fatalf("controller received %d requests, want 1", len(got))
				}
				if withToken && (len(got[0]) != 1 || got[0][0] != "Bearer "+token) {
					t.Errorf("request did not carry exactly one Bearer token")
				}
			})
		}
	}
}

func TestCLIInvalidControllerURLSendsNoRequest(t *testing.T) {
	stub := newControllerStub(t, false)
	invalid := map[string]string{
		"empty":        "",
		"path":         stub.server.URL + "/x",
		"https":        strings.Replace(stub.server.URL, "http://", "https://", 1),
		"credentials":  strings.Replace(stub.server.URL, "http://", "http://u:hunter2pass@", 1),
		"non-loopback": "http://example.invalid:9000",
		"no scheme":    strings.TrimPrefix(stub.server.URL, "http://"),
	}

	for name, value := range invalid {
		for _, tc := range topLevelCalls(t) {
			t.Run(name+"/"+tc.name, func(t *testing.T) {
				unsetToken(t)
				t.Setenv(controladdr.EnvURL, value)
				before := len(stub.requests())
				transport := installCountingTransport(t)

				err := tc.call()
				if err == nil {
					t.Fatal("expected an error for an invalid ATLAS_CONTROLLER_URL")
				}
				if !strings.HasPrefix(err.Error(), "invalid "+controladdr.EnvURL+": ") {
					t.Errorf("error %q does not start with %q", err, "invalid "+controladdr.EnvURL+": ")
				}
				if strings.Contains(err.Error(), "hunter2pass") || (value != "" && strings.Contains(err.Error(), value)) {
					t.Errorf("error %q contains the configured value", err)
				}
				if n := len(stub.requests()) - before; n != 0 {
					t.Errorf("controller received %d requests, want 0", n)
				}
				if n := transport.calls.Load(); n != 0 {
					t.Errorf("transport saw %d requests, want 0", n)
				}
			})
		}
	}
}

func TestNewControllerRequestTokenGuard(t *testing.T) {
	tests := []struct {
		url     string
		allowed bool
	}{
		{"http://127.0.0.1:9000/apps", true},
		{"http://localhost:19000/apps", false}, // names are never trusted; env URLs are normalized to 127.0.0.1
		{"http://LOCALHOST:19000/apps", false},
		{"http://[::1]:9000/apps", true},
		{"HTTP://127.0.0.1:9000/apps", true},
		{"http://example.invalid:9000/apps", false},
		{"https://127.0.0.1:9000/apps", false},
		{"http://0.0.0.0:9000/apps", false},
		{"http://127.0.0.2:9000/apps", false},
		{"http://[::1%25lo0]:9000/apps", false},
		{"http://localhost.:9000/apps", false},
		{"http://127.0.0.1.example.invalid:9000/apps", false},
	}

	token := randomCLIToken(t)

	for _, tt := range tests {
		t.Run(tt.url, func(t *testing.T) {
			t.Setenv(apiauth.EnvToken, token)

			req, err := newControllerRequest(context.Background(), http.MethodGet, tt.url, nil)
			if tt.allowed {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if req.Header.Get("Authorization") != "Bearer "+token {
					t.Errorf("Authorization header not set")
				}
				return
			}

			if !errors.Is(err, errTokenNonLoopback) {
				t.Fatalf("error = %v, want %v", err, errTokenNonLoopback)
			}
			if req != nil {
				t.Errorf("request returned with the error")
			}
			if strings.Contains(err.Error(), token) {
				t.Errorf("error contains the token")
			}
		})
	}
}

// TestNewControllerRequestWithoutTokenAllowsAnyURL pins that the guard only
// applies when a token would be sent: the *At seams keep their behaviour.
func TestNewControllerRequestWithoutTokenAllowsAnyURL(t *testing.T) {
	unsetToken(t)

	req, err := newControllerRequest(context.Background(), http.MethodGet, "http://example.invalid:9000/apps", nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, ok := req.Header["Authorization"]; ok {
		t.Errorf("Authorization header set without a token")
	}
}

func TestCLITokenGuardSendsNoRequest(t *testing.T) {
	t.Setenv(apiauth.EnvToken, randomCLIToken(t))

	for _, tc := range cliCalls(t) {
		t.Run(tc.name, func(t *testing.T) {
			transport := installCountingTransport(t)

			err := tc.call("http://example.invalid:9000")
			if !errors.Is(err, errTokenNonLoopback) {
				t.Fatalf("error = %v, want %v", err, errTokenNonLoopback)
			}
			if n := transport.calls.Load(); n != 0 {
				t.Errorf("transport saw %d requests, want 0", n)
			}
		})
	}
}

func TestWriteAtlasHomeNotice(t *testing.T) {
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatalf("get working directory: %v", err)
	}
	want := "Note: ATLAS_HOME is not set or empty; using the current directory " + cwd +
		". Set ATLAS_HOME to a fixed directory so later runs of atlas init use the same proxy configuration.\n"

	tests := []struct {
		name  string
		setup func(t *testing.T)
		want  string
	}{
		{"unset", func(t *testing.T) { unsetEnv(t, "ATLAS_HOME") }, want},
		{"empty", func(t *testing.T) { t.Setenv("ATLAS_HOME", "") }, want},
		{"whitespace", func(t *testing.T) { t.Setenv("ATLAS_HOME", "  ") }, want},
		{"set", func(t *testing.T) { t.Setenv("ATLAS_HOME", t.TempDir()) }, ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.setup(t)

			var buf bytes.Buffer
			writeAtlasHomeNotice(&buf)
			if buf.String() != tt.want {
				t.Fatalf("notice = %q, want %q", buf.String(), tt.want)
			}
		})
	}
}
