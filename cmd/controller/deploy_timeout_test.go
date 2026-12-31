package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	atlasdocker "github.com/rizkyagungnurbaskoro/atlas/internal/docker"
)

// deadlineProbeManager records the deployment deadline.
type deadlineProbeManager struct {
	AppManager
	remaining   time.Duration
	hasDeadline bool
}

func (m *deadlineProbeManager) DeployFromSpec(
	ctx context.Context,
	spec atlasdocker.DeploySpec,
) (string, error) {
	deadline, ok := ctx.Deadline()
	m.hasDeadline = ok

	if ok {
		m.remaining = time.Until(deadline)
	}

	return "test-container-id", nil
}

func TestDeployTimeout(t *testing.T) {
	manager := &deadlineProbeManager{}
	router := newRouter(manager)

	body := `{
		"name": "atlas-timeout-test",
		"image": "nginx:alpine",
		"host_port": 8098,
		"container_port": 80,
		"memory_mb": 256,
		"cpus": 0.5
	}`

	req := httptest.NewRequest(
		http.MethodPost,
		"/deploy",
		strings.NewReader(body),
	)

	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, req)

	if recorder.Code != http.StatusCreated {
		t.Fatalf(
			"expected HTTP 201, got %d: %s",
			recorder.Code,
			recorder.Body.String(),
		)
	}

	if !manager.hasDeadline {
		t.Fatal("deployment context has no deadline")
	}

	minimum := 4*time.Minute + 55*time.Second
	maximum := 5*time.Minute + time.Second

	if manager.remaining < minimum ||
		manager.remaining > maximum {
		t.Errorf(
			"expected approximately 5 minutes, got %v",
			manager.remaining,
		)
	}
}

type cancellationProbeManager struct {
	AppManager
	started  chan struct{}
	canceled chan struct{}
}

func (m *cancellationProbeManager) DeployFromSpec(
	ctx context.Context,
	spec atlasdocker.DeploySpec,
) (string, error) {
	close(m.started)

	// Simulate deployment work until canceled.
	<-ctx.Done()

	close(m.canceled)
	return "", ctx.Err()
}

func TestDeployRequestCancellation(t *testing.T) {
	manager := &cancellationProbeManager{
		started:  make(chan struct{}),
		canceled: make(chan struct{}),
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	body := `{
		"name": "atlas-cancel-test",
		"image": "nginx:alpine",
		"host_port": 8099,
		"container_port": 80,
		"memory_mb": 256,
		"cpus": 0.5
	}`

	req := httptest.NewRequest(
		http.MethodPost,
		"/deploy",
		strings.NewReader(body),
	).WithContext(ctx)

	recorder := httptest.NewRecorder()
	done := make(chan struct{})

	go func() {
		newRouter(manager).ServeHTTP(recorder, req)
		close(done)
	}()

	// Wait until deployment begins.
	select {
	case <-manager.started:
	case <-done:
		t.Fatalf("deployment ended before starting: %s", recorder.Body.String())
	case <-time.After(3 * time.Second):
		t.Fatal("deployment did not start")
	}

	// Simulate cancellation by the client.
	cancel()

	// Verify cancellation reaches Docker Manager.
	select {
	case <-manager.canceled:
	case <-time.After(3 * time.Second):
		t.Fatal("cancellation was not propagated")
	}

	// Verify the handler terminates.
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("deployment handler did not terminate")
	}
}

type deployFuncManager struct {
	AppManager
	deploy func(ctx context.Context, spec atlasdocker.DeploySpec) (string, error)
}

func (m *deployFuncManager) DeployFromSpec(ctx context.Context, spec atlasdocker.DeploySpec) (string, error) {
	return m.deploy(ctx, spec)
}

func TestDeployTimeoutReturns504(t *testing.T) {
	const validBody = `{"name":"atlas-timeout-504","image":"nginx:alpine","host_port":8097,"container_port":80,"memory_mb":256,"cpus":0.5}`

	tests := []struct {
		name       string
		reqTimeout time.Duration // 0 means no client deadline
		deploy     func(ctx context.Context) (string, error)
		wantStatus int
		wantError  string
	}{
		{
			name:       "manager returns DeadlineExceeded",
			deploy:     func(ctx context.Context) (string, error) { return "", context.DeadlineExceeded },
			wantStatus: http.StatusGatewayTimeout,
			wantError:  "Gateway Timeout",
		},
		{
			name: "manager wraps DeadlineExceeded",
			deploy: func(ctx context.Context) (string, error) {
				return "", fmt.Errorf("pull image: %w", context.DeadlineExceeded)
			},
			wantStatus: http.StatusGatewayTimeout,
			wantError:  "Gateway Timeout",
		},
		{
			name:       "request deadline expires with non-context manager error",
			reqTimeout: 20 * time.Millisecond,
			deploy: func(ctx context.Context) (string, error) {
				<-ctx.Done()
				return "", errors.New("docker engine call aborted")
			},
			wantStatus: http.StatusGatewayTimeout,
			wantError:  "Gateway Timeout",
		},
		{
			name: "image pull failure wrapping DeadlineExceeded returns 504",
			deploy: func(ctx context.Context) (string, error) {
				return "", fmt.Errorf("%w: %w", atlasdocker.ErrImagePullFailed, context.DeadlineExceeded)
			},
			wantStatus: http.StatusGatewayTimeout,
			wantError:  "Gateway Timeout",
		},
		{
			name: "DeadlineExceeded wrapping image pull failure returns 504",
			deploy: func(ctx context.Context) (string, error) {
				return "", fmt.Errorf("%w: %w", context.DeadlineExceeded, atlasdocker.ErrImagePullFailed)
			},
			wantStatus: http.StatusGatewayTimeout,
			wantError:  "Gateway Timeout",
		},
		{
			name: "image pull failure without timeout still returns 502",
			deploy: func(ctx context.Context) (string, error) {
				return "", fmt.Errorf("%w: registry unreachable", atlasdocker.ErrImagePullFailed)
			},
			wantStatus: http.StatusBadGateway,
			wantError:  "Failed to pull Docker image",
		},
		{
			name:       "non-timeout failure still returns 500",
			deploy:     func(ctx context.Context) (string, error) { return "", errors.New("unexpected engine failure") },
			wantStatus: http.StatusInternalServerError,
			wantError:  "Internal Server Error",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			manager := &deployFuncManager{deploy: func(ctx context.Context, _ atlasdocker.DeploySpec) (string, error) {
				return tt.deploy(ctx)
			}}

			ctx := context.Background()
			var cancel context.CancelFunc
			if tt.reqTimeout > 0 {
				ctx, cancel = context.WithTimeout(ctx, tt.reqTimeout)
				defer cancel()
			}

			req := httptest.NewRequest(http.MethodPost, "/deploy", strings.NewReader(validBody)).WithContext(ctx)
			rec := httptest.NewRecorder()
			newRouter(manager).ServeHTTP(rec, req)

			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d (body %q)", rec.Code, tt.wantStatus, rec.Body.String())
			}
			if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
				t.Errorf("Content-Type = %q, want application/json", ct)
			}

			var body map[string]string
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("decode error body %q: %v", rec.Body.String(), err)
			}
			if len(body) != 1 || body["error"] != tt.wantError {
				t.Errorf("body = %v, want single error key %q", body, tt.wantError)
			}
		})
	}
}

// TestNonDeployEndpointsTimeoutMappingUnchanged pins that only POST
// /deploy maps deadlines to 504: every other route using writeAppError
// keeps its previous status (500 for timeouts, 502 for ErrImagePullFailed).
func TestNonDeployEndpointsTimeoutMappingUnchanged(t *testing.T) {
	tests := []struct {
		name       string
		method     string
		path       string
		err        error
		wantStatus int
		wantError  string
	}{
		{
			name:       "stop deadline",
			method:     http.MethodPost,
			path:       "/apps/atlas-web/stop",
			err:        context.DeadlineExceeded,
			wantStatus: http.StatusInternalServerError,
			wantError:  "Internal Server Error",
		},
		{
			name:       "stop wrapped deadline",
			method:     http.MethodPost,
			path:       "/apps/atlas-web/stop",
			err:        fmt.Errorf("stop container: %w", context.DeadlineExceeded),
			wantStatus: http.StatusInternalServerError,
			wantError:  "Internal Server Error",
		},
		{
			name:       "stop image pull failure with deadline",
			method:     http.MethodPost,
			path:       "/apps/atlas-web/stop",
			err:        fmt.Errorf("%w: %w", atlasdocker.ErrImagePullFailed, context.DeadlineExceeded),
			wantStatus: http.StatusBadGateway,
			wantError:  "Failed to pull Docker image",
		},
		{
			name:       "start deadline",
			method:     http.MethodPost,
			path:       "/apps/atlas-web/start",
			err:        context.DeadlineExceeded,
			wantStatus: http.StatusInternalServerError,
			wantError:  "Internal Server Error",
		},
		{
			name:       "restart deadline",
			method:     http.MethodPost,
			path:       "/apps/atlas-web/restart",
			err:        context.DeadlineExceeded,
			wantStatus: http.StatusInternalServerError,
			wantError:  "Internal Server Error",
		},
		{
			name:       "delete deadline",
			method:     http.MethodDelete,
			path:       "/apps/atlas-web",
			err:        context.DeadlineExceeded,
			wantStatus: http.StatusInternalServerError,
			wantError:  "Internal Server Error",
		},
		{
			name:       "inspect deadline",
			method:     http.MethodGet,
			path:       "/apps/atlas-web",
			err:        context.DeadlineExceeded,
			wantStatus: http.StatusInternalServerError,
			wantError:  "Internal Server Error",
		},
		{
			name:       "logs deadline",
			method:     http.MethodGet,
			path:       "/apps/atlas-web/logs",
			err:        context.DeadlineExceeded,
			wantStatus: http.StatusInternalServerError,
			wantError:  "Internal Server Error",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(tt.method, tt.path, nil)
			newRouter(&mockAppManager{err: tt.err}).ServeHTTP(rec, req)

			if rec.Code != tt.wantStatus {
				t.Fatalf("%s %s status = %d, want %d (body %q)", tt.method, tt.path, rec.Code, tt.wantStatus, rec.Body.String())
			}
			var body map[string]string
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("decode body %q: %v", rec.Body.String(), err)
			}
			if len(body) != 1 || body["error"] != tt.wantError {
				t.Errorf("body = %v, want single error key %q", body, tt.wantError)
			}
		})
	}

	t.Run("writeAppError keeps timeout at 500", func(t *testing.T) {
		rec := httptest.NewRecorder()
		writeAppError(rec, fmt.Errorf("deploy: %w", context.DeadlineExceeded))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("writeAppError(DeadlineExceeded) status = %d, want 500", rec.Code)
		}
	})
}
