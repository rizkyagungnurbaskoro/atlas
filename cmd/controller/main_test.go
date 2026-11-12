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

func TestHealthEndpoint(t *testing.T) {
	// No Docker connection needed for the health endpoint.
	router := newRouter(nil)

	req := httptest.NewRequest(
		http.MethodGet,
		"/health",
		nil,
	)

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d", rec.Code)
	}

	var response struct {
		Status  string `json:"status"`
		Service string `json:"service"`
	}

	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatalf("failed to decode JSON: %v", err)
	}

	if response.Status != "ok" {
		t.Errorf("expected status ok, got %q", response.Status)
	}

	if response.Service != "atlas-controller" {
		t.Errorf("unexpected service: %q", response.Service)
	}
}

type mockAppManager struct {
	apps          []atlasdocker.App
	deployedID    string
	err           error
	lastSpec      atlasdocker.DeploySpec
	lastOperation string
	lastID        string
	logs          string
	appDetail     *atlasdocker.AppDetail
}

func (m *mockAppManager) ListApps(ctx context.Context) ([]atlasdocker.App, error) {
	m.lastOperation = "list"
	return m.apps, m.err
}

func (m *mockAppManager) DeployApp(ctx context.Context) (string, error) {
	m.lastOperation = "deploy"
	return m.deployedID, m.err
}

func (m *mockAppManager) StopApp(ctx context.Context, id string) error {
	m.lastOperation = "stop"
	m.lastID = id
	return m.err
}

func (m *mockAppManager) StartApp(ctx context.Context, id string) error {
	m.lastOperation = "start"
	m.lastID = id
	return m.err
}

func (m *mockAppManager) RestartApp(ctx context.Context, id string) error {
	m.lastOperation = "restart"
	m.lastID = id
	return m.err
}

func (m *mockAppManager) DeleteApp(ctx context.Context, id string) error {
	m.lastOperation = "delete"
	m.lastID = id
	return m.err
}

func (m *mockAppManager) InspectApp(
	ctx context.Context,
	containerID string,
) (*atlasdocker.AppDetail, error) {
	m.lastOperation = "inspect"
	m.lastID = containerID

	return m.appDetail, m.err
}

func (m *mockAppManager) GetAppLogs(
	ctx context.Context,
	containerID string,
) (string, error) {
	m.lastOperation = "logs"
	m.lastID = containerID

	return m.logs, m.err
}

func (m *mockAppManager) DeployFromSpec(
	ctx context.Context,
	spec atlasdocker.DeploySpec,
) (string, error) {
	m.lastOperation = "deploy"
	m.lastSpec = spec

	return m.deployedID, m.err
}

func TestDeployEndpoint(t *testing.T) {
	mock := &mockAppManager{
		deployedID: "test-container-123",
	}

	// Valid dynamic deployment configuration.
	body := `{
		"name": "test-app",
		"image": "nginx:alpine",
		"host_port": 8082,
		"container_port": 80,
		"memory_mb": 256,
		"cpus": 0.5
	}`

	req := httptest.NewRequest(
		http.MethodPost,
		"/deploy",
		strings.NewReader(body),
	)

	req.Header.Set("Content-Type", "application/json")

	rec := httptest.NewRecorder()
	newRouter(mock).ServeHTTP(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf(
			"expected HTTP 201, got %d: %s",
			rec.Code,
			rec.Body.String(),
		)
	}

	if mock.lastOperation != "deploy" {
		t.Errorf(
			"expected deploy operation, got %q",
			mock.lastOperation,
		)
	}

	if mock.lastSpec.Name != "test-app" {
		t.Errorf(
			"expected test-app, got %q",
			mock.lastSpec.Name,
		)
	}

	if mock.lastSpec.HostPort != 8082 {
		t.Errorf(
			"expected host port 8082, got %d",
			mock.lastSpec.HostPort,
		)
	}

	var response struct {
		Status      string `json:"status"`
		App         string `json:"app"`
		ContainerID string `json:"container_id"`
	}

	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}

	if response.Status != "deployed" {
		t.Errorf("expected deployed, got %q", response.Status)
	}

	if response.App != "test-app" {
		t.Errorf("expected test-app, got %q", response.App)
	}

	if response.ContainerID != "test-container-123" {
		t.Errorf(
			"unexpected container ID: %q",
			response.ContainerID,
		)
	}
}

func TestAppLifecycleEndpoints(t *testing.T) {
	tests := []struct {
		name      string
		method    string
		path      string
		operation string
		status    string
	}{
		{
			name:      "Stop application",
			method:    http.MethodPost,
			path:      "/apps/atlas-web/stop",
			operation: "stop",
			status:    "stopped",
		},
		{
			name:      "Start application",
			method:    http.MethodPost,
			path:      "/apps/atlas-web/start",
			operation: "start",
			status:    "running",
		},
		{
			name:      "Restart application",
			method:    http.MethodPost,
			path:      "/apps/atlas-web/restart",
			operation: "restart",
			status:    "restarted",
		},
		{
			name:      "Delete application",
			method:    http.MethodDelete,
			path:      "/apps/atlas-web",
			operation: "delete",
			status:    "deleted",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mock := &mockAppManager{}

			req := httptest.NewRequest(
				tt.method,
				tt.path,
				nil,
			)

			rec := httptest.NewRecorder()
			newRouter(mock).ServeHTTP(rec, req)

			if rec.Code != http.StatusOK {
				t.Fatalf(
					"expected HTTP 200, got %d: %s",
					rec.Code,
					rec.Body.String(),
				)
			}

			if mock.lastOperation != tt.operation {
				t.Errorf(
					"expected operation %q, got %q",
					tt.operation,
					mock.lastOperation,
				)
			}

			if mock.lastID != "atlas-web" {
				t.Errorf(
					"expected container ID atlas-web, got %q",
					mock.lastID,
				)
			}

			var response struct {
				Status      string `json:"status"`
				ContainerID string `json:"container_id"`
			}

			if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
				t.Fatalf("decode response: %v", err)
			}

			if response.Status != tt.status {
				t.Errorf(
					"expected status %q, got %q",
					tt.status,
					response.Status,
				)
			}

			if response.ContainerID != "atlas-web" {
				t.Errorf(
					"expected container ID atlas-web, got %q",
					response.ContainerID,
				)
			}
		})
	}
}

func TestAppErrorResponses(t *testing.T) {
	tests := []struct {
		name           string
		err            error
		expectedStatus int
	}{
		{
			name:           "Application not found",
			err:            atlasdocker.ErrNotFound,
			expectedStatus: http.StatusNotFound,
		},
		{
			name:           "Unmanaged container",
			err:            atlasdocker.ErrUnmanaged,
			expectedStatus: http.StatusForbidden,
		},
		{
			name:           "Application state conflict",
			err:            atlasdocker.ErrConflict,
			expectedStatus: http.StatusConflict,
		},
		{
			name:           "Unexpected Docker error",
			err:            errors.New("Docker Engine unavailable"),
			expectedStatus: http.StatusInternalServerError,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mock := &mockAppManager{
				err: tt.err,
			}

			req := httptest.NewRequest(
				http.MethodPost,
				"/apps/atlas-web/stop",
				nil,
			)

			rec := httptest.NewRecorder()
			newRouter(mock).ServeHTTP(rec, req)

			if rec.Code != tt.expectedStatus {
				t.Errorf(
					"expected HTTP %d, got %d: %s",
					tt.expectedStatus,
					rec.Code,
					rec.Body.String(),
				)
			}
		})
	}
}

func TestInvalidDeployRequests(t *testing.T) {
	tests := []struct {
		name string
		body string
	}{
		{
			name: "empty JSON body",
			body: "",
		},
		{
			name: "malformed JSON",
			body: `{"name":`,
		},
		{
			name: "missing application name",
			body: `{
				"image": "nginx:alpine",
				"host_port": 8082,
				"container_port": 80,
				"memory_mb": 256,
				"cpus": 0.5
			}`,
		},
		{
			name: "invalid host port",
			body: `{
				"name": "test-app",
				"image": "nginx:alpine",
				"host_port": 0,
				"container_port": 80,
				"memory_mb": 256,
				"cpus": 0.5
			}`,
		},
		{
			name: "unknown JSON field",
			body: `{
				"name": "test-app",
				"image": "nginx:alpine",
				"host_port": 8082,
				"container_port": 80,
				"memory_mb": 256,
				"cpus": 0.5,
				"privileged": true
			}`,
		},
		{
			name: "multiple JSON objects",
			body: `{} {}`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mock := &mockAppManager{}

			req := httptest.NewRequest(
				http.MethodPost,
				"/deploy",
				strings.NewReader(tt.body),
			)

			rec := httptest.NewRecorder()
			newRouter(mock).ServeHTTP(rec, req)

			if rec.Code != http.StatusBadRequest {
				t.Fatalf(
					"expected 400, got %d: %s",
					rec.Code,
					rec.Body.String(),
				)
			}

			if mock.lastOperation != "" {
				t.Errorf(
					"Docker manager should not be called; got %q",
					mock.lastOperation,
				)
			}
		})
	}
}

func TestAppLogsEndpoint(t *testing.T) {
	mock := &mockAppManager{
		logs: "nginx started successfully",
	}

	req := httptest.NewRequest(
		http.MethodGet,
		"/apps/atlas-demo2/logs",
		nil,
	)

	rec := httptest.NewRecorder()
	newRouter(mock).ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf(
			"expected HTTP 200, got %d: %s",
			rec.Code,
			rec.Body.String(),
		)
	}

	if mock.lastOperation != "logs" {
		t.Errorf(
			"expected logs operation, got %q",
			mock.lastOperation,
		)
	}

	if mock.lastID != "atlas-demo2" {
		t.Errorf(
			"expected atlas-demo2, got %q",
			mock.lastID,
		)
	}

	var response struct {
		App  string `json:"app"`
		Logs string `json:"logs"`
	}

	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode response: %v", err)
	}

	if response.App != "atlas-demo2" {
		t.Errorf("unexpected app: %q", response.App)
	}

	if response.Logs != "nginx started successfully" {
		t.Errorf("unexpected logs: %q", response.Logs)
	}
}

func TestInspectAppEndpoint(t *testing.T) {
	mock := &mockAppManager{
		appDetail: &atlasdocker.AppDetail{
			ID:      "test-container-123",
			Name:    "atlas-demo2",
			Image:   "nginx:alpine",
			State:   "running",
			Running: true,
		},
	}

	req := httptest.NewRequest(
		http.MethodGet,
		"/apps/atlas-demo2",
		nil,
	)

	rec := httptest.NewRecorder()
	newRouter(mock).ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf(
			"expected HTTP 200, got %d: %s",
			rec.Code,
			rec.Body.String(),
		)
	}

	if mock.lastOperation != "inspect" {
		t.Errorf("expected inspect, got %q", mock.lastOperation)
	}

	if mock.lastID != "atlas-demo2" {
		t.Errorf("unexpected container ID: %q", mock.lastID)
	}

	var response atlasdocker.AppDetail

	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode response: %v", err)
	}

	if response.Name != "atlas-demo2" {
		t.Errorf("unexpected application name: %q", response.Name)
	}

	if response.Image != "nginx:alpine" {
		t.Errorf("unexpected image: %q", response.Image)
	}

	if response.State != "running" || !response.Running {
		t.Errorf("unexpected application state: %+v", response)
	}
}

var _ AppManager = (*mockAppManager)(nil)
