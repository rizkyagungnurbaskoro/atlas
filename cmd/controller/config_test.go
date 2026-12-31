package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/rizkyagungnurbaskoro/atlas/internal/apiauth"
	"github.com/rizkyagungnurbaskoro/atlas/internal/appaddr"
	"github.com/rizkyagungnurbaskoro/atlas/internal/controladdr"
)

// envLookup returns a lookup function over a fixed environment.
func envLookup(env map[string]string) func(string) (string, bool) {
	return func(key string) (string, bool) {
		v, ok := env[key]
		return v, ok
	}
}

func TestLoadControllerConfig(t *testing.T) {
	token := randomTestToken(t)

	tests := []struct {
		// Empty wantBase and zero wantProxyPort mean the defaults (localhost, 8080).
		name          string
		env           map[string]string
		wantAddr      string
		wantFromEnv   bool
		wantAuth      bool
		wantBase      string
		wantBaseEnv   bool
		wantProxyPort uint16
		wantErr       string // substring; "" means success
	}{
		{
			name:     "defaults with explicit auth opt-out",
			env:      map[string]string{envAuthMode: "disabled"},
			wantAddr: "127.0.0.1:9000",
		},
		{
			name:    "no token fails closed",
			env:     map[string]string{},
			wantErr: "ATLAS_API_TOKEN is not set; generate one with `openssl rand -hex 32`, or set ATLAS_API_AUTH=disabled to run without authentication (not recommended)",
		},
		{
			name:    "missing token reported before bad address",
			env:     map[string]string{controladdr.EnvAddr: "0.0.0.0:9000"},
			wantErr: "ATLAS_API_TOKEN is not set",
		},
		{
			name:    "token and opt-out are ambiguous",
			env:     map[string]string{apiauth.EnvToken: token, envAuthMode: "disabled"},
			wantErr: "set only one of them",
		},
		{
			name:    "unknown auth mode",
			env:     map[string]string{envAuthMode: "none"},
			wantErr: "invalid ATLAS_API_AUTH",
		},
		{
			name:        "custom base domain",
			env:         map[string]string{appaddr.EnvBaseDomain: "apps.home.arpa", apiauth.EnvToken: token},
			wantAddr:    "127.0.0.1:9000",
			wantAuth:    true,
			wantBase:    "apps.home.arpa",
			wantBaseEnv: true,
		},
		{
			name:    "invalid base domain",
			env:     map[string]string{appaddr.EnvBaseDomain: "Apps.Example", apiauth.EnvToken: token},
			wantErr: "invalid ATLAS_BASE_DOMAIN: use lowercase DNS labels",
		},
		{
			name:    "empty base domain",
			env:     map[string]string{appaddr.EnvBaseDomain: "", apiauth.EnvToken: token},
			wantErr: "invalid ATLAS_BASE_DOMAIN: must not be empty",
		},
		{
			name:    "bad address reported before bad base domain",
			env:     map[string]string{controladdr.EnvAddr: "0.0.0.0:9000", appaddr.EnvBaseDomain: "1.2.3.4", apiauth.EnvToken: token},
			wantErr: "invalid ATLAS_CONTROLLER_ADDR",
		},
		{
			name:          "custom proxy address port is loaded",
			env:           map[string]string{appaddr.EnvProxyAddr: "127.0.0.1:18080", apiauth.EnvToken: token},
			wantAddr:      "127.0.0.1:9000",
			wantAuth:      true,
			wantProxyPort: 18080,
		},
		{
			name:    "non-loopback proxy address refused",
			env:     map[string]string{appaddr.EnvProxyAddr: "0.0.0.0:8080", apiauth.EnvToken: token},
			wantErr: "invalid ATLAS_PROXY_ADDR",
		},
		{
			name:    "empty proxy address refused",
			env:     map[string]string{appaddr.EnvProxyAddr: "", apiauth.EnvToken: token},
			wantErr: "invalid ATLAS_PROXY_ADDR",
		},
		{
			name:     "token only",
			env:      map[string]string{apiauth.EnvToken: token},
			wantAddr: "127.0.0.1:9000",
			wantAuth: true,
		},
		{
			name:        "custom ipv6 address",
			env:         map[string]string{controladdr.EnvAddr: "[::1]:19000", envAuthMode: "disabled"},
			wantAddr:    "[::1]:19000",
			wantFromEnv: true,
		},
		{
			name:        "localhost normalized with token",
			env:         map[string]string{controladdr.EnvAddr: "localhost:19000", apiauth.EnvToken: token},
			wantAddr:    "127.0.0.1:19000",
			wantFromEnv: true,
			wantAuth:    true,
		},
		{
			name:    "non-loopback address",
			env:     map[string]string{controladdr.EnvAddr: "0.0.0.0:9000", apiauth.EnvToken: token},
			wantErr: "invalid ATLAS_CONTROLLER_ADDR: host must be",
		},
		{
			name:    "empty address",
			env:     map[string]string{controladdr.EnvAddr: "", apiauth.EnvToken: token},
			wantErr: "invalid ATLAS_CONTROLLER_ADDR: must be host:port",
		},
		{
			name:    "bad token reported before bad address",
			env:     map[string]string{apiauth.EnvToken: "short", controladdr.EnvAddr: "0.0.0.0:9000"},
			wantErr: "invalid ATLAS_API_TOKEN",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := loadControllerConfig(envLookup(tt.env))

			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("error = %v, want containing %q", err, tt.wantErr)
				}
				if cfg.auth.configured || cfg.addr != (listenAddr{}) || cfg.baseDomain != "" || cfg.proxyPort != 0 {
					t.Errorf("configuration returned with an error")
				}
				for k, v := range tt.env {
					if k == envAuthMode && v == authModeDisabled {
						continue // the documented literal, not a secret
					}
					if len(v) >= 4 && strings.Contains(err.Error(), v) {
						t.Errorf("error %q contains a configured value", err)
					}
				}
				return
			}

			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got := cfg.addr.String(); got != tt.wantAddr {
				t.Errorf("addr = %q, want %q", got, tt.wantAddr)
			}
			if cfg.addrFromEnv != tt.wantFromEnv {
				t.Errorf("addrFromEnv = %v, want %v", cfg.addrFromEnv, tt.wantFromEnv)
			}
			wantBase := tt.wantBase
			if wantBase == "" {
				wantBase = appaddr.DefaultBaseDomain
			}
			if cfg.baseDomain != wantBase || cfg.baseFromEnv != tt.wantBaseEnv {
				t.Errorf("base = (%q, %v), want (%q, %v)", cfg.baseDomain, cfg.baseFromEnv, wantBase, tt.wantBaseEnv)
			}
			wantProxyPort := tt.wantProxyPort
			if wantProxyPort == 0 {
				wantProxyPort = 8080
			}
			if cfg.proxyPort != wantProxyPort {
				t.Errorf("proxyPort = %d, want %d", cfg.proxyPort, wantProxyPort)
			}
			if !cfg.auth.configured || cfg.auth.enabled != tt.wantAuth {
				t.Errorf("auth configured=%v enabled=%v, want configured and enabled=%v",
					cfg.auth.configured, cfg.auth.enabled, tt.wantAuth)
			}
		})
	}
}

// TestServerCustomAddrKeepsHostAllowlist proves a custom listen address
// changes only server.Addr: the Host allowlist stays port-agnostic and
// still refuses non-loopback names.
func TestServerCustomAddrKeepsHostAllowlist(t *testing.T) {
	addr, fromEnv, err := loadListenAddr(envLookup(map[string]string{controladdr.EnvAddr: "127.0.0.1:19000"}))
	if err != nil || !fromEnv {
		t.Fatalf("loadListenAddr = (%v, %v), want custom address", fromEnv, err)
	}

	manager := &recordingManager{}
	server := newServer(addr, 0, manager, authDisabled(), newProxySyncer(context.Background(), manager))

	if server.Addr != "127.0.0.1:19000" {
		t.Fatalf("server.Addr = %q, want 127.0.0.1:19000", server.Addr)
	}

	hosts := []struct {
		host string
		want int
	}{
		{"127.0.0.1:19000", http.StatusOK},
		{"localhost:19000", http.StatusOK},
		{"[::1]:19000", http.StatusOK},
		{"localhost:29000", http.StatusOK},
		{"evil.example:19000", http.StatusForbidden},
	}

	for _, h := range hosts {
		t.Run(h.host, func(t *testing.T) {
			req := newLocalRequest(http.MethodGet, "/health", "")
			req.Host = h.host
			rec := httptest.NewRecorder()
			server.Handler.ServeHTTP(rec, req)
			if rec.Code != h.want {
				t.Fatalf("Host %q status = %d, want %d", h.host, rec.Code, h.want)
			}
		})
	}

	if calls := manager.Calls(); len(calls) != 0 {
		t.Fatalf("manager calls = %v, want none", calls)
	}
}

// TestDeployRejectsReservedHostPorts checks that deploy, streaming deploy
// and redeploy refuse a spec publishing the controller's listen port or
// the proxy port with a fixed 400 before any manager call, and that the
// controller port follows a custom listen address.
func TestDeployRejectsReservedHostPorts(t *testing.T) {
	custom, _, err := loadListenAddr(envLookup(map[string]string{controladdr.EnvAddr: "127.0.0.1:19000"}))
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name     string
		addr     listenAddr
		hostPort string
		wantCode map[string]int // by path; missing means 400
	}{
		{name: "default controller port", addr: defaultListenAddr(), hostPort: "9000"},
		{name: "proxy port", addr: defaultListenAddr(), hostPort: "8080"},
		{name: "custom controller port", addr: custom, hostPort: "19000"},
		{name: "proxy port with custom address", addr: custom, hostPort: "8080"},
		{
			name: "default port is free with custom address", addr: custom, hostPort: "9000",
			wantCode: map[string]int{"/deploy": http.StatusCreated, "/deploy/stream": http.StatusOK, "/redeploy/stream": http.StatusOK},
		},
		{
			name: "other port", addr: defaultListenAddr(), hostPort: "8082",
			wantCode: map[string]int{"/deploy": http.StatusCreated, "/deploy/stream": http.StatusOK, "/redeploy/stream": http.StatusOK},
		},
	}

	for _, tt := range tests {
		for _, path := range []string{"/deploy", "/deploy/stream", "/redeploy/stream"} {
			t.Run(tt.name+path, func(t *testing.T) {
				manager := &recordingManager{}
				server := newServer(tt.addr, 0, manager, authDisabled(), newProxySyncer(context.Background(), manager))
				body := strings.Replace(securityValidSpec, `"host_port":8082`, `"host_port":`+tt.hostPort, 1)

				rec := httptest.NewRecorder()
				server.Handler.ServeHTTP(rec, newLocalRequest(http.MethodPost, path, body))

				want, ok := tt.wantCode[path]
				if !ok {
					want = http.StatusBadRequest
				}
				if rec.Code != want {
					t.Fatalf("POST %s host_port %s = %d %q, want %d", path, tt.hostPort, rec.Code, rec.Body.String(), want)
				}
				if want != http.StatusBadRequest {
					return
				}
				if want := `{"error":"` + msgReservedHostPort + `"}` + "\n"; rec.Body.String() != want {
					t.Errorf("body = %q, want %q", rec.Body.String(), want)
				}
				if calls := manager.Calls(); len(calls) != 0 {
					t.Errorf("manager calls = %v, want none", calls)
				}
			})
		}
	}
}

func TestNewServerZeroListenAddrPanics(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("newServer with a zero listenAddr did not panic")
		}
	}()

	manager := &recordingManager{}
	newServer(listenAddr{}, 0, manager, authDisabled(), newProxySyncer(context.Background(), manager))
}

// TestNewServerHandBuiltListenAddrPanics checks that newServer re-applies
// the loopback rules, so a listenAddr built by hand cannot bind a
// non-loopback or unnormalized address.
func TestNewServerHandBuiltListenAddrPanics(t *testing.T) {
	for _, addr := range []string{"0.0.0.0:9000", ":9000", "192.168.1.10:9000", "localhost:9000", "127.0.0.1:0"} {
		t.Run(addr, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Fatalf("newServer with hand-built listenAddr %q did not panic", addr)
				}
			}()

			manager := &recordingManager{}
			newServer(listenAddr{addr: addr}, 0, manager, authDisabled(), newProxySyncer(context.Background(), manager))
		})
	}
}

func TestLogControllerConfig(t *testing.T) {
	token := randomTestToken(t)

	tests := []struct {
		name     string
		env      map[string]string
		wantLine string
		wantBase string
		wantMore string
	}{
		{
			name:     "defaults with explicit auth opt-out",
			env:      map[string]string{envAuthMode: "disabled"},
			wantLine: "configuration: listen=127.0.0.1:9000 (source=default) auth=disabled",
			wantBase: "configuration: base_domain=localhost (source=default)",
			wantMore: "WARNING: API authentication disabled by ATLAS_API_AUTH=disabled; any local process can use the controller",
		},
		{
			name:     "custom address with token",
			env:      map[string]string{controladdr.EnvAddr: "[::1]:19000", apiauth.EnvToken: token},
			wantLine: "configuration: listen=[::1]:19000 (source=ATLAS_CONTROLLER_ADDR) auth=enabled",
			wantBase: "configuration: base_domain=localhost (source=default)",
			wantMore: "API authentication enabled",
		},
		{
			name:     "custom base domain",
			env:      map[string]string{appaddr.EnvBaseDomain: "apps.home.arpa", envAuthMode: "disabled"},
			wantLine: "configuration: listen=127.0.0.1:9000 (source=default) auth=disabled",
			wantBase: "configuration: base_domain=apps.home.arpa (source=ATLAS_BASE_DOMAIN)",
			wantMore: "WARNING: API authentication disabled",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := loadControllerConfig(envLookup(tt.env))
			if err != nil {
				t.Fatalf("loadControllerConfig: %v", err)
			}

			logs := captureLog(t)
			logControllerConfig(cfg)

			out := logs.String()
			if strings.Count(out, "configuration: listen=") != 1 ||
				strings.Count(out, "configuration: base_domain=") != 1 ||
				strings.Count(out, "configuration:") != 2 {
				t.Errorf("log = %q, want exactly one listen and one base_domain configuration line", out)
			}
			// The listen line is unchanged: it ends right after auth=.
			if !strings.Contains(out, tt.wantLine+"\n") {
				t.Errorf("log = %q, want line %q", out, tt.wantLine)
			}
			if !strings.Contains(out, tt.wantBase+"\n") {
				t.Errorf("log = %q, want line %q", out, tt.wantBase)
			}
			if !strings.Contains(out, tt.wantMore) {
				t.Errorf("log = %q, want %q", out, tt.wantMore)
			}
			if strings.Contains(out, token) || strings.Contains(out, token[:16]) {
				t.Errorf("log contains the token")
			}
		})
	}
}

// TestRunRefusesMissingTokenBeforeDocker checks that a controller started
// without ATLAS_API_TOKEN and without the explicit opt-out exits with an
// actionable configuration error before it creates a Docker client or
// listens. An invalid base domain is a backstop: if the token check ever
// passed, run would still fail instead of serving.
func TestRunRefusesMissingTokenBeforeDocker(t *testing.T) {
	for _, key := range []string{apiauth.EnvToken, envAuthMode} {
		t.Setenv(key, "") // registers the restore of the previous value
		os.Unsetenv(key)
	}
	t.Setenv("DOCKER_HOST", "unix:///nonexistent/atlas-test.sock")
	t.Setenv(appaddr.EnvBaseDomain, "Invalid.Example")

	logs := captureLog(t)
	err := run()
	if err == nil || !strings.Contains(err.Error(), "configuration error: ATLAS_API_TOKEN is not set") {
		t.Fatalf("run() = %v, want the missing-token configuration error", err)
	}
	if strings.Contains(logs.String(), "configuration: listen=") {
		t.Errorf("log = %q, want no configuration line before the error", logs.String())
	}
}
