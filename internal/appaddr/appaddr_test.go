package appaddr

import (
	"encoding/json"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// envLookup returns a lookup function over a fixed environment.
func envLookup(env map[string]string) func(string) (string, bool) {
	return func(key string) (string, bool) {
		v, ok := env[key]
		return v, ok
	}
}

// label returns a valid DNS label of n characters.
func label(n int) string {
	return "a" + strings.Repeat("b", n-1)
}

// domainOfLen returns a valid domain of exactly n characters (n >= 5),
// built from labels of at most 63 characters and ending in ".test".
func domainOfLen(n int) string {
	var parts []string
	remaining := n - len(".test")
	for remaining > 0 {
		size := min(remaining, 63)
		if remaining-size == 1 {
			// Avoid leaving room only for a separator dot.
			size--
		}
		parts = append(parts, label(size))
		remaining -= size
		if remaining > 0 {
			remaining-- // dot
		}
	}
	return strings.Join(parts, ".") + ".test"
}

func TestDomainOfLenHelper(t *testing.T) {
	for _, n := range []int{212, 213, 100} {
		if got := len(domainOfLen(n)); got != n {
			t.Fatalf("len(domainOfLen(%d)) = %d", n, got)
		}
	}
}

func TestLoadBaseDomain(t *testing.T) {
	const prefix = "invalid ATLAS_BASE_DOMAIN: "
	const (
		msgEmpty    = prefix + "must not be empty"
		msgSyntax   = prefix + "use lowercase DNS labels (a-z, 0-9, hyphen) separated by single dots, for example localhost or apps.home.arpa; wildcards, uppercase, and leading or trailing dots are not allowed"
		msgLabel    = prefix + "each label must be 1-63 characters and must not start or end with a hyphen"
		msgLength   = prefix + "must be at most 212 characters so <app>.<base> fits in 253"
		msgIP       = prefix + "must be a domain name, not an IP address"
		msgReserved = prefix + "the .invalid domain is reserved"
	)

	tests := []struct {
		name  string
		value string
		// wantErr is the full message ("" means accepted). An exact
		// match also proves the error never echoes the value.
		wantErr string
	}{
		{name: "localhost", value: "localhost"},
		{name: "home.arpa", value: "apps.home.arpa"},
		{name: "short test", value: "a.test"},
		{name: "punycode", value: "xn--bcher-kva.test"},
		{name: "63-char label", value: label(63) + ".test"},
		{name: "212 total", value: domainOfLen(212)},

		{name: "empty", value: "", wantErr: msgEmpty},
		{name: "leading space", value: " localhost", wantErr: msgSyntax},
		{name: "trailing dot", value: "localhost.", wantErr: msgSyntax},
		{name: "leading dot", value: ".localhost", wantErr: msgSyntax},
		{name: "double dot", value: "a..b", wantErr: msgSyntax},
		{name: "wildcard", value: "*.test", wantErr: msgSyntax},
		{name: "uppercase", value: "Apps.test", wantErr: msgSyntax},
		{name: "leading hyphen", value: "-a.test", wantErr: msgLabel},
		{name: "trailing hyphen", value: "a-.test", wantErr: msgLabel},
		{name: "64-char label", value: label(64) + ".test", wantErr: msgLabel},
		{name: "213 total", value: domainOfLen(213), wantErr: msgLength},
		{name: "private IPv4", value: "192.168.1.10", wantErr: msgIP},
		{name: "public IPv4", value: "1.2.3.4", wantErr: msgIP},
		{name: "numeric last label", value: "a.123", wantErr: msgIP},
		{name: "IPv6", value: "::1", wantErr: msgSyntax},
		{name: "bracketed IPv6", value: "[::1]", wantErr: msgSyntax},
		{name: "underscore", value: "a_b.test", wantErr: msgSyntax},
		{name: "semicolon", value: "a;b", wantErr: msgSyntax},
		{name: "reserved invalid", value: "invalid", wantErr: msgReserved},
		{name: "under invalid", value: "x.invalid", wantErr: msgReserved},
		{name: "non-ASCII long s", value: "ſ.test", wantErr: msgSyntax},
		{name: "inner space", value: "a b", wantErr: msgSyntax},
		{name: "newline", value: "a.test\n", wantErr: msgSyntax},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			base, fromEnv, err := LoadBaseDomain(envLookup(map[string]string{EnvBaseDomain: tt.value}))

			if got := ValidBaseDomain(tt.value); got != (tt.wantErr == "") {
				t.Errorf("ValidBaseDomain(%q) = %v, want %v", tt.value, got, tt.wantErr == "")
			}

			if tt.wantErr != "" {
				if err == nil || err.Error() != tt.wantErr {
					t.Fatalf("error = %v, want %q", err, tt.wantErr)
				}
				if base != "" || fromEnv {
					t.Errorf("got (%q, %v) with an error, want zero values", base, fromEnv)
				}
				return
			}

			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if base != tt.value || !fromEnv {
				t.Fatalf("got (%q, %v), want (%q, true)", base, fromEnv, tt.value)
			}
		})
	}
}

func TestLoadBaseDomainUnset(t *testing.T) {
	base, fromEnv, err := LoadBaseDomain(envLookup(nil))
	if err != nil || base != DefaultBaseDomain || fromEnv {
		t.Fatalf("LoadBaseDomain(unset) = (%q, %v, %v), want (%q, false, nil)", base, fromEnv, err, DefaultBaseDomain)
	}
	if !ValidBaseDomain(DefaultBaseDomain) {
		t.Fatal("DefaultBaseDomain is not valid")
	}
}

func TestHostnameAndAppURL(t *testing.T) {
	if got := Hostname("demo", "localhost"); got != "demo.localhost" {
		t.Errorf("Hostname = %q, want demo.localhost", got)
	}

	tests := []struct {
		app, base string
		port      uint16
		want      string
	}{
		{"demo", "localhost", 8080, "http://demo.localhost:8080"},
		{"demo", "apps.home.arpa", 80, "http://demo.apps.home.arpa"},
		{"web", "a.test", 18080, "http://web.a.test:18080"},
	}
	for _, tt := range tests {
		if got := AppURL(tt.app, tt.base, tt.port); got != tt.want {
			t.Errorf("AppURL(%q, %q, %d) = %q, want %q", tt.app, tt.base, tt.port, got, tt.want)
		}
	}
}

func TestLoadProxyAddr(t *testing.T) {
	const prefix = "invalid ATLAS_PROXY_ADDR: "
	const (
		msgFormat = prefix + "must be host:port, for example 127.0.0.1:8080 or [::1]:8080"
		msgPort   = prefix + "port must be 1-65535"
		msgHost   = prefix + "host must be 127.0.0.1, ::1 or localhost; serving applications on other interfaces is not supported in this release"
	)

	tests := []struct {
		name  string
		value string
		want  string // normalized address when accepted
		// wantErr is the full message ("" means accepted). An exact
		// match also proves the error never echoes the value.
		wantErr string
	}{
		{name: "default", value: "127.0.0.1:8080", want: "127.0.0.1:8080"},
		{name: "ipv6 loopback", value: "[::1]:18080", want: "[::1]:18080"},
		{name: "localhost normalized", value: "localhost:8080", want: "127.0.0.1:8080"},
		{name: "LOCALHOST normalized", value: "LOCALHOST:8080", want: "127.0.0.1:8080"},
		{name: "port 80", value: "127.0.0.1:80", want: "127.0.0.1:80"},
		{name: "port 65535", value: "127.0.0.1:65535", want: "127.0.0.1:65535"},

		{name: "all interfaces", value: "0.0.0.0:8080", wantErr: msgHost},
		{name: "empty host", value: ":8080", wantErr: msgHost},
		{name: "LAN address", value: "192.168.1.10:8080", wantErr: msgHost},
		{name: "other 127/8", value: "127.0.0.2:8080", wantErr: msgHost},
		{name: "mapped IPv4", value: "[::ffff:127.0.0.1]:8080", wantErr: msgHost},
		{name: "trailing-dot localhost", value: "localhost.:8080", wantErr: msgHost},
		{name: "bracketed IPv4", value: "[127.0.0.1]:8080", wantErr: msgHost},
		{name: "zoned IPv6", value: "[::1%lo0]:8080", wantErr: msgHost},
		{name: "port zero", value: "127.0.0.1:0", wantErr: msgPort},
		{name: "leading zero port", value: "127.0.0.1:08080", wantErr: msgPort},
		{name: "port too large", value: "127.0.0.1:65536", wantErr: msgPort},
		{name: "named port", value: "127.0.0.1:http", wantErr: msgPort},
		{name: "no port", value: "127.0.0.1", wantErr: msgFormat},
		{name: "URL", value: "http://127.0.0.1:8080", wantErr: msgFormat},
		{name: "unbracketed IPv6", value: "::1:8080", wantErr: msgFormat},
		{name: "empty", value: "", wantErr: msgFormat},
		{name: "leading space", value: " 127.0.0.1:8080", wantErr: msgHost},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			addr, fromEnv, err := LoadProxyAddr(envLookup(map[string]string{EnvProxyAddr: tt.value}))

			if tt.wantErr != "" {
				if err == nil || err.Error() != tt.wantErr {
					t.Fatalf("error = %v, want %q", err, tt.wantErr)
				}
				if addr.IsValid() || fromEnv {
					t.Errorf("got (%v, %v) with an error, want zero values", addr, fromEnv)
				}
				return
			}

			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if addr.String() != tt.want || !fromEnv {
				t.Fatalf("got (%v, %v), want (%s, true)", addr, fromEnv, tt.want)
			}
		})
	}
}

func TestLoadProxyAddrUnset(t *testing.T) {
	addr, fromEnv, err := LoadProxyAddr(envLookup(nil))
	if err != nil || fromEnv || addr != netip.MustParseAddrPort(DefaultProxyAddr) {
		t.Fatalf("LoadProxyAddr(unset) = (%v, %v, %v), want (%s, false, nil)", addr, fromEnv, err, DefaultProxyAddr)
	}
}

// TestSharedVectors runs the vectors the dashboard's TypeScript port
// also runs (dashboard/tests/unit/appaddr.test.ts), so the two cannot
// drift apart.
func TestSharedVectors(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "addr_vectors.json"))
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		BaseDomain struct{ Accept, Reject []string } `json:"base_domain"`
		ProxyAddr  struct {
			Accept [][2]any `json:"accept"`
			Reject []string `json:"reject"`
		} `json:"proxy_addr"`
		AppURL [][4]any `json:"app_url"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	for _, s := range v.BaseDomain.Accept {
		if !ValidBaseDomain(s) {
			t.Errorf("base domain %q rejected, want accepted", s)
		}
	}
	for _, s := range v.BaseDomain.Reject {
		if ValidBaseDomain(s) {
			t.Errorf("base domain %q accepted, want rejected", s)
		}
	}
	for _, c := range v.ProxyAddr.Accept {
		addr, err := parseProxyAddr(c[0].(string))
		if err != nil || int(addr.Port()) != int(c[1].(float64)) {
			t.Errorf("proxy addr %q = %v, %v; want port %v", c[0], addr, err, c[1])
		}
	}
	for _, s := range v.ProxyAddr.Reject {
		if _, err := parseProxyAddr(s); err == nil {
			t.Errorf("proxy addr %q accepted, want rejected", s)
		}
	}
	for _, c := range v.AppURL {
		if got := AppURL(c[0].(string), c[1].(string), uint16(c[2].(float64))); got != c[3].(string) {
			t.Errorf("AppURL(%v, %v, %v) = %q, want %q", c[0], c[1], c[2], got, c[3])
		}
	}
}
