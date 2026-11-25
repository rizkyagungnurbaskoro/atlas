// Package appaddr holds the shared rules for where Atlas applications are
// reached: the base domain that application hostnames are built from and
// the host address the Atlas proxy publishes. It covers the environment
// variables, their defaults, and which values are valid.
//
// It is used by the Docker manager (internal/docker), the Controller
// (cmd/controller) and the CLI (cmd/atlas). It depends only on the
// standard library and must not import other Atlas packages.
//
// The proxy address is loopback-only in this release: serving
// applications on other interfaces is not supported.
//
// No function in this package includes the configured value in a
// returned error.
package appaddr

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"
)

// Environment variables.
const (
	// EnvBaseDomain is the domain application hostnames are built from:
	// an application named app is routed at app.<base>.
	EnvBaseDomain = "ATLAS_BASE_DOMAIN"
	// EnvProxyAddr is the host address (host:port) atlas init publishes
	// the proxy on, and the address the CLI prints application URLs for.
	EnvProxyAddr = "ATLAS_PROXY_ADDR"
)

// Defaults used when the corresponding variable is unset.
const (
	DefaultBaseDomain = "localhost"
	DefaultProxyAddr  = "127.0.0.1:8080"
)

// MaxBaseDomainLen is the longest accepted base domain. Application names
// are at most 40 characters, so <app>.<base> stays within the 253
// characters of a DNS name.
const MaxBaseDomainLen = 212

// maxLabelLen is the longest DNS label.
const maxLabelLen = 63

// reservedLabel is the top-level domain that is never routed: it is
// reserved by RFC 6761, and the atlas init readiness probe uses it for a
// Host that must reach the default 404 server.
const reservedLabel = "invalid"

// Validation errors. Their text never contains the configured value.
var (
	errBaseEmpty    = errors.New("must not be empty")
	errBaseSyntax   = errors.New("use lowercase DNS labels (a-z, 0-9, hyphen) separated by single dots, for example localhost or apps.home.arpa; wildcards, uppercase, and leading or trailing dots are not allowed")
	errBaseLabel    = errors.New("each label must be 1-63 characters and must not start or end with a hyphen")
	errBaseLength   = fmt.Errorf("must be at most %d characters so <app>.<base> fits in 253", MaxBaseDomainLen)
	errBaseIP       = errors.New("must be a domain name, not an IP address")
	errBaseReserved = errors.New("the .invalid domain is reserved")

	errProxyFormat = errors.New("must be host:port, for example 127.0.0.1:8080 or [::1]:8080")
	errProxyPort   = errors.New("port must be 1-65535")
	errProxyHost   = errors.New("host must be 127.0.0.1, ::1 or localhost; serving applications on other interfaces is not supported in this release")
)

// LoadBaseDomain reads EnvBaseDomain through lookup (normally
// os.LookupEnv).
//
// An unset variable yields DefaultBaseDomain with fromEnv false. A set
// variable, even an empty one, must be a valid base domain (see
// ValidBaseDomain); it is not trimmed, and an invalid value is an error
// rather than a silent fallback to the default.
func LoadBaseDomain(lookup func(string) (string, bool)) (base string, fromEnv bool, err error) {
	value, ok := lookup(EnvBaseDomain)
	if !ok {
		return DefaultBaseDomain, false, nil
	}

	if err := validateBaseDomain(value); err != nil {
		return "", false, fmt.Errorf("invalid %s: %w", EnvBaseDomain, err)
	}

	return value, true, nil
}

// ValidBaseDomain reports whether base is an acceptable base domain:
// lowercase ASCII DNS labels (a-z, 0-9, hyphen) separated by single dots,
// each 1-63 characters without a leading or trailing hyphen, at most
// MaxBaseDomainLen characters in total, not an IP address (the last label
// must contain a letter), and not under the reserved .invalid domain.
func ValidBaseDomain(base string) bool {
	return validateBaseDomain(base) == nil
}

func validateBaseDomain(base string) error {
	if base == "" {
		return errBaseEmpty
	}

	// Syntax: allowed characters only, and no empty label (leading,
	// trailing or doubled dot).
	for i := 0; i < len(base); i++ {
		c := base[i]
		if !isLowerAlnum(c) && c != '-' && c != '.' {
			return errBaseSyntax
		}
	}
	labels := strings.Split(base, ".")
	for _, label := range labels {
		if label == "" {
			return errBaseSyntax
		}
	}

	for _, label := range labels {
		if len(label) > maxLabelLen ||
			label[0] == '-' || label[len(label)-1] == '-' {
			return errBaseLabel
		}
	}

	if len(base) > MaxBaseDomainLen {
		return errBaseLength
	}

	last := labels[len(labels)-1]
	if _, err := netip.ParseAddr(base); err == nil || !containsLetter(last) {
		return errBaseIP
	}

	if last == reservedLabel {
		return errBaseReserved
	}

	return nil
}

// Hostname returns the routed hostname of application app under base.
// It does not validate either part; callers validate the application
// name and the base domain.
func Hostname(app, base string) string {
	return app + "." + base
}

// AppURL returns the URL an application is reached at through the proxy
// published on proxyPort: http://<app>.<base>, with ":<port>" unless the
// port is 80.
func AppURL(app, base string, proxyPort uint16) string {
	url := "http://" + Hostname(app, base)
	if proxyPort != 80 {
		url += ":" + strconv.Itoa(int(proxyPort))
	}
	return url
}

// LoadProxyAddr reads EnvProxyAddr through lookup (normally os.LookupEnv).
//
// An unset variable yields DefaultProxyAddr with fromEnv false. A set
// variable, even an empty one, must be host:port with host exactly
// 127.0.0.1, ::1 (bracketed) or localhost (ASCII case-insensitive), and a
// decimal port 1-65535 without leading zeros; it is not trimmed, and an
// invalid value is an error rather than a silent fallback. localhost is
// normalized to 127.0.0.1 and never resolved.
func LoadProxyAddr(lookup func(string) (string, bool)) (addr netip.AddrPort, fromEnv bool, err error) {
	value, ok := lookup(EnvProxyAddr)
	if !ok {
		return netip.MustParseAddrPort(DefaultProxyAddr), false, nil
	}

	addr, err = parseProxyAddr(value)
	if err != nil {
		return netip.AddrPort{}, false, fmt.Errorf("invalid %s: %w", EnvProxyAddr, err)
	}

	return addr, true, nil
}

func parseProxyAddr(value string) (netip.AddrPort, error) {
	host, port, err := net.SplitHostPort(value)
	if err != nil {
		// net's error text contains the value; do not wrap it.
		return netip.AddrPort{}, errProxyFormat
	}

	bracketed := strings.HasPrefix(value, "[")

	var ip netip.Addr
	switch asciiLower(host) {
	case "127.0.0.1", "localhost":
		if bracketed {
			return netip.AddrPort{}, errProxyHost
		}
		ip = netip.AddrFrom4([4]byte{127, 0, 0, 1})
	case "::1":
		if !bracketed {
			return netip.AddrPort{}, errProxyHost
		}
		ip = netip.IPv6Loopback()
	default:
		return netip.AddrPort{}, errProxyHost
	}

	if !isCanonicalPort(port) {
		return netip.AddrPort{}, errProxyPort
	}

	n, _ := strconv.Atoi(port) // isCanonicalPort guarantees 1-65535
	return netip.AddrPortFrom(ip, uint16(n)), nil
}

// isCanonicalPort accepts decimal ports 1-65535: ASCII digits only, no
// sign and no leading zero.
func isCanonicalPort(port string) bool {
	if port == "" || len(port) > 5 || port[0] == '0' {
		return false
	}

	for i := 0; i < len(port); i++ {
		if port[i] < '0' || port[i] > '9' {
			return false
		}
	}

	n, err := strconv.Atoi(port)
	return err == nil && n >= 1 && n <= 65535
}

func isLowerAlnum(c byte) bool {
	return ('a' <= c && c <= 'z') || ('0' <= c && c <= '9')
}

func containsLetter(s string) bool {
	for i := 0; i < len(s); i++ {
		if 'a' <= s[i] && s[i] <= 'z' {
			return true
		}
	}
	return false
}

// asciiLower lowercases ASCII letters only, so non-ASCII lookalikes never
// match.
func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if 'A' <= c && c <= 'Z' {
			b[i] = c + ('a' - 'A')
		}
	}
	return string(b)
}
