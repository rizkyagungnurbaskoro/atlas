package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	atlasdocker "github.com/rizkyagungnurbaskoro/atlas/internal/docker"
)

func TestWriteAppError(t *testing.T) {
	tests := []struct {
		name           string
		err            error
		expectedStatus int
		expectedError  string
	}{
		{
			name:           "image not found",
			err:            fmt.Errorf("prepare image: %w", atlasdocker.ErrImageNotFound),
			expectedStatus: http.StatusUnprocessableEntity,
			expectedError:  "Docker image not found in registry",
		},
		{
			name:           "image pull failed",
			err:            fmt.Errorf("prepare image: %w", atlasdocker.ErrImagePullFailed),
			expectedStatus: http.StatusBadGateway,
			expectedError:  "Failed to pull Docker image",
		},
		{
			name:           "application conflict",
			err:            atlasdocker.ErrConflict,
			expectedStatus: http.StatusConflict,
			expectedError:  "Conflict",
		},
		{
			name: "volume not owned",
			err: fmt.Errorf(
				"prepare volume: %w",
				fmt.Errorf("%w: volume data", atlasdocker.ErrVolumeNotOwned),
			),
			expectedStatus: http.StatusConflict,
			expectedError:  "Volume is not owned by this application",
		},
		{
			name:           "deadline exceeded",
			err:            fmt.Errorf("deploy: %w", context.DeadlineExceeded),
			expectedStatus: http.StatusGatewayTimeout,
			expectedError:  "Gateway Timeout",
		},
		{
			name:           "unexpected error",
			err:            errors.New("unexpected failure"),
			expectedStatus: http.StatusInternalServerError,
			expectedError:  "Internal Server Error",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()

			writeAppError(recorder, tt.err)

			if recorder.Code != tt.expectedStatus {
				t.Fatalf(
					"expected HTTP %d, got %d",
					tt.expectedStatus,
					recorder.Code,
				)
			}

			var response struct {
				Error string `json:"error"`
			}

			if err := json.NewDecoder(recorder.Body).Decode(&response); err != nil {
				t.Fatalf("decode response: %v", err)
			}

			if response.Error != tt.expectedError {
				t.Errorf(
					"expected error %q, got %q",
					tt.expectedError,
					response.Error,
				)
			}
		})
	}
}

func TestDeployStreamVolumeNotOwnedMessage(t *testing.T) {
	manager := &failingStreamingTestManager{
		failure: fmt.Errorf(
			"prepare volume: %w",
			fmt.Errorf("%w: volume data", atlasdocker.ErrVolumeNotOwned),
		),
	}

	body := `{
		"name": "atlas-stream-volume",
		"image": "nginx:alpine",
		"host_port": 8105,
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

	newRouter(manager).ServeHTTP(recorder, req)

	if recorder.Code != http.StatusOK {
		t.Fatalf("expected HTTP 200, got %d", recorder.Code)
	}

	var last atlasdocker.DeployEvent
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
		last = event
	}

	if last.Type != "error" {
		t.Fatalf("last event type = %q, want %q", last.Type, "error")
	}
	if want := "Volume is not owned by this application"; last.Message != want {
		t.Errorf("error message = %q, want %q", last.Message, want)
	}
	if strings.Contains(recorder.Body.String(), "volume data") {
		t.Errorf("stream leaked internal error detail: %s", recorder.Body.String())
	}
}
