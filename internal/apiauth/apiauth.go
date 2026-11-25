// Package apiauth holds the shared rules for the Atlas Controller API
// token: how it is loaded from the environment, which values are valid,
// and how a Bearer credential is parsed from an Authorization header.
//
// It is used by both the Controller (cmd/controller) and the CLI
// (cmd/atlas) so that both sides agree on the token format. It depends
// only on the standard library and must not import other Atlas packages.
//
// No function in this package includes a token value, or any part of
// it, in a returned error.
package apiauth

import (
	"errors"
	"fmt"
)

// EnvToken is the environment variable that holds the API token for both
// the Controller and the CLI.
const EnvToken = "ATLAS_API_TOKEN"

// Token length bounds, in bytes.
const (
	MinTokenLen = 32
	MaxTokenLen = 512
)

// Validation errors. Their text never contains the token value.
var (
	ErrTokenLength  = errors.New("must be between 32 and 512 characters")
	ErrTokenCharset = errors.New("contains invalid characters (check for whitespace or CR)")
)

// ValidateToken reports whether s is an acceptable API token: 32 to 512
// bytes, all in the RFC 6750 b64token alphabet. The value is not trimmed,
// so stray whitespace or a trailing CR is an error rather than silently
// becoming part of a different token.
func ValidateToken(s string) error {
	if len(s) < MinTokenLen || len(s) > MaxTokenLen {
		return ErrTokenLength
	}

	if !isB64Token(s) {
		return ErrTokenCharset
	}

	return nil
}

// LoadToken reads EnvToken through lookup (normally os.LookupEnv).
//
// An unset variable reports no token: ("", false, nil). The CLI then
// sends no Authorization header; the Controller never gets here without
// a token, because loadAuthConfig in cmd/controller fails closed on an
// unset or empty ATLAS_API_TOKEN unless ATLAS_API_AUTH=disabled. A set
// variable, even an empty or whitespace-only one, must be a valid token;
// otherwise an error is returned so a typo cannot silently disable
// authentication.
func LoadToken(lookup func(string) (string, bool)) (token string, enabled bool, err error) {
	value, ok := lookup(EnvToken)
	if !ok {
		return "", false, nil
	}

	if err := ValidateToken(value); err != nil {
		return "", false, fmt.Errorf("invalid %s: %w", EnvToken, err)
	}

	return value, true, nil
}

// ParseBearer extracts the token from the values of the Authorization
// header. It accepts exactly one header value of the form
// "<scheme> <token>", where scheme is "Bearer" (ASCII case-insensitive),
// the separator is a single space, and token is a non-empty b64token of at
// most MaxTokenLen bytes. Anything else returns ok=false.
func ParseBearer(values []string) (token string, ok bool) {
	if len(values) != 1 {
		return "", false
	}

	const scheme = "bearer"

	v := values[0]
	if len(v) <= len(scheme)+1 || v[len(scheme)] != ' ' || !asciiEqualFold(v[:len(scheme)], scheme) {
		return "", false
	}

	token = v[len(scheme)+1:]
	if len(token) > MaxTokenLen || !isB64Token(token) {
		return "", false
	}

	return token, true
}

// isB64Token reports whether s matches the RFC 6750 b64token grammar:
// 1*( ALPHA / DIGIT / "-" / "." / "_" / "~" / "+" / "/" ) *"="
func isB64Token(s string) bool {
	end := len(s)
	for end > 0 && s[end-1] == '=' {
		end--
	}

	if end == 0 {
		return false
	}

	for i := 0; i < end; i++ {
		if !isB64TokenChar(s[i]) {
			return false
		}
	}

	return true
}

func isB64TokenChar(c byte) bool {
	switch {
	case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z', '0' <= c && c <= '9':
		return true
	}

	switch c {
	case '-', '.', '_', '~', '+', '/':
		return true
	}

	return false
}

// asciiEqualFold compares s with lower, which must be lowercase ASCII,
// ignoring ASCII case only. Unlike strings.EqualFold it never matches
// non-ASCII lookalikes (for example U+212A KELVIN SIGN for "k").
func asciiEqualFold(s, lower string) bool {
	if len(s) != len(lower) {
		return false
	}

	for i := 0; i < len(s); i++ {
		c := s[i]
		if 'A' <= c && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != lower[i] {
			return false
		}
	}

	return true
}
