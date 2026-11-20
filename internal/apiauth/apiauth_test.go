package apiauth

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"strings"
	"testing"
)

// randomToken returns a fresh 64-character hex token. Tests never embed
// real-looking secrets.
func randomToken(t *testing.T) string {
	t.Helper()
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		t.Fatalf("generate token: %v", err)
	}
	return hex.EncodeToString(b)
}

// assertErrorOmits fails if err's text contains input. Inputs shorter than
// four bytes are skipped because they would match ordinary words.
func assertErrorOmits(t *testing.T, err error, input string) {
	t.Helper()
	if err == nil || len(input) < 4 {
		return
	}
	if strings.Contains(err.Error(), input) {
		t.Errorf("error %q contains the token value", err)
	}
}

func TestValidateToken(t *testing.T) {
	a := func(n int) string { return strings.Repeat("a", n) }

	tests := []struct {
		name    string
		token   string
		wantErr error
	}{
		{"min length 32", a(32), nil},
		{"max length 512", a(512), nil},
		{"hex 64", strings.Repeat("0f", 32), nil},
		{"full charset", "AZaz09-._~+/" + a(20), nil},
		{"trailing padding", a(30) + "==", nil},
		{"only padding after one char", "a" + strings.Repeat("=", 31), nil},

		{"empty", "", ErrTokenLength},
		{"length 31", a(31), ErrTokenLength},
		{"length 513", a(513), ErrTokenLength},
		{"whitespace only", strings.Repeat(" ", 40), ErrTokenCharset},
		{"all padding", strings.Repeat("=", 40), ErrTokenCharset},
		{"leading space", " " + a(40), ErrTokenCharset},
		{"trailing space", a(40) + " ", ErrTokenCharset},
		{"inner space", a(20) + " " + a(20), ErrTokenCharset},
		{"trailing CR", a(40) + "\r", ErrTokenCharset},
		{"trailing LF", a(40) + "\n", ErrTokenCharset},
		{"CRLF", a(40) + "\r\n", ErrTokenCharset},
		{"tab", a(20) + "\t" + a(20), ErrTokenCharset},
		{"NUL", a(20) + "\x00" + a(20), ErrTokenCharset},
		{"non-ASCII", a(20) + "é" + a(20), ErrTokenCharset},
		{"equals in middle", a(20) + "=" + a(20), ErrTokenCharset},
		{"leading equals", "=" + a(40), ErrTokenCharset},
		{"comma", a(20) + "," + a(20), ErrTokenCharset},
		{"quote", a(20) + `"` + a(20), ErrTokenCharset},
		{"colon", a(20) + ":" + a(20), ErrTokenCharset},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateToken(tt.token)
			if !errors.Is(err, tt.wantErr) || (tt.wantErr == nil && err != nil) {
				t.Fatalf("ValidateToken() error = %v, want %v", err, tt.wantErr)
			}
			assertErrorOmits(t, err, tt.token)
			assertErrorOmits(t, err, strings.TrimSpace(tt.token))
		})
	}
}

func TestLoadToken(t *testing.T) {
	valid := randomToken(t)

	tests := []struct {
		name        string
		value       string
		set         bool
		wantToken   string
		wantEnabled bool
		wantErr     error
	}{
		{name: "unset disables", set: false},
		{name: "valid enables", value: valid, set: true, wantToken: valid, wantEnabled: true},
		{name: "empty is an error", value: "", set: true, wantErr: ErrTokenLength},
		{name: "whitespace only is an error", value: strings.Repeat(" ", 40), set: true, wantErr: ErrTokenCharset},
		{name: "short is an error", value: valid[:31], set: true, wantErr: ErrTokenLength},
		{name: "trailing newline is an error", value: valid + "\n", set: true, wantErr: ErrTokenCharset},
		{name: "trailing CR is an error", value: valid + "\r", set: true, wantErr: ErrTokenCharset},
		{name: "surrounding spaces not trimmed", value: " " + valid + " ", set: true, wantErr: ErrTokenCharset},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var asked []string
			lookup := func(key string) (string, bool) {
				asked = append(asked, key)
				return tt.value, tt.set
			}

			token, enabled, err := LoadToken(lookup)

			if len(asked) != 1 || asked[0] != EnvToken {
				t.Errorf("lookup keys = %v, want [%s]", asked, EnvToken)
			}
			if !errors.Is(err, tt.wantErr) || (tt.wantErr == nil && err != nil) {
				t.Fatalf("LoadToken() error = %v, want %v", err, tt.wantErr)
			}
			if token != tt.wantToken || enabled != tt.wantEnabled {
				t.Errorf("LoadToken() = (%q, %v), want (%q, %v)", token, enabled, tt.wantToken, tt.wantEnabled)
			}
			if err != nil {
				if !strings.Contains(err.Error(), EnvToken) {
					t.Errorf("error %q does not name %s", err, EnvToken)
				}
				assertErrorOmits(t, err, tt.value)
				assertErrorOmits(t, err, strings.TrimSpace(tt.value))
			}
		})
	}
}

func TestParseBearer(t *testing.T) {
	tok := randomToken(t)

	tests := []struct {
		name   string
		values []string
		want   string // "" means ok=false
	}{
		{"canonical", []string{"Bearer " + tok}, tok},
		{"lowercase scheme", []string{"bearer " + tok}, tok},
		{"uppercase scheme", []string{"BEARER " + tok}, tok},
		{"mixed case scheme", []string{"bEaReR " + tok}, tok},
		{"short token accepted by parser", []string{"Bearer x"}, "x"},
		{"padded token", []string{"Bearer abc=="}, "abc=="},
		{"max length token", []string{"Bearer " + strings.Repeat("a", MaxTokenLen)}, strings.Repeat("a", MaxTokenLen)},

		{"no header", nil, ""},
		{"empty slice", []string{}, ""},
		{"empty value", []string{""}, ""},
		{"two headers", []string{"Bearer " + tok, "Bearer " + tok}, ""},
		{"comma joined", []string{"Bearer " + tok + ", Bearer " + tok}, ""},
		{"comma joined no space", []string{"Bearer " + tok + ",Bearer " + tok}, ""},
		{"scheme only", []string{"Bearer"}, ""},
		{"scheme and space", []string{"Bearer "}, ""},
		{"double space", []string{"Bearer  " + tok}, ""},
		{"tab separator", []string{"Bearer\t" + tok}, ""},
		{"no separator", []string{"Bearer" + tok}, ""},
		{"leading space", []string{" Bearer " + tok}, ""},
		{"trailing space", []string{"Bearer " + tok + " "}, ""},
		{"trailing tab", []string{"Bearer " + tok + "\t"}, ""},
		{"trailing CR", []string{"Bearer " + tok + "\r"}, ""},
		{"trailing LF", []string{"Bearer " + tok + "\n"}, ""},
		{"basic scheme", []string{"Basic " + tok}, ""},
		{"token scheme", []string{"Token " + tok}, ""},
		{"bearer prefix scheme", []string{"Bearerx " + tok}, ""},
		{"non-ASCII scheme", []string{"Bеarer " + tok}, ""}, // Cyrillic е
		{"non-ASCII token", []string{"Bearer " + tok[:10] + "ü" + tok[10:]}, ""},
		{"equals in middle", []string{"Bearer " + tok[:10] + "=" + tok[10:]}, ""},
		{"only padding", []string{"Bearer ===="}, ""},
		{"over long token", []string{"Bearer " + strings.Repeat("a", MaxTokenLen+1)}, ""},
		{"quoted token", []string{`Bearer "` + tok + `"`}, ""},
		{"auth-param form", []string{"Bearer token=" + tok}, ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := ParseBearer(tt.values)
			if wantOK := tt.want != ""; ok != wantOK || got != tt.want {
				t.Fatalf("ParseBearer() = (%q, %v), want (%q, %v)", got, ok, tt.want, wantOK)
			}
		})
	}
}
