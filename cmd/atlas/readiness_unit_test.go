package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestWaitForProxyReadyAtSuccess(t *testing.T) {
	server := httptest.NewServer(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Host != "atlas-readiness-check.invalid" {
				t.Errorf("unexpected Host header: %q", r.Host)
				w.WriteHeader(http.StatusBadRequest)
				return
			}

			w.WriteHeader(http.StatusNotFound)
		}),
	)
	defer server.Close()

	ctx, cancel := context.WithTimeout(
		context.Background(),
		5*time.Second,
	)
	defer cancel()

	if err := waitForProxyReadyAt(ctx, server.URL); err != nil {
		t.Fatalf("readiness check failed: %v", err)
	}
}

func TestWaitForProxyReadyAtUnexpectedStatus(t *testing.T) {
	server := httptest.NewServer(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		}),
	)
	defer server.Close()

	ctx, cancel := context.WithTimeout(
		context.Background(),
		100*time.Millisecond,
	)
	defer cancel()

	err := waitForProxyReadyAt(ctx, server.URL)
	if err == nil {
		t.Fatal("expected readiness failure for HTTP 200")
	}

	if !strings.Contains(err.Error(), "readiness") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestWaitForProxyReadyAtCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := waitForProxyReadyAt(
		ctx,
		"http://127.0.0.1:8080/",
	)

	if err == nil {
		t.Fatal("expected error for canceled context")
	}
}
