package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rizkyagungnurbaskoro/atlas/internal/appaddr"
)

// TestProxyPortReservedFromProxyAddr proves the Controller reserves the
// port of ATLAS_PROXY_ADDR (default 8080) and no longer reserves 8080 once
// the proxy moves to another port.
func TestProxyPortReservedFromProxyAddr(t *testing.T) {
	tests := []struct {
		name          string
		proxyAddrEnv  string // "" means ATLAS_PROXY_ADDR is unset
		wantProxyPort string
		want8080Free  bool
	}{
		{name: "default proxy port when unset", proxyAddrEnv: "", wantProxyPort: "8080", want8080Free: false},
		{name: "custom ipv4 proxy port", proxyAddrEnv: "127.0.0.1:18080", wantProxyPort: "18080", want8080Free: true},
		{name: "custom ipv6 proxy port", proxyAddrEnv: "[::1]:18081", wantProxyPort: "18081", want8080Free: true},
		{name: "localhost proxy on port 80", proxyAddrEnv: "localhost:80", wantProxyPort: "80", want8080Free: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := map[string]string{envAuthMode: "disabled"}
			if tt.proxyAddrEnv != "" {
				env[appaddr.EnvProxyAddr] = tt.proxyAddrEnv
			}
			cfg, err := loadControllerConfig(envLookup(env))
			if err != nil {
				t.Fatalf("loadControllerConfig: %v", err)
			}

			paths := []struct {
				path     string
				wantFree int
			}{
				{"/deploy", http.StatusCreated},
				{"/deploy/stream", http.StatusOK},
				{"/redeploy/stream", http.StatusOK},
			}

			for _, p := range paths {
				t.Run(p.path, func(t *testing.T) {
					// Custom proxy port must be refused with the fixed 400.
					t.Run("proxy port is refused", func(t *testing.T) {
						manager := &recordingManager{}
						server := newServer(cfg.addr, cfg.proxyPort, manager, authDisabled(), newProxySyncer(context.Background(), manager))
						assertReservedPortRejected(t, server.Handler, manager, p.path, tt.wantProxyPort)
					})

					// 8080 is reserved by default and free when the proxy moved.
					t.Run("8080 reservation follows proxy port", func(t *testing.T) {
						manager := &recordingManager{}
						server := newServer(cfg.addr, cfg.proxyPort, manager, authDisabled(), newProxySyncer(context.Background(), manager))
						if tt.want8080Free {
							assertPortAllowed(t, server.Handler, p.path, "8080", p.wantFree)
						} else {
							assertReservedPortRejected(t, server.Handler, manager, p.path, "8080")
						}
					})

					// The controller's own listen port stays reserved too.
					t.Run("controller port still refused", func(t *testing.T) {
						manager := &recordingManager{}
						server := newServer(cfg.addr, cfg.proxyPort, manager, authDisabled(), newProxySyncer(context.Background(), manager))
						assertReservedPortRejected(t, server.Handler, manager, p.path, "9000")
					})
				})
			}
		})
	}
}

func assertReservedPortRejected(t *testing.T, handler http.Handler, manager *recordingManager, path, port string) {
	t.Helper()
	body := strings.Replace(securityValidSpec, `"host_port":8082`, `"host_port":`+port, 1)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, newLocalRequest(http.MethodPost, path, body))

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("POST %s host_port %s status = %d, want 400 (body %q)", path, port, rec.Code, rec.Body.String())
	}
	wantBody := `{"error":"` + msgReservedHostPort + `"}` + "\n"
	if rec.Body.String() != wantBody {
		t.Errorf("body = %q, want %q", rec.Body.String(), wantBody)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}
	if calls := manager.Calls(); len(calls) != 0 {
		t.Errorf("manager calls = %v, want none", calls)
	}
}

func assertPortAllowed(t *testing.T, handler http.Handler, path, port string, wantStatus int) {
	t.Helper()
	body := strings.Replace(securityValidSpec, `"host_port":8082`, `"host_port":`+port, 1)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, newLocalRequest(http.MethodPost, path, body))

	if rec.Code != wantStatus {
		t.Fatalf("POST %s host_port %s status = %d, want %d (body %q)", path, port, rec.Code, wantStatus, rec.Body.String())
	}
}

func TestLoadControllerConfigInvalidProxyAddrFailsClosed(t *testing.T) {
	for _, value := range []string{"", "0.0.0.0:8080", "127.0.0.1:0", "127.0.0.1:99999", "127.0.0.1:080"} {
		t.Run(fmt.Sprintf("value %q", value), func(t *testing.T) {
			cfg, err := loadControllerConfig(envLookup(map[string]string{
				envAuthMode:          "disabled",
				appaddr.EnvProxyAddr: value,
			}))
			if err == nil {
				t.Fatalf("loadControllerConfig succeeded with ATLAS_PROXY_ADDR=%q", value)
			}
			if !strings.Contains(err.Error(), "ATLAS_PROXY_ADDR") {
				t.Errorf("error %q does not name ATLAS_PROXY_ADDR", err)
			}
			if value != "" && strings.Contains(err.Error(), value) {
				t.Errorf("error %q echoes configured value %q", err, value)
			}
			if cfg.proxyPort != 0 {
				t.Errorf("cfg.proxyPort = %d on error, want 0", cfg.proxyPort)
			}
		})
	}
}

// TestZeroProxyPortStillReservesDefault8080 checks the zero-value
// fallback: a hand-built config with proxyPort 0 still reserves the
// default 8080 rather than silently dropping the guard.
func TestZeroProxyPortStillReservesDefault8080(t *testing.T) {
	reserved := reservedHostPortsFor(defaultListenAddr(), 0)
	if reserved.proxy != 8080 {
		t.Fatalf("reserved proxy port = %d, want 8080", reserved.proxy)
	}
}
