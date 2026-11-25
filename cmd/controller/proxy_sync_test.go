package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	atlasdocker "github.com/rizkyagungnurbaskoro/atlas/internal/docker"
)

// Test manager that simulates deployment and proxy
// synchronization without requiring Docker Desktop.
type proxySyncTestManager struct {
	AppManager

	deployErr error
	syncErr   error
	syncCalls int
}

func (m *proxySyncTestManager) DeployFromSpecWithProgress(
	ctx context.Context,
	spec atlasdocker.DeploySpec,
	reporter atlasdocker.ProgressReporter,
) (string, error) {
	if m.deployErr != nil {
		return "", m.deployErr
	}

	return "test-container-id", nil
}

func (m *proxySyncTestManager) ReconcileProxyConfig(
	ctx context.Context,
) (atlasdocker.ProxyReconcileResult, error) {
	m.syncCalls++

	if m.syncErr != nil {
		return atlasdocker.ProxyReconcileResult{}, m.syncErr
	}

	return atlasdocker.ProxyReconcileResult{Changed: true, Routes: 1}, nil
}

func TestStreamingDeploymentProxySync(t *testing.T) {
	tests := []struct {
		name      string
		deployErr error
		syncErr   error
		wantSync  int
		wantEvent string
		wantProxy string // proxy progress message; "" means none
	}{
		{
			name:      "successful deployment synchronizes proxy",
			wantSync:  1,
			wantEvent: "success",
			wantProxy: "Proxy routes synchronized",
		},
		{
			name:      "failed deployment does not synchronize",
			deployErr: errors.New("simulated deployment failure"),
			wantSync:  0,
			wantEvent: "error",
		},
		{
			name:      "proxy failure does not undo deployment",
			syncErr:   errors.New("proxy unavailable"),
			wantSync:  1,
			wantEvent: "success",
			wantProxy: "Proxy sync failed; it will be retried automatically",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			manager := &proxySyncTestManager{
				deployErr: tt.deployErr,
				syncErr:   tt.syncErr,
			}

			body := `{
				"name": "atlas-sync-test",
				"image": "nginx:stable-alpine",
				"host_port": 8130,
				"container_port": 80,
				"memory_mb": 256,
				"cpus": 0.5
			}`

			req := httptest.NewRequest(
				http.MethodPost,
				"/deploy/stream",
				strings.NewReader(body),
			)

			rec := httptest.NewRecorder()

			newRouter(manager).ServeHTTP(rec, req)

			if rec.Code != http.StatusOK {
				t.Fatalf(
					"unexpected HTTP status: %d, body: %s",
					rec.Code,
					rec.Body.String(),
				)
			}

			if manager.syncCalls != tt.wantSync {
				t.Errorf(
					"expected %d proxy sync calls, got %d",
					tt.wantSync,
					manager.syncCalls,
				)
			}

			proxyEvent := `{"type":"progress","stage":"proxy","message":"` + tt.wantProxy + `"}`
			if tt.wantProxy == "" {
				if strings.Contains(rec.Body.String(), `"stage":"proxy"`) {
					t.Errorf("unexpected proxy event: %s", rec.Body.String())
				}
			} else if !strings.Contains(rec.Body.String(), proxyEvent) {
				t.Errorf("expected proxy event %s, got: %s", proxyEvent, rec.Body.String())
			}

			if strings.Contains(rec.Body.String(), "proxy unavailable") {
				t.Errorf("stream leaks the proxy error text: %s", rec.Body.String())
			}

			expectedEvent := `"type":"` + tt.wantEvent + `"`

			if !strings.Contains(
				rec.Body.String(),
				expectedEvent,
			) {
				t.Errorf(
					"expected %s event, got: %s",
					tt.wantEvent,
					rec.Body.String(),
				)
			}
		})
	}
}
