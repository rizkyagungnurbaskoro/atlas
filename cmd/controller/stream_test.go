package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	atlasdocker "github.com/rizkyagungnurbaskoro/atlas/internal/docker"
)

// streamingTestManager simulates deployment progress
// without communicating with the Docker Engine.
type streamingTestManager struct {
	AppManager
}

func (m *streamingTestManager) DeployFromSpecWithProgress(
	ctx context.Context,
	spec atlasdocker.DeploySpec,
	reporter atlasdocker.ProgressReporter,
) (string, error) {

	reporter(atlasdocker.DeployEvent{
		Type:    "progress",
		Stage:   "image",
		Message: "Image ready",
	})

	reporter(atlasdocker.DeployEvent{
		Type:    "progress",
		Stage:   "container",
		Message: "Container started",
	})

	return "test-container-123", nil
}

func TestDeployStreamSuccess(t *testing.T) {
	manager := &streamingTestManager{}
	router := newRouter(manager)

	body := `{
		"name": "atlas-stream-test",
		"image": "nginx:alpine",
		"host_port": 8103,
		"container_port": 80,
		"memory_mb": 256,
		"cpus": 0.5
	}`

	req := httptest.NewRequest(
		http.MethodPost,
		"/deploy/stream",
		strings.NewReader(body),
	)

	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, req)

	// Verify HTTP response.
	if recorder.Code != http.StatusOK {
		t.Fatalf(
			"expected HTTP 200, got %d: %s",
			recorder.Code,
			recorder.Body.String(),
		)
	}

	// Verify NDJSON content type.
	if got := recorder.Header().Get("Content-Type"); got != "application/x-ndjson" {
		t.Errorf("unexpected Content-Type: %s", got)
	}

	// Read streamed events.
	var events []atlasdocker.DeployEvent
	decoder := json.NewDecoder(recorder.Body)

	for {
		var event atlasdocker.DeployEvent

		err := decoder.Decode(&event)
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("decode stream event: %v", err)
		}

		events = append(events, event)
	}

	// Expected: accepted + two progress events + readiness progress +
	// proxy progress + success. This manager can neither check readiness
	// nor reconcile the proxy, so both events report it as unavailable.
	if len(events) != 6 {
		t.Fatalf("expected 6 events, got %d", len(events))
	}

	if events[0].Type != "progress" ||
		events[0].Message != "Deployment accepted" {
		t.Errorf("unexpected initial event: %+v", events[0])
	}

	if events[1].Stage != "image" {
		t.Errorf("expected image progress event")
	}

	if events[2].Stage != "container" {
		t.Errorf("expected container progress event")
	}

	if events[3] != (atlasdocker.DeployEvent{
		Type:    "progress",
		Stage:   "readiness",
		Message: "Readiness unknown: readiness checks unavailable",
	}) {
		t.Errorf("unexpected readiness event: %+v", events[3])
	}

	if events[4].Type != "progress" ||
		events[4].Stage != "proxy" ||
		events[4].Message != "Proxy sync unavailable" {
		t.Errorf("unexpected proxy event: %+v", events[4])
	}

	last := events[len(events)-1]

	if last.Type != "success" {
		t.Errorf("expected success event, got %s", last.Type)
	}

	if last.Readiness != "unknown" || last.ReadinessReason != "checker_unavailable" {
		t.Errorf("success readiness = %q/%q, want unknown/checker_unavailable",
			last.Readiness, last.ReadinessReason)
	}

	if last.ContainerID != "test-container-123" {
		t.Errorf(
			"unexpected container ID: %s",
			last.ContainerID,
		)
	}

	// Verify the handler requested a response flush.
	if !recorder.Flushed {
		t.Error("expected streaming response to be flushed")
	}
}

type failingStreamingTestManager struct {
	AppManager
	failure error
}

func (m *failingStreamingTestManager) DeployFromSpecWithProgress(
	ctx context.Context,
	spec atlasdocker.DeploySpec,
	reporter atlasdocker.ProgressReporter,
) (string, error) {

	reporter(atlasdocker.DeployEvent{
		Type:    "progress",
		Stage:   "image",
		Message: "Checking Docker image",
	})

	// Simulate a deployment failure.
	return "", m.failure
}

func TestDeployStreamError(t *testing.T) {
	tests := []struct {
		name            string
		failure         error
		expectedMessage string
	}{
		{
			name:            "image not found",
			failure:         atlasdocker.ErrImageNotFound,
			expectedMessage: "Docker image not found in registry",
		},
		{
			name:            "image pull failed",
			failure:         atlasdocker.ErrImagePullFailed,
			expectedMessage: "Failed to pull Docker image",
		},
		{
			name:            "application conflict",
			failure:         atlasdocker.ErrConflict,
			expectedMessage: "Application state conflict",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			manager := &failingStreamingTestManager{
				failure: tt.failure,
			}

			router := newRouter(manager)

			body := `{
				"name": "atlas-stream-failure",
				"image": "nginx:alpine",
				"host_port": 8104,
				"container_port": 80,
				"memory_mb": 256,
				"cpus": 0.5
			}`

			req := httptest.NewRequest(
				http.MethodPost,
				"/deploy/stream",
				strings.NewReader(body),
			)

			recorder := httptest.NewRecorder()
			router.ServeHTTP(recorder, req)

			// Streaming starts with HTTP 200.
			if recorder.Code != http.StatusOK {
				t.Fatalf(
					"expected HTTP 200, got %d",
					recorder.Code,
				)
			}

			if got := recorder.Header().Get("Content-Type"); got != "application/x-ndjson" {
				t.Fatalf("unexpected Content-Type: %s", got)
			}

			var events []atlasdocker.DeployEvent
			decoder := json.NewDecoder(recorder.Body)

			for {
				var event atlasdocker.DeployEvent

				err := decoder.Decode(&event)
				if err == io.EOF {
					break
				}
				if err != nil {
					t.Fatalf("decode event: %v", err)
				}

				events = append(events, event)
			}

			// Accepted + progress + error.
			if len(events) != 3 {
				t.Fatalf(
					"expected 3 events, got %d",
					len(events),
				)
			}

			last := events[len(events)-1]

			if last.Type != "error" {
				t.Fatalf(
					"expected error event, got %s",
					last.Type,
				)
			}

			if last.Message != tt.expectedMessage {
				t.Errorf(
					"expected %q, got %q",
					tt.expectedMessage,
					last.Message,
				)
			}

			for _, event := range events {
				if event.Type == "success" {
					t.Fatal("failed deployment emitted success")
				}
			}
		})
	}
}

type disconnectTestManager struct {
	AppManager
	started  chan struct{}
	canceled chan struct{}
}

func (m *disconnectTestManager) DeployFromSpecWithProgress(
	ctx context.Context,
	spec atlasdocker.DeploySpec,
	reporter atlasdocker.ProgressReporter,
) (string, error) {
	close(m.started)

	// Simulate a long-running deployment.
	<-ctx.Done()

	close(m.canceled)
	return "", ctx.Err()
}

func TestDeployStreamClientDisconnect(t *testing.T) {
	manager := &disconnectTestManager{
		started:  make(chan struct{}),
		canceled: make(chan struct{}),
	}

	router := newRouter(manager)
	handlerDone := make(chan struct{})

	// Start a real local HTTP test server.
	server := httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			router.ServeHTTP(w, r)
			close(handlerDone)
		},
	))
	defer server.Close()

	body := `{
		"name": "atlas-disconnect-test",
		"image": "nginx:alpine",
		"host_port": 8108,
		"container_port": 80,
		"memory_mb": 256,
		"cpus": 0.5
	}`

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	req, err := http.NewRequestWithContext(
		ctx,
		http.MethodPost,
		server.URL+"/deploy/stream",
		strings.NewReader(body),
	)
	if err != nil {
		t.Fatalf("create request: %v", err)
	}

	req.Header.Set("Content-Type", "application/json")

	resp, err := server.Client().Do(req)
	if err != nil {
		t.Fatalf("send request: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected HTTP 200, got %d", resp.StatusCode)
	}

	// Read the first streamed event.
	var first atlasdocker.DeployEvent

	if err := json.NewDecoder(resp.Body).Decode(&first); err != nil {
		t.Fatalf("read first event: %v", err)
	}

	if first.Type != "progress" {
		t.Fatalf("expected progress event, got %s", first.Type)
	}

	// Confirm the deployment has started.
	select {
	case <-manager.started:
	case <-time.After(3 * time.Second):
		t.Fatal("deployment did not start")
	}

	// Simulate the CLI disconnecting.
	cancel()
	resp.Body.Close()

	// Verify cancellation reaches the manager.
	select {
	case <-manager.canceled:
	case <-time.After(3 * time.Second):
		t.Fatal("client cancellation did not reach manager")
	}

	// Verify the HTTP handler terminates.
	select {
	case <-handlerDone:
	case <-time.After(3 * time.Second):
		t.Fatal("streaming handler did not terminate")
	}

	t.Log("PASS: client disconnection canceled deployment")
}
