package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/rizkyagungnurbaskoro/atlas/internal/appaddr"
)

func TestWaitForProxyReadyAtSuccess(t *testing.T) {
	server := httptest.NewServer(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Host != "atlas_readiness_check.invalid" {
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

func TestProxyReadinessURL(t *testing.T) {
	tests := []struct {
		addr string
		want string
	}{
		{"127.0.0.1:8080", "http://127.0.0.1:8080/"},
		{"[::1]:18080", "http://[::1]:18080/"},
		{"127.0.0.1:80", "http://127.0.0.1:80/"},
	}
	for _, tt := range tests {
		if got := proxyReadinessURL(netip.MustParseAddrPort(tt.addr)); got != tt.want {
			t.Errorf("proxyReadinessURL(%s) = %q, want %q", tt.addr, got, tt.want)
		}
	}
}

// TestReadinessHostIsNeverAnAppHostname pins why the probe reaches the
// default server: no valid app name or base domain can produce it.
func TestReadinessHostIsNeverAnAppHostname(t *testing.T) {
	name, base, ok := strings.Cut(readinessHost, ".")
	if !ok {
		t.Fatalf("readinessHost %q has no dot", readinessHost)
	}
	if !strings.Contains(name, "_") {
		t.Errorf("readiness name %q must contain a character app names cannot", name)
	}
	if appaddr.ValidBaseDomain(base) {
		t.Errorf("readiness base %q must not be a valid base domain", base)
	}
}
