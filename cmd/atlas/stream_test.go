package main

import (
	"bytes"
	"strings"
	"testing"
)

// defaultReach is the reachability with no variables set.
var defaultReach = reachability{baseDomain: "localhost", proxyPort: 8080}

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
				&bytes.Buffer{},
				strings.NewReader(tt.stream),
				payload,
				defaultReach,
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

// TestReadDeploymentStreamOutput pins the success output, including the
// URL line after Container ID.
func TestReadDeploymentStreamOutput(t *testing.T) {
	payload := []byte(`{"name":"demo"}`)
	stream := `{"type":"progress","stage":"container","message":"Container started"}
{"type":"success","message":"Application deployed","container_id":"abc123"}
`

	tests := []struct {
		name    string
		reach   reachability
		wantURL string
	}{
		{name: "defaults", reach: defaultReach, wantURL: "http://demo.localhost:8080"},
		{name: "custom base and port", reach: reachability{baseDomain: "apps.home.arpa", proxyPort: 18080}, wantURL: "http://demo.apps.home.arpa:18080"},
		{name: "port 80 omitted", reach: reachability{baseDomain: "a.test", proxyPort: 80}, wantURL: "http://demo.a.test"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer
			if err := readDeploymentStream(&out, strings.NewReader(stream), payload, tt.reach); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			want := "[CONTAINER] Container started\n" +
				"\n" +
				"Application deployed successfully!\n" +
				"Name:         demo\n" +
				"Status:       deployed\n" +
				"Container ID: abc123\n" +
				"URL:          " + tt.wantURL + "\n"
			if got := out.String(); got != want {
				t.Fatalf("output:\n got %q\nwant %q", got, want)
			}
		})
	}
}

// TestReadDeploymentStreamNoURLOnFailure checks that a failed deploy
// prints no URL.
func TestReadDeploymentStreamNoURLOnFailure(t *testing.T) {
	var out bytes.Buffer
	err := readDeploymentStream(&out,
		strings.NewReader(`{"type":"error","message":"Docker image not found in registry"}`+"\n"),
		[]byte(`{"name":"demo"}`), defaultReach)
	if err == nil {
		t.Fatal("expected an error")
	}
	if strings.Contains(out.String(), "URL:") {
		t.Fatalf("output %q contains a URL line", out.String())
	}
}
