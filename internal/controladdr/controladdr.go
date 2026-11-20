// Package controladdr holds the shared rules for where the Atlas
// Controller listens and where the CLI reaches it: the environment
// variables, their defaults, and which values are valid.
//
// It is used by both the Controller (cmd/controller) and the CLI
// (cmd/atlas). It depends only on the standard library and must not
// import other Atlas packages.
//
// Both addresses are loopback-only. Remote management is done through an
// SSH tunnel (see docs/security.md), never by binding or dialing a
// non-loopback address.
//
// No function in this package includes the configured value in a
// returned error: a controller URL may carry credentials.
package controladdr

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
)

// Environment variables.
const (
	// EnvAddr is the Controller's listen address (host:port).
	EnvAddr = "ATLAS_CONTROLLER_ADDR"
	// EnvURL is the Controller base URL the CLI connects to.
	EnvURL = "ATLAS_CONTROLLER_URL"
)

// Defaults used when the corresponding variable is unset.
const (
	DefaultAddr = "127.0.0.1:9000"
	DefaultURL  = "http://127.0.0.1:9000"
)

// Validation errors. Their text never contains the configured value.
var (
	errAddrFormat = errors.New("must be host:port, for example 127.0.0.1:9000 or [::1]:9000")
	errAddrHost   = errors.New("host must be 127.0.0.1, ::1 or localhost; remote management is not supported, use an SSH tunnel (see docs/security.md)")
	errPort       = errors.New("port must be 1-65535")

	errURLFormat   = errors.New("must be http://host:port")
	errURLHTTPS    = errors.New("https is not supported; the controller serves plain HTTP on loopback")
	errURLParts    = errors.New("must not contain credentials, path, query or fragment")
	errURLHost     = errors.New("host must be 127.0.0.1, [::1] or localhost; for a remote controller use an SSH tunnel")
	errURLPortNeed = errors.New("port is required")
)

// IsLoopbackName reports whether host, given without brackets or port, is
// exactly 127.0.0.1, ::1 or localhost (ASCII case-insensitive). IP parsing
// is deliberately avoided so alternate spellings (127.1, other 127/8
// addresses, ::ffff:127.0.0.1, zone identifiers, "localhost.") are
// rejected.
func IsLoopbackName(host string) bool {
	switch asciiLower(host) {
	case "127.0.0.1", "::1", "localhost":
		return true
	default:
		return false
	}
}

// LoadListenAddr reads EnvAddr through lookup (normally os.LookupEnv).
//
// An unset variable yields DefaultAddr with fromEnv false. A set variable,
// even an empty or whitespace-only one, must be a valid loopback host:port;
// it is not trimmed, and an invalid value is an error rather than a silent
// fallback to the default. localhost is normalized to 127.0.0.1 so the
// Controller binds one well-defined address. The result is in
// net.JoinHostPort form, for example "127.0.0.1:9000" or "[::1]:9000".
func LoadListenAddr(lookup func(string) (string, bool)) (addr string, fromEnv bool, err error) {
	value, ok := lookup(EnvAddr)
	if !ok {
		return DefaultAddr, false, nil
	}

	addr, err = parseListenAddr(value)
	if err != nil {
		return "", false, fmt.Errorf("invalid %s: %w", EnvAddr, err)
	}

	return addr, true, nil
}

func parseListenAddr(value string) (string, error) {
	host, port, err := net.SplitHostPort(value)
	if err != nil {
		// net's error text contains the value; do not wrap it.
		return "", errAddrFormat
	}

	if !IsLoopbackName(host) || isBracketed(value) != (host == "::1") {
		return "", errAddrHost
	}

	if !isCanonicalPort(port) {
		return "", errPort
	}

	host = asciiLower(host)
	if host == "localhost" {
		host = "127.0.0.1"
	}

	return net.JoinHostPort(host, port), nil
}

// LoadControllerURL reads EnvURL through lookup (normally os.LookupEnv).
//
// An unset variable yields DefaultURL. A set variable, even an empty one,
// must be http://host:port with host 127.0.0.1, [::1] or localhost, an
// explicit port and nothing else (no credentials, path other than "/",
// query or fragment); an invalid value is an error rather than a silent
// fallback. The result is normalized to "http://" + host:port with a
// lowercase host, localhost replaced by 127.0.0.1 and no trailing slash.
func LoadControllerURL(lookup func(string) (string, bool)) (string, error) {
	value, ok := lookup(EnvURL)
	if !ok {
		return DefaultURL, nil
	}

	normalized, err := parseControllerURL(value)
	if err != nil {
		return "", fmt.Errorf("invalid %s: %w", EnvURL, err)
	}

	return normalized, nil
}

func parseControllerURL(value string) (string, error) {
	u, err := url.Parse(value)
	if err != nil {
		// url's error text contains the value; do not wrap it.
		return "", errURLFormat
	}

	switch u.Scheme { // url.Parse lowercases the scheme.
	case "http":
	case "https":
		return "", errURLHTTPS
	default:
		return "", errURLFormat
	}

	if u.Opaque != "" {
		return "", errURLFormat
	}

	if u.User != nil ||
		(u.Path != "" && u.Path != "/") || u.RawPath != "" ||
		u.RawQuery != "" || u.ForceQuery ||
		u.Fragment != "" || strings.ContainsRune(value, '#') {
		return "", errURLParts
	}

	host := u.Hostname()
	if !IsLoopbackName(host) || isBracketed(u.Host) != (host == "::1") {
		return "", errURLHost
	}

	port := u.Port()
	if port == "" {
		return "", errURLPortNeed
	}
	if !isCanonicalPort(port) {
		return "", errPort
	}

	// Normalize localhost to 127.0.0.1, as the listen side does, so the
	// CLI never asks the resolver where "localhost" is and the token
	// cannot follow a hostile hosts or DNS answer.
	host = asciiLower(host)
	if host == "localhost" {
		host = "127.0.0.1"
	}

	return "http://" + net.JoinHostPort(host, port), nil
}

// IsLoopbackIP reports whether host is exactly the literal 127.0.0.1 or
// ::1 (without brackets). Unlike IsLoopbackName it does not accept the
// name localhost, so a check based on it never depends on name
// resolution.
func IsLoopbackIP(host string) bool {
	return host == "127.0.0.1" || host == "::1"
}

// ValidListenAddr reports whether addr is a listen address in the exact
// normalized form LoadListenAddr returns.
func ValidListenAddr(addr string) bool {
	normalized, err := parseListenAddr(addr)
	return err == nil && normalized == addr
}

func isBracketed(s string) bool {
	return strings.HasPrefix(s, "[")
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

// asciiLower lowercases ASCII letters only, so non-ASCII lookalikes (for
// example U+017F LATIN SMALL LETTER LONG S for "s") never match.
func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if 'A' <= c && c <= 'Z' {
			b[i] = c + ('a' - 'A')
		}
	}
	return string(b)
}
