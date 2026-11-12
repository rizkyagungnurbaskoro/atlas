package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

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

	// Expected: accepted + two progress events + success.
	if len(events) != 4 {
		t.Fatalf("expected 4 events, got %d", len(events))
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

	last := events[len(events)-1]

	if last.Type != "success" {
		t.Errorf("expected success event, got %s", last.Type)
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
