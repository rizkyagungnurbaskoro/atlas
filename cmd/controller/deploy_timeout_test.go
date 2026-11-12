package main

import (
	"context"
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
