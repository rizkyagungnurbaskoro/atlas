package main

import (
	"strings"
	"testing"

	"github.com/rizkyagungnurbaskoro/atlas/internal/apiauth"
	"github.com/rizkyagungnurbaskoro/atlas/internal/appaddr"
)

// These tests use t.Setenv and must not call t.Parallel.

func TestLoadReachability(t *testing.T) {
	tests := []struct {
		name    string
		env     map[string]string
		want    reachability
		wantErr string
	}{
		{name: "defaults", env: map[string]string{}, want: reachability{baseDomain: "localhost", proxyPort: 8080}},
		{
			name: "custom",
			env:  map[string]string{appaddr.EnvBaseDomain: "apps.home.arpa", appaddr.EnvProxyAddr: "[::1]:18080"},
			want: reachability{baseDomain: "apps.home.arpa", proxyPort: 18080},
		},
		{
			name: "localhost proxy",
			env:  map[string]string{appaddr.EnvProxyAddr: "localhost:80"},
			want: reachability{baseDomain: "localhost", proxyPort: 80},
		},
		{name: "invalid base", env: map[string]string{appaddr.EnvBaseDomain: "*.test"}, wantErr: "invalid ATLAS_BASE_DOMAIN"},
		{name: "non-loopback proxy", env: map[string]string{appaddr.EnvProxyAddr: "0.0.0.0:8080"}, wantErr: "invalid ATLAS_PROXY_ADDR"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := loadReachability(func(k string) (string, bool) {
				v, ok := tt.env[k]
				return v, ok
			})
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("error = %v, want containing %q", err, tt.wantErr)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Fatalf("loadReachability = (%+v, %v), want %+v", got, err, tt.want)
			}
		})
	}
}

// TestDeployInvalidReachabilitySendsNoRequest checks that an invalid
// ATLAS_BASE_DOMAIN or ATLAS_PROXY_ADDR fails the deploy before any
// request reaches the controller.
func TestDeployInvalidReachabilitySendsNoRequest(t *testing.T) {
	tests := []struct {
		name    string
		key     string
		value   string
		wantErr string
	}{
		{"empty base", appaddr.EnvBaseDomain, "", "invalid ATLAS_BASE_DOMAIN: must not be empty"},
		{"IP base", appaddr.EnvBaseDomain, "192.168.1.10", "invalid ATLAS_BASE_DOMAIN: must be a domain name"},
		{"reserved base", appaddr.EnvBaseDomain, "x.invalid", "invalid ATLAS_BASE_DOMAIN: the .invalid domain is reserved"},
		{"all interfaces proxy", appaddr.EnvProxyAddr, "0.0.0.0:8080", "invalid ATLAS_PROXY_ADDR: host must be"},
		{"proxy without port", appaddr.EnvProxyAddr, "127.0.0.9", "invalid ATLAS_PROXY_ADDR: must be host:port"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			unsetToken(t)
			unsetEnv(t, appaddr.EnvBaseDomain)
			unsetEnv(t, appaddr.EnvProxyAddr)
			t.Setenv(tt.key, tt.value)
			stub := newControllerStub(t, false)

			err := deployAppAt(stub.server.URL, writeDeployFile(t))
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("error = %v, want containing %q", err, tt.wantErr)
			}
			if tt.value != "" && strings.Contains(err.Error(), tt.value) {
				t.Errorf("error %q contains the configured value", err)
			}
			if n := len(stub.requests()); n != 0 {
				t.Fatalf("controller received %d requests, want 0", n)
			}
		})
	}
}

// TestDeployValidReachabilitySucceeds checks a deploy with custom values
// still sends exactly one request.
func TestDeployValidReachabilitySucceeds(t *testing.T) {
	t.Setenv(apiauth.EnvToken, randomCLIToken(t))
	t.Setenv(appaddr.EnvBaseDomain, "apps.home.arpa")
	t.Setenv(appaddr.EnvProxyAddr, "127.0.0.1:18080")
	stub := newControllerStub(t, false)

	if err := deployAppAt(stub.server.URL, writeDeployFile(t)); err != nil {
		t.Fatalf("deploy: %v", err)
	}
	if n := len(stub.requests()); n != 1 {
		t.Fatalf("controller received %d requests, want 1", n)
	}
}

// TestInitInvalidProxyAddrFailsBeforeDocker checks that atlas init
// rejects an invalid ATLAS_PROXY_ADDR before contacting Docker. DOCKER_HOST
// points at a socket that does not exist, so reaching Docker would fail
// with a different error.
func TestInitInvalidProxyAddrFailsBeforeDocker(t *testing.T) {
	t.Setenv("DOCKER_HOST", "unix:///nonexistent/atlas-test-docker.sock")
	// DOCKER_CONTEXT takes precedence over DOCKER_HOST; clear it so a
	// regression can never reach a real daemon.
	t.Setenv("DOCKER_CONTEXT", "")
	t.Setenv("ATLAS_HOME", t.TempDir())

	for _, value := range []string{"0.0.0.0:8080", "192.168.1.10:8080", "", "127.0.0.1:0"} {
		t.Run(value, func(t *testing.T) {
			t.Setenv(appaddr.EnvProxyAddr, value)

			err := initAtlas()
			if err == nil || !strings.Contains(err.Error(), "configuration error: invalid ATLAS_PROXY_ADDR") {
				t.Fatalf("initAtlas() = %v, want a configuration error", err)
			}
		})
	}
}
