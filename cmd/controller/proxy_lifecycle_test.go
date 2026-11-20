package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	atlasdocker "github.com/rizkyagungnurbaskoro/atlas/internal/docker"
)

// Simulates lifecycle operations and proxy synchronization
// without requiring Docker Desktop.
type proxyLifecycleTestManager struct {
	AppManager

	operationErr   error
	syncErr        error
	operationCalls int
	operationName  string
	syncCalls      int
}

func (m *proxyLifecycleTestManager) StopApp(
	ctx context.Context,
	id string,
) error {
	m.operationCalls++
	m.operationName = "stop"
	return m.operationErr
}

func (m *proxyLifecycleTestManager) StartApp(
	ctx context.Context,
	id string,
) error {
	m.operationCalls++
	m.operationName = "start"
	return m.operationErr
}

func (m *proxyLifecycleTestManager) RestartApp(
	ctx context.Context,
	id string,
) error {
	m.operationCalls++
	m.operationName = "restart"
	return m.operationErr
}

func (m *proxyLifecycleTestManager) DeleteApp(
	ctx context.Context,
	id string,
) error {
	m.operationCalls++
	m.operationName = "delete"
	return m.operationErr
}

func (m *proxyLifecycleTestManager) ReconcileProxyConfig(
	ctx context.Context,
) (atlasdocker.ProxyReconcileResult, error) {
	m.syncCalls++

	if m.syncErr != nil {
		return atlasdocker.ProxyReconcileResult{}, m.syncErr
	}

	return atlasdocker.ProxyReconcileResult{Changed: true, Routes: 1}, nil
}

func TestLifecycleProxySync(t *testing.T) {
	operations := []struct {
		name   string
		method string
		path   string
		status string
	}{
		{"stop", http.MethodPost, "/apps/testapp/stop", "stopped"},
		{"start", http.MethodPost, "/apps/testapp/start", "running"},
		{"restart", http.MethodPost, "/apps/testapp/restart", "restarted"},
		{"delete", http.MethodDelete, "/apps/testapp", "deleted"},
	}

	scenarios := []struct {
		name         string
		operationErr error
		syncErr      error
		wantHTTP     int
		wantSync     int
		wantOutcome  string // proxy_sync field; "" means absent
	}{
		{
			name:        "success",
			wantHTTP:    http.StatusOK,
			wantSync:    1,
			wantOutcome: "synced",
		},
		{
			name:         "operation failure",
			operationErr: errors.New("simulated operation failure"),
			wantHTTP:     http.StatusInternalServerError,
			wantSync:     0,
		},
		{
			name:        "proxy synchronization failure",
			syncErr:     errors.New("proxy unavailable"),
			wantHTTP:    http.StatusOK,
			wantSync:    1,
			wantOutcome: "failed",
		},
	}

	for _, operation := range operations {
		for _, scenario := range scenarios {
			t.Run(operation.name+"/"+scenario.name, func(t *testing.T) {
				manager := &proxyLifecycleTestManager{
					operationErr: scenario.operationErr,
					syncErr:      scenario.syncErr,
				}

				req := httptest.NewRequest(
					operation.method,
					operation.path,
					nil,
				)

				rec := httptest.NewRecorder()

				newRouter(manager).ServeHTTP(rec, req)

				if rec.Code != scenario.wantHTTP {
					t.Errorf(
						"expected HTTP %d, got %d: %s",
						scenario.wantHTTP,
						rec.Code,
						rec.Body.String(),
					)
				}

				if manager.operationCalls != 1 {
					t.Errorf(
						"expected 1 lifecycle call, got %d",
						manager.operationCalls,
					)
				}

				if manager.operationName != operation.name {
					t.Errorf(
						"expected operation %s, got %s",
						operation.name,
						manager.operationName,
					)
				}

				if manager.syncCalls != scenario.wantSync {
					t.Errorf(
						"expected %d proxy sync calls, got %d",
						scenario.wantSync,
						manager.syncCalls,
					)
				}

				var body map[string]string
				if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
					t.Fatalf("decode response %q: %v", rec.Body.String(), err)
				}

				outcome, hasOutcome := body["proxy_sync"]
				if scenario.wantOutcome == "" {
					if hasOutcome {
						t.Errorf("unexpected proxy_sync %q in error response", outcome)
					}
				} else if outcome != scenario.wantOutcome {
					t.Errorf("proxy_sync = %q, want %q", outcome, scenario.wantOutcome)
				}

				if scenario.wantHTTP == http.StatusOK {
					if body["status"] != operation.status || body["container_id"] != "testapp" {
						t.Errorf("response %v, want status %q and container_id testapp", body, operation.status)
					}
				}

				if strings.Contains(rec.Body.String(), "proxy unavailable") {
					t.Errorf("response leaks the proxy error text: %s", rec.Body.String())
				}
			})
		}
	}
}
