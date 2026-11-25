package main

import (
	"context"
	"net/http"
	"net/http/httptest"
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
		name        string
		env         map[string]string
		wantAddr    string
		wantFromEnv bool
		wantAuth    bool
		wantBase    string // "" means the default, localhost
		wantBaseEnv bool
		wantErr     string // substring; "" means success
	}{
		{
			name:     "defaults",
			env:      map[string]string{},
			wantAddr: "127.0.0.1:9000",
		},
		{
			name:        "custom base domain",
			env:         map[string]string{appaddr.EnvBaseDomain: "apps.home.arpa"},
			wantAddr:    "127.0.0.1:9000",
			wantBase:    "apps.home.arpa",
			wantBaseEnv: true,
		},
		{
			name:    "invalid base domain",
			env:     map[string]string{appaddr.EnvBaseDomain: "Apps.Example"},
			wantErr: "invalid ATLAS_BASE_DOMAIN: use lowercase DNS labels",
		},
		{
			name:    "empty base domain",
			env:     map[string]string{appaddr.EnvBaseDomain: ""},
			wantErr: "invalid ATLAS_BASE_DOMAIN: must not be empty",
		},
		{
			name:    "bad address reported before bad base domain",
			env:     map[string]string{controladdr.EnvAddr: "0.0.0.0:9000", appaddr.EnvBaseDomain: "1.2.3.4"},
			wantErr: "invalid ATLAS_CONTROLLER_ADDR",
		},
		{
			name:     "proxy address is not read by the controller",
			env:      map[string]string{appaddr.EnvProxyAddr: "0.0.0.0:8080"},
			wantAddr: "127.0.0.1:9000",
		},
		{
			name:     "token only",
			env:      map[string]string{apiauth.EnvToken: token},
			wantAddr: "127.0.0.1:9000",
			wantAuth: true,
		},
		{
			name:        "custom ipv6 address",
			env:         map[string]string{controladdr.EnvAddr: "[::1]:19000"},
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
			env:     map[string]string{controladdr.EnvAddr: "0.0.0.0:9000"},
			wantErr: "invalid ATLAS_CONTROLLER_ADDR: host must be",
		},
		{
			name:    "empty address",
			env:     map[string]string{controladdr.EnvAddr: ""},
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
				if cfg.auth.configured || cfg.addr != (listenAddr{}) || cfg.baseDomain != "" {
					t.Errorf("configuration returned with an error")
				}
				for _, v := range tt.env {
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
	server := newServer(addr, manager, authDisabled(), newProxySyncer(context.Background(), manager))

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

func TestNewServerZeroListenAddrPanics(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("newServer with a zero listenAddr did not panic")
		}
	}()

	manager := &recordingManager{}
	newServer(listenAddr{}, manager, authDisabled(), newProxySyncer(context.Background(), manager))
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
			newServer(listenAddr{addr: addr}, manager, authDisabled(), newProxySyncer(context.Background(), manager))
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
			name:     "defaults",
			env:      map[string]string{},
			wantLine: "configuration: listen=127.0.0.1:9000 (source=default) auth=disabled",
			wantBase: "configuration: base_domain=localhost (source=default)",
			wantMore: "WARNING: API authentication disabled: ATLAS_API_TOKEN is not set",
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
			env:      map[string]string{appaddr.EnvBaseDomain: "apps.home.arpa"},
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
