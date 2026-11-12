package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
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
