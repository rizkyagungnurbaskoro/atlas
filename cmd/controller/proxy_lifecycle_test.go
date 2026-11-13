package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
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

func (m *proxyLifecycleTestManager) SyncProxyConfig(
	ctx context.Context,
) (string, error) {
	m.syncCalls++

	if m.syncErr != nil {
		return "", m.syncErr
	}

	return "proxy synchronized", nil
}

func TestLifecycleProxySync(t *testing.T) {
	operations := []struct {
		name   string
		method string
		path   string
	}{
		{"stop", http.MethodPost, "/apps/testapp/stop"},
		{"start", http.MethodPost, "/apps/testapp/start"},
		{"restart", http.MethodPost, "/apps/testapp/restart"},
		{"delete", http.MethodDelete, "/apps/testapp"},
	}

	scenarios := []struct {
		name         string
		operationErr error
		syncErr      error
		wantHTTP     int
		wantSync     int
	}{
		{
			name:     "success",
			wantHTTP: http.StatusOK,
			wantSync: 1,
		},
		{
			name:         "operation failure",
			operationErr: errors.New("simulated operation failure"),
			wantHTTP:     http.StatusInternalServerError,
			wantSync:     0,
		},
		{
			name:     "proxy synchronization failure",
			syncErr:  errors.New("proxy unavailable"),
			wantHTTP: http.StatusOK,
			wantSync: 1,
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
			})
		}
	}
}
