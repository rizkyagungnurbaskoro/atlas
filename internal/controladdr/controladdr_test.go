package controladdr

import (
	"strings"
	"testing"
)

// lookupFrom returns a lookup function that reports name as set to value,
// or as unset when set is false.
func lookupFrom(name, value string, set bool) func(string) (string, bool) {
	return func(key string) (string, bool) {
		if set && key == name {
			return value, true
		}
		return "", false
	}
}

// assertNoValue fails if err echoes the configured value. Values that
// are empty, or that the fixed message itself happens to contain (for
// example "127.0.0.1" in the format hint), are skipped.
func assertNoValue(t *testing.T, err error, value, fixedMessage string) {
	t.Helper()
	trimmed := strings.TrimSpace(value)
	if trimmed == "" || strings.Contains(fixedMessage, trimmed) {
		return
	}
	if strings.Contains(err.Error(), trimmed) {
		t.Errorf("error %q contains the configured value", err)
	}
}

func TestIsLoopbackName(t *testing.T) {
	tests := []struct {
		host string
		want bool
	}{
		{"127.0.0.1", true},
		{"::1", true},
		{"localhost", true},
		{"LOCALHOST", true},
		{"LocalHost", true},
		{"", false},
		{"[::1]", false},
		{"127.0.0.2", false},
		{"127.1", false},
		{"0.0.0.0", false},
		{"::", false},
		{"::ffff:127.0.0.1", false},
		{"0:0:0:0:0:0:0:1", false},
		{"::1%lo0", false},
		{"localhost.", false},
		{"localhoſt", false}, // U+017F folds to "s" under Unicode rules
		{" localhost", false},
		{"example.com", false},
	}

	for _, tt := range tests {
		if got := IsLoopbackName(tt.host); got != tt.want {
			t.Errorf("IsLoopbackName(%q) = %v, want %v", tt.host, got, tt.want)
		}
	}
}

func TestLoadListenAddr(t *testing.T) {
	const (
		formatErr = "invalid ATLAS_CONTROLLER_ADDR: must be host:port, for example 127.0.0.1:9000 or [::1]:9000"
		portErr   = "invalid ATLAS_CONTROLLER_ADDR: port must be 1-65535"
		hostErr   = "invalid ATLAS_CONTROLLER_ADDR: host must be 127.0.0.1, ::1 or localhost; remote management is not supported, use an SSH tunnel (see docs/security.md)"
	)

	tests := []struct {
		name        string
		value       string
		unset       bool
		want        string
		wantFromEnv bool
		wantErr     string // exact message; "" means success
	}{
		{name: "unset uses default", unset: true, want: DefaultAddr},
		{name: "default value", value: "127.0.0.1:9000", want: "127.0.0.1:9000", wantFromEnv: true},
		{name: "custom port", value: "127.0.0.1:19000", want: "127.0.0.1:19000", wantFromEnv: true},
		{name: "ipv6 loopback", value: "[::1]:9000", want: "[::1]:9000", wantFromEnv: true},
		{name: "localhost normalized", value: "localhost:9000", want: "127.0.0.1:9000", wantFromEnv: true},
		{name: "uppercase localhost normalized", value: "LOCALHOST:9000", want: "127.0.0.1:9000", wantFromEnv: true},
		{name: "max port", value: "127.0.0.1:65535", want: "127.0.0.1:65535", wantFromEnv: true},

		{name: "empty", value: "", wantErr: formatErr},
		{name: "whitespace only", value: "   ", wantErr: formatErr},
		{name: "leading space", value: " 127.0.0.1:9000", wantErr: hostErr},
		{name: "trailing newline", value: "127.0.0.1:9000\n", wantErr: portErr},
		{name: "missing port", value: "127.0.0.1", wantErr: formatErr},
		{name: "empty port", value: "127.0.0.1:", wantErr: portErr},
		{name: "port zero", value: "127.0.0.1:0", wantErr: portErr},
		{name: "leading zero port", value: "127.0.0.1:09000", wantErr: portErr},
		{name: "port too large", value: "127.0.0.1:65536", wantErr: portErr},
		{name: "signed port", value: "127.0.0.1:+90", wantErr: portErr},
		{name: "named port", value: "127.0.0.1:http", wantErr: portErr},
		{name: "empty host", value: ":9000", wantErr: hostErr},
		{name: "all ipv4", value: "0.0.0.0:9000", wantErr: hostErr},
		{name: "all ipv6", value: "[::]:9000", wantErr: hostErr},
		{name: "unbracketed ipv6", value: "::1:9000", wantErr: formatErr},
		{name: "ipv6 zone", value: "[::1%lo0]:9000", wantErr: hostErr},
		{name: "ipv4 mapped", value: "[::ffff:127.0.0.1]:9000", wantErr: hostErr},
		{name: "other 127/8", value: "127.0.0.2:9000", wantErr: hostErr},
		{name: "short ipv4", value: "127.1:9000", wantErr: hostErr},
		{name: "bracketed ipv4", value: "[127.0.0.1]:9000", wantErr: hostErr},
		{name: "bracketed localhost", value: "[localhost]:9000", wantErr: hostErr},
		{name: "trailing dot localhost", value: "localhost.:9000", wantErr: hostErr},
		{name: "lan address", value: "192.168.1.10:9000", wantErr: hostErr},
		{name: "public name", value: "example.com:9000", wantErr: hostErr},
		{name: "url instead of address", value: "http://127.0.0.1:9000", wantErr: formatErr},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, fromEnv, err := LoadListenAddr(lookupFrom(EnvAddr, tt.value, !tt.unset))

			if tt.wantErr != "" {
				if err == nil {
					t.Fatalf("LoadListenAddr(%q) = %q, want error %q", tt.value, got, tt.wantErr)
				}
				if err.Error() != tt.wantErr {
					t.Errorf("error = %q, want %q", err, tt.wantErr)
				}
				if got != "" || fromEnv {
					t.Errorf("got (%q, %v) with error, want zero values", got, fromEnv)
				}
				assertNoValue(t, err, tt.value, tt.wantErr)
				return
			}

			if err != nil {
				t.Fatalf("LoadListenAddr(%q) error: %v", tt.value, err)
			}
			if got != tt.want || fromEnv != tt.wantFromEnv {
				t.Errorf("LoadListenAddr(%q) = (%q, %v), want (%q, %v)", tt.value, got, fromEnv, tt.want, tt.wantFromEnv)
			}
		})
	}
}

func TestLoadListenAddrIgnoresOtherVariables(t *testing.T) {
	got, fromEnv, err := LoadListenAddr(lookupFrom(EnvURL, "0.0.0.0:9000", true))
	if err != nil || got != DefaultAddr || fromEnv {
		t.Fatalf("LoadListenAddr = (%q, %v, %v), want (%q, false, nil)", got, fromEnv, err, DefaultAddr)
	}
}

func TestLoadControllerURL(t *testing.T) {
	const (
		formatErr = "invalid ATLAS_CONTROLLER_URL: must be http://host:port"
		httpsErr  = "invalid ATLAS_CONTROLLER_URL: https is not supported; the controller serves plain HTTP on loopback"
		partsErr  = "invalid ATLAS_CONTROLLER_URL: must not contain credentials, path, query or fragment"
		hostErr   = "invalid ATLAS_CONTROLLER_URL: host must be 127.0.0.1, [::1] or localhost; for a remote controller use an SSH tunnel"
		portReq   = "invalid ATLAS_CONTROLLER_URL: port is required"
		portErr   = "invalid ATLAS_CONTROLLER_URL: port must be 1-65535"
	)

	tests := []struct {
		name    string
		value   string
		unset   bool
		want    string
		wantErr string // exact message; "" means success
	}{
		{name: "unset uses default", unset: true, want: DefaultURL},
		{name: "default value", value: "http://127.0.0.1:9000", want: "http://127.0.0.1:9000"},
		{name: "trailing slash normalized", value: "http://127.0.0.1:9000/", want: "http://127.0.0.1:9000"},
		{name: "localhost normalized", value: "http://localhost:19000", want: "http://127.0.0.1:19000"},
		{name: "uppercase localhost normalized", value: "http://LOCALHOST:19000", want: "http://127.0.0.1:19000"},
		{name: "ipv6 loopback", value: "http://[::1]:9000", want: "http://[::1]:9000"},
		{name: "uppercase scheme", value: "HTTP://127.0.0.1:9000", want: "http://127.0.0.1:9000"},

		{name: "empty", value: "", wantErr: formatErr},
		{name: "whitespace", value: " http://127.0.0.1:9000", wantErr: formatErr},
		{name: "https", value: "https://127.0.0.1:9000", wantErr: httpsErr},
		{name: "missing port", value: "http://127.0.0.1", wantErr: portReq},
		{name: "empty port", value: "http://127.0.0.1:", wantErr: portReq},
		{name: "port zero", value: "http://127.0.0.1:0", wantErr: portErr},
		{name: "leading zero port", value: "http://127.0.0.1:09000", wantErr: portErr},
		{name: "port too large", value: "http://127.0.0.1:65536", wantErr: portErr},
		{name: "credentials", value: "http://u:p@127.0.0.1:9000", wantErr: partsErr},
		{name: "user only", value: "http://admin@127.0.0.1:9000", wantErr: partsErr},
		{name: "path", value: "http://127.0.0.1:9000/x", wantErr: partsErr},
		{name: "double slash path", value: "http://127.0.0.1:9000//", wantErr: partsErr},
		{name: "escaped path", value: "http://127.0.0.1:9000/%2F", wantErr: partsErr},
		{name: "query", value: "http://127.0.0.1:9000/?a=1", wantErr: partsErr},
		{name: "query without slash", value: "http://127.0.0.1:9000?a=1", wantErr: partsErr},
		{name: "empty query", value: "http://127.0.0.1:9000?", wantErr: partsErr},
		{name: "fragment", value: "http://127.0.0.1:9000#f", wantErr: partsErr},
		{name: "empty fragment", value: "http://127.0.0.1:9000/#", wantErr: partsErr},
		{name: "public name", value: "http://example.com:9000", wantErr: hostErr},
		{name: "all ipv4", value: "http://0.0.0.0:9000", wantErr: hostErr},
		{name: "other 127/8", value: "http://127.0.0.2:9000", wantErr: hostErr},
		{name: "ipv6 zone", value: "http://[::1%25lo0]:9000", wantErr: hostErr},
		{name: "ipv4 mapped", value: "http://[::ffff:127.0.0.1]:9000", wantErr: hostErr},
		{name: "trailing dot localhost", value: "http://localhost.:9000", wantErr: hostErr},
		{name: "empty host", value: "http://:9000", wantErr: hostErr},
		{name: "no scheme", value: "127.0.0.1:9000", wantErr: formatErr},
		{name: "opaque http", value: "http:127.0.0.1:9000", wantErr: formatErr},
		{name: "mailto", value: "mailto:x", wantErr: formatErr},
		{name: "unix scheme", value: "unix:///var/run/atlas.sock", wantErr: formatErr},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := LoadControllerURL(lookupFrom(EnvURL, tt.value, !tt.unset))

			if tt.wantErr != "" {
				if err == nil {
					t.Fatalf("LoadControllerURL(%q) = %q, want error %q", tt.value, got, tt.wantErr)
				}
				if err.Error() != tt.wantErr {
					t.Errorf("error = %q, want %q", err, tt.wantErr)
				}
				if got != "" {
					t.Errorf("got %q with error, want empty", got)
				}
				assertNoValue(t, err, tt.value, tt.wantErr)
				return
			}

			if err != nil {
				t.Fatalf("LoadControllerURL(%q) error: %v", tt.value, err)
			}
			if got != tt.want {
				t.Errorf("LoadControllerURL(%q) = %q, want %q", tt.value, got, tt.want)
			}
		})
	}
}

// TestLoadControllerURLNeverEchoesCredentials checks that neither the
// password nor any userinfo fragment appears in the error, including for
// URLs that url.Parse itself rejects.
func TestLoadControllerURLNeverEchoesCredentials(t *testing.T) {
	const password = "s3cr3t-Passw0rd"
	values := []string{
		"http://u:" + password + "@127.0.0.1:9000",
		"https://u:" + password + "@127.0.0.1:9000",
		"http://u:" + password + "@example.com:9000",
		"http://u:" + password + "@127.0.0.1:9000/x",
		"http://u:" + password + "@[::1%zz]:9000",   // url.Parse error
		"http://u:" + password + "@127.0.0.1:bad",   // url.Parse error
		"ht tp://u:" + password + "@127.0.0.1:9000", // url.Parse error
	}

	for _, value := range values {
		_, err := LoadControllerURL(lookupFrom(EnvURL, value, true))
		if err == nil {
			t.Fatalf("expected an error for a URL with credentials")
		}
		if msg := err.Error(); strings.Contains(msg, password) || strings.Contains(msg, "p@") ||
			strings.Contains(msg, "u:") || strings.Contains(msg, "@") {
			t.Errorf("error %q leaks userinfo", msg)
		}
	}
}

func TestIsLoopbackIP(t *testing.T) {
	for host, want := range map[string]bool{
		"127.0.0.1": true, "::1": true,
		"localhost": false, "[::1]": false, "127.0.0.2": false, "0.0.0.0": false, "": false,
	} {
		if got := IsLoopbackIP(host); got != want {
			t.Errorf("IsLoopbackIP(%q) = %v, want %v", host, got, want)
		}
	}
}

func TestValidListenAddr(t *testing.T) {
	for addr, want := range map[string]bool{
		"127.0.0.1:9000": true, "[::1]:19000": true,
		"localhost:9000": false, // valid input, but not the normalized form
		"0.0.0.0:9000":   false, ":9000": false, "": false, "127.0.0.1:0": false,
	} {
		if got := ValidListenAddr(addr); got != want {
			t.Errorf("ValidListenAddr(%q) = %v, want %v", addr, got, want)
		}
	}
}
