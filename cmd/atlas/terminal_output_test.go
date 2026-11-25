package main

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/rizkyagungnurbaskoro/atlas/internal/apiauth"
	"github.com/rizkyagungnurbaskoro/atlas/internal/controladdr"
)

// Text from the Controller must never reach the terminal raw (docs/cli.md,
// Exit codes and errors): list and inspect fields and the logs header are
// escaped. Log content is the application's own output and is passed
// through unchanged by design. These tests use t.Setenv and replace
// os.Stdout, so they must not call t.Parallel.

const controllerHostileText = "evil\x1b[2J\x0dforged\x0aline\x07"

// runAgainst serves body as JSON on every path, points the CLI at it and
// returns what run wrote to stdout.
func runAgainst(t *testing.T, body string, run func() error) string {
	t.Helper()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(server.Close)

	t.Setenv(controladdr.EnvURL, server.URL)
	t.Setenv(apiauth.EnvToken, "")
	if err := os.Unsetenv(apiauth.EnvToken); err != nil {
		t.Fatal(err)
	}

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout := os.Stdout
	os.Stdout = w
	defer func() { os.Stdout = stdout }()

	done := make(chan []byte)
	go func() {
		data, _ := io.ReadAll(r)
		done <- data
	}()

	runErr := run()
	w.Close()
	out := <-done
	r.Close()

	if runErr != nil {
		t.Fatalf("command error = %v", runErr)
	}
	return string(out)
}

// jsonString encodes s as a JSON string literal.
func jsonString(s string) string {
	var b bytes.Buffer
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"' || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r < 0x20:
			b.WriteString(`\u00`)
			b.WriteByte("0123456789abcdef"[r>>4])
			b.WriteByte("0123456789abcdef"[r&0xf])
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

func assertNoRawControl(t *testing.T, out string, allowNewlines bool) {
	t.Helper()
	for _, r := range out {
		if r == '\n' && allowNewlines {
			continue
		}
		if r < 0x20 && r != '\n' || r == 0x7f {
			t.Fatalf("output contains raw control character %q:\n%q", r, out)
		}
	}
	if strings.Contains(out, "\nforged") || strings.Contains(out, "\nline") {
		t.Fatalf("output contains a forged line:\n%q", out)
	}
}

func TestListAppsEscapesControllerText(t *testing.T) {
	h := jsonString(controllerHostileText)
	body := `[{"id":"abc","name":` + jsonString("/web"+controllerHostileText) + `,"image":` + h + `,"state":` + h + `,"status":` + h + `}]`

	out := runAgainst(t, body, listApps)

	assertNoRawControl(t, out, true)
	if !strings.Contains(out, `evil\x1b[2J\x0dforged\x0aline\x07`) {
		t.Errorf("output lacks the escaped text:\n%s", out)
	}
	if lines := strings.Count(out, "\n"); lines != 2 {
		t.Errorf("output has %d lines, want header and one row:\n%q", lines, out)
	}
}

func TestInspectAppEscapesControllerText(t *testing.T) {
	h := jsonString(controllerHostileText)
	body := `{"id":` + h + `,"name":` + jsonString("/web"+controllerHostileText) + `,"image":` + h + `,"state":` + h + `,"running":true}`

	out := runAgainst(t, body, func() error { return inspectApp("web") })

	assertNoRawControl(t, out, true)
	for _, label := range []string{"ID:", "Name:", "Image:", "State:"} {
		if !strings.Contains(out, label) {
			t.Errorf("output lacks %s:\n%s", label, out)
		}
	}
	if strings.Count(out, `\x1b`) != 4 {
		t.Errorf("want the four text fields escaped:\n%s", out)
	}
}

// TestGetAppLogsEscapesHeaderButNotContent: the app reference in the
// header is escaped; the log content is written exactly as received.
func TestGetAppLogsEscapesHeaderButNotContent(t *testing.T) {
	content := "line one\n\x1b[32mcolored line\x1b[0m\n"
	body := `{"app":` + jsonString("web"+controllerHostileText) + `,"logs":` + jsonString(content) + `}`

	out := runAgainst(t, body, func() error { return getAppLogs("web") })

	header, rest, ok := strings.Cut(out, "\n")
	if !ok {
		t.Fatalf("output = %q, want a header line", out)
	}
	assertNoRawControl(t, header, false)
	if header != `Logs for web`+`evil\x1b[2J\x0dforged\x0aline\x07` {
		t.Errorf("header = %q", header)
	}
	if want := "-------------------\n" + content; rest != want {
		t.Errorf("log content = %q, want it unchanged %q", rest, want)
	}
}
