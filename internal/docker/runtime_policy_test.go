package docker

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
)

// These tests run against fake Engine APIs and never touch a daemon.

// createRuntimePolicy decodes the runtime-relevant HostConfig fields
// from a POST /containers/create body.
func createRuntimePolicy(t *testing.T, body []byte) (container.RestartPolicy, container.LogConfig) {
	t.Helper()

	var req struct {
		HostConfig struct {
			RestartPolicy container.RestartPolicy
			LogConfig     container.LogConfig
		}
	}
	if err := json.Unmarshal(body, &req); err != nil {
		t.Fatalf("decode container create body: %v", err)
	}
	return req.HostConfig.RestartPolicy, req.HostConfig.LogConfig
}

func assertRuntimePolicy(t *testing.T, requests []engineRequest) {
	t.Helper()

	creates := 0
	for _, req := range requests {
		if req.String() != reqContainerCreate {
			continue
		}
		creates++

		policy, logConfig := createRuntimePolicy(t, req.Body)
		if policy.Name != container.RestartPolicyUnlessStopped || policy.MaximumRetryCount != 0 {
			t.Errorf("RestartPolicy = %+v, want {Name: unless-stopped}", policy)
		}
		wantLog := container.LogConfig{
			Type:   "json-file",
			Config: map[string]string{"max-size": "10m", "max-file": "3"},
		}
		if !reflect.DeepEqual(logConfig, wantLog) {
			t.Errorf("LogConfig = %+v, want %+v", logConfig, wantLog)
		}
	}
	if creates != 1 {
		t.Fatalf("container create requests = %d, want 1", creates)
	}
}

func TestDeployCreateBodyHasRuntimePolicy(t *testing.T) {
	engine := &fakeEngine{}
	m := newFakeEngineManager(t, engine)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if _, err := m.DeployFromSpecWithProgress(ctx, cleanupTestSpec(), nil); err != nil {
		t.Fatalf("deploy error = %v, want nil", err)
	}

	assertRuntimePolicy(t, engine.log())
}

func TestCreateProxyBodyHasRuntimePolicy(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "default.conf")
	if err := os.WriteFile(configPath, []byte("server {}\n"), 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}

	engine := &fakeEngine{}
	m := newFakeEngineManager(t, engine)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	id, err := m.createProxyWithOptions(ctx, configPath, defaultProxyOptions())
	if err != nil {
		t.Fatalf("create proxy error = %v, want nil", err)
	}
	if id != fakeContainerID {
		t.Errorf("proxy ID = %q, want %q", id, fakeContainerID)
	}

	requests := engine.log()
	assertRuntimePolicy(t, requests)

	// Creating must never start, update, or remove anything.
	for _, req := range requests {
		if strings.HasSuffix(req.Path, "/start") ||
			strings.HasSuffix(req.Path, "/update") ||
			req.Method == http.MethodDelete {
			t.Errorf("unexpected request during proxy create: %s", req)
		}
	}
}

const fakeProxyID = "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"

// proxyPolicyEngine serves GET /containers/atlas-proxy/json and
// POST /containers/{id}/update, recording every request.
type proxyPolicyEngine struct {
	t            *testing.T
	inspect      func(w http.ResponseWriter) // nil: 404
	updateStatus int

	mu       sync.Mutex
	requests []engineRequest
}

func (f *proxyPolicyEngine) log() []engineRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]engineRequest(nil), f.requests...)
}

func (f *proxyPolicyEngine) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := apiVersionPrefix.ReplaceAllString(r.URL.Path, "")
	body, _ := io.ReadAll(r.Body)

	f.mu.Lock()
	f.requests = append(f.requests, engineRequest{Method: r.Method, Path: path, Query: r.URL.Query(), Body: body})
	f.mu.Unlock()

	switch {
	case r.Method == http.MethodGet && path == "/containers/"+atlasProxyContainer+"/json":
		if f.inspect == nil {
			writeEngineError(w, http.StatusNotFound)
			return
		}
		f.inspect(w)
	case r.Method == http.MethodPost && path == "/containers/"+fakeProxyID+"/update":
		status := statusOr(f.updateStatus, http.StatusOK)
		if status != http.StatusOK {
			writeEngineError(w, status)
			return
		}
		writeEngineJSON(w, status, map[string]any{"Warnings": []string{}})
	default:
		f.t.Errorf("fake engine: unexpected request %s %s", r.Method, path)
		writeEngineError(w, http.StatusNotImplemented)
	}
}

func proxyInspect(labels map[string]string, policy string) func(w http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		writeEngineJSON(w, http.StatusOK, map[string]any{
			"Id":   fakeProxyID,
			"Name": "/" + atlasProxyContainer,
			"Config": map[string]any{
				"Image":  atlasProxyImage,
				"Labels": labels,
			},
			"HostConfig": map[string]any{
				"RestartPolicy": map[string]any{"Name": policy},
			},
			"State": map[string]any{"Running": true},
		})
	}
}

func newProxyPolicyManager(t *testing.T, engine *proxyPolicyEngine) *Manager {
	t.Helper()

	engine.t = t
	srv := httptest.NewServer(engine)
	t.Cleanup(srv.Close)

	cli, err := client.New(
		client.WithHost("tcp://"+srv.Listener.Addr().String()),
		client.WithAPIVersion(client.MaxAPIVersion),
	)
	if err != nil {
		t.Fatalf("create fake engine client: %v", err)
	}
	t.Cleanup(func() { _ = cli.Close() })

	return &Manager{client: cli}
}

func TestEnsureAtlasProxyRestartPolicy(t *testing.T) {
	proxyLabels := map[string]string{"atlas.proxy": "true"}
	inspectReq := "GET /containers/" + atlasProxyContainer + "/json"
	updateReq := "POST /containers/" + fakeProxyID + "/update"

	tests := []struct {
		name         string
		inspect      func(w http.ResponseWriter)
		updateStatus int
		wantErr      string // "" means success
		wantOrder    []string
	}{
		{
			name:      "already unless-stopped is a no-op",
			inspect:   proxyInspect(proxyLabels, "unless-stopped"),
			wantOrder: []string{inspectReq},
		},
		{
			name:      "no restart policy is updated",
			inspect:   proxyInspect(proxyLabels, ""),
			wantOrder: []string{inspectReq, updateReq},
		},
		{
			name:      "policy no is updated",
			inspect:   proxyInspect(proxyLabels, "no"),
			wantOrder: []string{inspectReq, updateReq},
		},
		{
			name:      "policy always is converged to unless-stopped",
			inspect:   proxyInspect(proxyLabels, "always"),
			wantOrder: []string{inspectReq, updateReq},
		},
		{
			name:      "missing proxy is an error",
			wantErr:   `proxy "atlas-proxy" does not exist`,
			wantOrder: []string{inspectReq},
		},
		{
			name:      "unlabeled container is refused",
			inspect:   proxyInspect(map[string]string{"atlas.managed": "true"}, "no"),
			wantErr:   "not labeled atlas.proxy=true",
			wantOrder: []string{inspectReq},
		},
		{
			name:      "label with wrong value is refused",
			inspect:   proxyInspect(map[string]string{"atlas.proxy": "false"}, "no"),
			wantErr:   "not labeled atlas.proxy=true",
			wantOrder: []string{inspectReq},
		},
		{
			name: "inspect failure is reported",
			inspect: func(w http.ResponseWriter) {
				writeEngineError(w, http.StatusInternalServerError)
			},
			wantErr:   `inspect proxy "atlas-proxy"`,
			wantOrder: []string{inspectReq},
		},
		{
			name:         "update failure is reported",
			inspect:      proxyInspect(proxyLabels, "no"),
			updateStatus: http.StatusInternalServerError,
			wantErr:      "update proxy \"atlas-proxy\" restart policy",
			wantOrder:    []string{inspectReq, updateReq},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			engine := &proxyPolicyEngine{inspect: tt.inspect, updateStatus: tt.updateStatus}
			m := newProxyPolicyManager(t, engine)

			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()

			err := m.EnsureAtlasProxyRestartPolicy(ctx)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("error = %v, want nil", err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("error = %v, want substring %q", err, tt.wantErr)
			}

			requests := engine.log()
			got := make([]string, 0, len(requests))
			for _, req := range requests {
				got = append(got, req.String())
			}
			if !reflect.DeepEqual(got, tt.wantOrder) {
				t.Fatalf("request order:\n got %q\nwant %q", got, tt.wantOrder)
			}

			for _, req := range requests {
				if req.String() != updateReq {
					continue
				}
				var body struct {
					RestartPolicy container.RestartPolicy
					Memory        int64
					NanoCpus      int64
					CPUShares     int64
				}
				if err := json.Unmarshal(req.Body, &body); err != nil {
					t.Fatalf("decode update body: %v", err)
				}
				if body.Memory != 0 || body.NanoCpus != 0 || body.CPUShares != 0 {
					t.Errorf("update changes resource limits: Memory=%d NanoCpus=%d CPUShares=%d, want all 0 (unchanged)",
						body.Memory, body.NanoCpus, body.CPUShares)
				}
				if body.RestartPolicy.Name != container.RestartPolicyUnlessStopped {
					t.Errorf("update RestartPolicy = %+v, want unless-stopped", body.RestartPolicy)
				}
			}
		})
	}
}

func TestRuntimeLogConfigIsFreshPerCall(t *testing.T) {
	first := runtimeLogConfig()
	first.Config["max-size"] = "1g"

	if got := runtimeLogConfig().Config["max-size"]; got != runtimeLogMaxSize {
		t.Fatalf("max-size = %q after mutating a previous result, want %q", got, runtimeLogMaxSize)
	}
}
