package main

import (
	"strings"
	"testing"
)

func TestReadDeploymentStream(t *testing.T) {
	payload := []byte(`{"name":"atlas-stream-test"}`)

	tests := []struct {
		name          string
		stream        string
		expectedError string
	}{
		{
			name: "successful deployment",
			stream: `{"type":"progress","stage":"image","message":"Image ready"}
{"type":"progress","stage":"container","message":"Container started"}
{"type":"success","message":"Application deployed","container_id":"abc123"}
`,
			expectedError: "",
		},
		{
			name: "incomplete stream",
			stream: `{"type":"progress","stage":"image","message":"Downloading"}
`,
			expectedError: "deployment stream ended without a final result",
		},
		{
			name:          "empty stream",
			stream:        "",
			expectedError: "deployment stream ended without a final result",
		},
		{
			name: "malformed JSON",
			stream: `{"type":"progress","message":"Downloading"}
{"type":invalid}
`,
			expectedError: "read deployment progress",
		},
		{
			name: "missing container ID",
			stream: `{"type":"success","message":"Application deployed"}
`,
			expectedError: "container ID is missing",
		},
		{
			name: "deployment failure",
			stream: `{"type":"progress","message":"Pulling image"}
{"type":"error","message":"Docker image not found in registry"}
`,
			expectedError: "deployment failed: Docker image not found in registry",
		},
		{
			name: "unknown event type",
			stream: `{"type":"mystery","message":"Unknown event"}
`,
			expectedError: "unknown deployment event type",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := readDeploymentStream(
				strings.NewReader(tt.stream),
				payload,
			)

			// A successful stream must return nil.
			if tt.expectedError == "" {
				if err != nil {
					t.Fatalf(
						"expected success, got error: %v",
						err,
					)
				}
				return
			}

			// A failed stream must return an error.
			if err == nil {
				t.Fatalf(
					"expected error containing %q, got nil",
					tt.expectedError,
				)
			}

			// Verify the correct error was returned.
			if !strings.Contains(err.Error(), tt.expectedError) {
				t.Errorf(
					"expected error containing %q, got %q",
					tt.expectedError,
					err.Error(),
				)
			}
		})
	}
}
