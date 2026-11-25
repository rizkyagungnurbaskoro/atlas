package main

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/rizkyagungnurbaskoro/atlas/internal/apiauth"
)

// These tests use t.Setenv and must not call t.Parallel.

// TestCLIDoesNotFollowRedirects checks that no CLI request follows a
// redirect from the Controller, so the Authorization header is never
// resent, and that the redirect is reported as a failure.
func TestCLIDoesNotFollowRedirects(t *testing.T) {
	t.Setenv(apiauth.EnvToken, randomCLIToken(t))

	for _, tc := range cliCalls(t) {
		for _, status := range []int{http.StatusFound, http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
			t.Run(fmt.Sprintf("%s/%d", tc.name, status), func(t *testing.T) {
				var followed atomic.Int32
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path == "/elsewhere" {
						followed.Add(1)
						w.Header().Set("Content-Type", "application/json")
						fmt.Fprint(w, `{"status":"success","container_id":"0123456789ab"}`)
						return
					}
					http.Redirect(w, r, "/elsewhere", status)
				}))
				t.Cleanup(srv.Close)

				if err := tc.call(srv.URL); err == nil {
					t.Errorf("redirect was reported as success")
				}
				if n := followed.Load(); n != 0 {
					t.Errorf("redirect followed %d times, want never", n)
				}
			})
		}
	}
}

func TestTerminalSafe(t *testing.T) {
	tests := []struct {
		in, want string
	}{
		{"plain text", "plain text"},
		{"", ""},
		{"Layer abc: Pulling fs layer", "Layer abc: Pulling fs layer"},
		{"unicode ✓ ünïcödé", "unicode ✓ ünïcödé"},
		{"line\nforged", `line\x0aforged`},
		{"cr\roverwrite", `cr\x0doverwrite`},
		{"\x1b[2Jclear", `\x1b[2Jclear`},
		{"tab\there", `tab\x09here`},
		{"del\x7f", `del\x7f`},
		{"c1\u009b31m", `c1\u009b31m`},
		{"nul\x00", `nul\x00`},
	}
	for _, tt := range tests {
		if got := terminalSafe(tt.in); got != tt.want {
			t.Errorf("terminalSafe(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

// hostileText is server-provided text that would clear the screen and
// forge an output line if printed raw.
const hostileText = `evil\u001b[2J\nError: forged\r`

func assertNoControl(t *testing.T, what, s string) {
	t.Helper()
	if strings.ContainsAny(s, "\x1b\r") || strings.Contains(s, "\nError: forged") {
		t.Errorf("%s contains raw control characters: %q", what, s)
	}
	if !strings.Contains(s, `\x1b[2J`) {
		t.Errorf("%s = %q, want the escaped sequence", what, s)
	}
}

func TestReadDeploymentStreamEscapesControlCharacters(t *testing.T) {
	payload := []byte(`{"name":"demo"}`)

	t.Run("progress and success", func(t *testing.T) {
		stream := `{"type":"progress","stage":"image` + hostileText + `","message":"` + hostileText + `"}
{"type":"success","message":"ok","container_id":"abc` + hostileText + `"}
`
		var out bytes.Buffer
		if err := readDeploymentStream(&out, strings.NewReader(stream), payload, defaultReach); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		assertNoControl(t, "output", out.String())
	})

	t.Run("error", func(t *testing.T) {
		stream := `{"type":"error","message":"` + hostileText + `"}` + "\n"
		err := readDeploymentStream(io.Discard, strings.NewReader(stream), payload, defaultReach)
		if err == nil {
			t.Fatal("error event returned nil")
		}
		assertNoControl(t, "error", err.Error())
	})
}

func TestReadRedeployStreamEscapesControlCharacters(t *testing.T) {
	payload := []byte(`{"name":"demo"}`)
	stream := `{"type":"progress","stage":"redeploy","message":"` + hostileText + `"}
{"type":"error","stage":"rollback","message":"` + hostileText + `","rollback":"restored"}
`
	var out bytes.Buffer
	err := readRedeployStream(&out, strings.NewReader(stream), payload, defaultReach)
	if err == nil {
		t.Fatal("error event returned nil")
	}
	assertNoControl(t, "output", out.String())
	assertNoControl(t, "error", err.Error())
}

func TestAppActionEscapesControlCharacters(t *testing.T) {
	unsetToken(t)

	t.Run("success status", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"status":"`+hostileText+`","container_id":"demo"}`)
		}))
		t.Cleanup(srv.Close)

		var out bytes.Buffer
		if err := appActionTo(&out, srv.URL, "demo", "stop"); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		assertNoControl(t, "output", out.String())
	})

	t.Run("error body", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/plain")
			w.WriteHeader(http.StatusInternalServerError)
			fmt.Fprint(w, "boom\x1b[2J\nError: forged\r")
		}))
		t.Cleanup(srv.Close)

		err := appActionTo(io.Discard, srv.URL, "demo", "stop")
		if err == nil {
			t.Fatal("500 returned nil")
		}
		assertNoControl(t, "error", err.Error())
	})
}
