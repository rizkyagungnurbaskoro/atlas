package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAppActions(t *testing.T) {
	tests := []struct {
		action string
		method string
		path   string
	}{
		{"stop", http.MethodPost, "/apps/test-app/stop"},
		{"start", http.MethodPost, "/apps/test-app/start"},
		{"restart", http.MethodPost, "/apps/test-app/restart"},
		{"delete", http.MethodDelete, "/apps/test-app"},
	}

	for _, tt := range tests {
		t.Run(tt.action, func(t *testing.T) {
			server := httptest.NewServer(
				http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Method != tt.method {
						t.Errorf("expected %s, got %s", tt.method, r.Method)
					}

					if r.URL.Path != tt.path {
						t.Errorf("expected %s, got %s", tt.path, r.URL.Path)
					}

					w.Header().Set("Content-Type", "application/json")
					fmt.Fprint(w, `{"status":"success","container_id":"123"}`)
				}),
			)
			defer server.Close()

			if err := appActionAt(server.URL, "test-app", tt.action); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestAppActionConflict(t *testing.T) {
	server := httptest.NewServer(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusConflict)
			fmt.Fprint(w, `{"error":"Conflict"}`)
		}),
	)
	defer server.Close()

	err := appActionAt(server.URL, "test-app", "delete")

	if err == nil {
		t.Fatal("expected conflict error")
	}

	if !strings.Contains(err.Error(), "HTTP 409") {
		t.Errorf("expected HTTP 409 error, got %v", err)
	}
}
