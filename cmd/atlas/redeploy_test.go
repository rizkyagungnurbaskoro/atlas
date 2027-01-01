package main

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/rizkyagungnurbaskoro/atlas/internal/appaddr"
)

// Redeploy and rollback CLI (M9, ADR-0009). These tests use t.Setenv and
// must not call t.Parallel.

const (
	cliNewID = "1111111111111111111111111111111111111111111111111111111111111111"
	cliOldID = "2222222222222222222222222222222222222222222222222222222222222222"
)

// clearReachabilityEnv unsets the reachability variables for the test;
// t.Setenv restores them afterwards.
func clearReachabilityEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{appaddr.EnvBaseDomain, appaddr.EnvProxyAddr} {
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
}

func TestReadRedeployStream(t *testing.T) {
	payload := []byte(`{"name":"demo"}`)

	tests := []struct {
		name     string
		stream   string
		wantCode int // 0 means success
		wantErr  string
		wantOut  []string
		notOut   []string
	}{
		{
			name: "success",
			stream: `{"type":"progress","stage":"redeploy","message":"Redeploying application: demo"}
{"type":"success","stage":"redeploy","message":"Application redeployed successfully","container_id":"` + cliNewID + `","previous_container_id":"` + cliOldID + `","readiness":"ready"}
`,
			wantOut: []string{
				"[REDEPLOY] Redeploying application: demo",
				"Application redeployed successfully!",
				"Status:       redeployed",
				"Readiness:    ready",
				"Container ID: " + cliNewID,
				"Previous:     " + cliOldID,
				"URL:          http://demo.localhost:8080",
			},
		},
		{
			name: "success with an unsafe previous ID",
			stream: `{"type":"success","container_id":"` + cliNewID + `","previous_container_id":"x\u001b[31m"}
`,
			wantOut: []string{"Container ID: " + cliNewID},
			notOut:  []string{"Previous:", "\x1b"},
		},
		{
			name:     "success without a valid container ID",
			stream:   `{"type":"success","container_id":"not-hex"}` + "\n",
			wantCode: 2,
			wantErr:  "without a valid container ID",
		},
		{
			name: "failed and restored",
			stream: `{"type":"progress","stage":"rollback","message":"Removing new version: demo"}
{"type":"error","stage":"rollback","message":"Redeploy failed; the previous version was restored","rollback":"restored","container_id":"` + cliOldID + `","readiness":"ready"}
`,
			wantCode: 1,
			wantErr:  "redeploy failed: Redeploy failed; the previous version was restored",
			wantOut:  []string{"[ROLLBACK] Removing new version: demo", "Previous version restored.", "Readiness:    ready", "Container ID: " + cliOldID},
		},
		{
			name: "controller shutdown rolled back",
			stream: `{"type":"progress","stage":"rollback","message":"Controller is shutting down; rolling back"}
{"type":"error","stage":"rollback","message":"Redeploy failed; the previous version was restored","rollback":"restored","container_id":"` + cliOldID + `","readiness":"ready"}
`,
			wantCode: 1,
			wantErr:  "redeploy failed: Redeploy failed; the previous version was restored",
			wantOut:  []string{"[ROLLBACK] Controller is shutting down; rolling back", "Previous version restored.", "Container ID: " + cliOldID},
		},
		{
			name:     "controller shutdown before any change",
			stream:   `{"type":"error","stage":"redeploy","message":"Redeploy canceled: the controller is shutting down; nothing changed"}` + "\n",
			wantCode: 1,
			wantErr:  "redeploy failed: Redeploy canceled: the controller is shutting down; nothing changed",
			notOut:   []string{"restored"},
		},
		{
			name:     "failed before any change",
			stream:   `{"type":"error","stage":"redeploy","message":"Docker image not found in registry"}` + "\n",
			wantCode: 1,
			wantErr:  "redeploy failed: Docker image not found in registry",
			notOut:   []string{"restored"},
		},
		{
			name:     "failed and not restored",
			stream:   `{"type":"error","stage":"rollback","message":"Redeploy failed and the previous version was not restored; run: atlas apps rollback demo --yes","rollback":"failed"}` + "\n",
			wantCode: 2,
			wantErr:  "previous version was not restored",
		},
		{
			name:     "unknown rollback value",
			stream:   `{"type":"error","stage":"rollback","message":"x","rollback":"partially"}` + "\n",
			wantCode: 2,
			wantErr:  "not restored",
		},
		{
			name:     "stream ends without a result",
			stream:   `{"type":"progress","stage":"redeploy","message":"Keeping current version as demo_previous"}` + "\n",
			wantCode: 2,
			wantErr:  "ended without a final result; check: atlas apps list; if demo_previous exists, run: atlas apps rollback demo --yes",
		},
		{
			name:     "malformed event",
			stream:   `{"type":` + "\n",
			wantCode: 2,
			wantErr:  "read redeploy progress",
		},
		{
			name:     "unknown event type",
			stream:   `{"type":"mystery"}` + "\n",
			wantCode: 2,
			wantErr:  "unknown redeploy event type",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer
			err := readRedeployStream(&out, strings.NewReader(tt.stream), payload, defaultReach)

			if tt.wantCode == 0 {
				if err != nil {
					t.Fatalf("error = %v, want success", err)
				}
			} else {
				if err == nil {
					t.Fatalf("error = nil, want exit code %d", tt.wantCode)
				}
				if got := exitCode(err); got != tt.wantCode {
					t.Errorf("exit code = %d, want %d (err %v)", got, tt.wantCode, err)
				}
				if !strings.Contains(err.Error(), tt.wantErr) {
					t.Errorf("error = %q, want substring %q", err, tt.wantErr)
				}
			}
			for _, want := range tt.wantOut {
				if !strings.Contains(out.String(), want) {
					t.Errorf("output lacks %q:\n%s", want, out.String())
				}
			}
			for _, notWant := range tt.notOut {
				if strings.Contains(out.String(), notWant) {
					t.Errorf("output contains %q:\n%s", notWant, out.String())
				}
			}
		})
	}
}

func TestRedeployAppAtHTTPResponses(t *testing.T) {
	clearReachabilityEnv(t)
	deployFile := writeDeployFile(t)

	tests := []struct {
		name        string
		status      int
		contentType string
		body        string
		wantErr     string
		wantCode    int
	}{
		{name: "old controller", status: http.StatusNotFound, contentType: "text/plain; charset=utf-8",
			body: "404 page not found\n", wantErr: "controller does not support redeploy; upgrade it", wantCode: 1},
		{name: "application not found", status: http.StatusNotFound, contentType: "application/json",
			body: `{"error":"Not Found"}`, wantErr: `redeploy failed (HTTP 404): {"error":"Not Found"}`, wantCode: 1},
		{name: "busy", status: http.StatusConflict, contentType: "application/json",
			body: `{"error":"Application operation in progress"}`, wantErr: "HTTP 409", wantCode: 1},
		{name: "controller shutting down", status: http.StatusServiceUnavailable, contentType: "application/json",
			body:    `{"error":"Controller is shutting down; retry after it restarts"}`,
			wantErr: `redeploy failed (HTTP 503): {"error":"Controller is shutting down; retry after it restarts"}`, wantCode: 1},
		{name: "unauthorized", status: http.StatusUnauthorized, contentType: "application/json",
			body: `{"error":"unauthorized"}`, wantErr: unauthorizedHint, wantCode: 1},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != "/redeploy/stream" {
					t.Errorf("request %s %s, want POST /redeploy/stream", r.Method, r.URL.Path)
				}
				if ct := r.Header.Get("Content-Type"); ct != "application/json" {
					t.Errorf("Content-Type = %q", ct)
				}
				w.Header().Set("Content-Type", tt.contentType)
				w.WriteHeader(tt.status)
				fmt.Fprint(w, tt.body)
			}))
			defer server.Close()

			err := redeployAppAt(&bytes.Buffer{}, server.URL, deployFile)
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("error = %v, want %q", err, tt.wantErr)
			}
			if got := exitCode(err); got != tt.wantCode {
				t.Errorf("exit code = %d, want %d", got, tt.wantCode)
			}
		})
	}
}

func TestRollbackAppTo(t *testing.T) {
	tests := []struct {
		name        string
		status      int
		contentType string
		body        string
		wantErr     string
		wantOut     []string
		notOut      []string
	}{
		{
			name: "restored", status: http.StatusOK, contentType: "application/json",
			body: `{"status":"rolled_back","container_id":"` + cliOldID + `","removed_container_id":"` + cliNewID +
				`","proxy_sync":"synced","readiness":"ready","readiness_reason":""}`,
			wantOut: []string{"Application:  demo", "Status:       rolled_back", "Container ID: " + cliOldID,
				"Removed:      " + cliNewID, "Readiness:    ready", "Proxy sync:   synced"},
		},
		{
			name: "restored but proxy sync failed", status: http.StatusOK, contentType: "application/json",
			body:    `{"status":"rolled_back","container_id":"` + cliOldID + `","removed_container_id":"","proxy_sync":"failed"}`,
			wantOut: []string{"Status:       rolled_back", "Proxy sync:   failed"},
		},
		{
			name: "restored without a candidate, not ready", status: http.StatusOK, contentType: "application/json",
			body:    `{"status":"rolled_back","container_id":"` + cliOldID + `","removed_container_id":"","readiness":"not_ready","readiness_reason":"timeout"}`,
			wantOut: []string{"Readiness:    not_ready", "Warning: application is not ready (timeout); check: atlas apps logs demo"},
			notOut:  []string{"Removed:", "Proxy sync:"},
		},
		{
			name: "no previous version", status: http.StatusNotFound, contentType: "application/json",
			body:    `{"error":"No previous version to roll back to"}`,
			wantErr: `rollback failed (HTTP 404): {"error":"No previous version to roll back to"}`,
		},
		{
			name: "old controller", status: http.StatusNotFound, contentType: "text/plain; charset=utf-8",
			body: "404 page not found\n", wantErr: "controller does not support rollback; upgrade it",
		},
		{
			name: "anomaly", status: http.StatusConflict, contentType: "application/json",
			body: `{"error":"Conflict"}`, wantErr: "HTTP 409",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != "/apps/demo/rollback" {
					t.Errorf("request %s %s, want POST /apps/demo/rollback", r.Method, r.URL.Path)
				}
				w.Header().Set("Content-Type", tt.contentType)
				w.WriteHeader(tt.status)
				fmt.Fprint(w, tt.body)
			}))
			defer server.Close()

			var out bytes.Buffer
			err := rollbackAppTo(&out, server.URL, "demo")
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("error = %v", err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("error = %v, want %q", err, tt.wantErr)
			}
			for _, want := range tt.wantOut {
				if !strings.Contains(out.String(), want) {
					t.Errorf("output lacks %q:\n%s", want, out.String())
				}
			}
			for _, notWant := range tt.notOut {
				if strings.Contains(out.String(), notWant) {
					t.Errorf("output contains %q:\n%s", notWant, out.String())
				}
			}
		})
	}
}

func TestRollbackAppToRejectsBadNames(t *testing.T) {
	for _, name := range []string{"", " ", "a/b", "a?b", `a\b`, "a#b"} {
		if err := rollbackAppTo(&bytes.Buffer{}, "http://127.0.0.1:1", name); err == nil {
			t.Errorf("rollbackAppTo(%q) = nil, want error", name)
		}
	}
}

func TestExitCode(t *testing.T) {
	if got := exitCode(errors.New("x")); got != 1 {
		t.Errorf("plain error exit code = %d, want 1", got)
	}
	wrapped := fmt.Errorf("outer: %w", &exitCodeError{code: 2, err: errors.New("x")})
	if got := exitCode(wrapped); got != 2 {
		t.Errorf("wrapped exit code = %d, want 2", got)
	}
}
