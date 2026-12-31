package main

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
)

// countingReader records how many bytes were pulled from a source before
// the decoder gave up.
type countingReader struct {
	r io.Reader
	n int
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += n
	return n, err
}

func progressLineOfSize(t *testing.T, size int) string {
	t.Helper()
	prefix := `{"type":"progress","stage":"image","message":"`
	suffix := `"}` + "\n"
	pad := size - len(prefix) - len(suffix)
	if pad < 0 {
		t.Fatalf("requested line size %d is smaller than envelope %d", size, len(prefix)+len(suffix))
	}
	line := prefix + strings.Repeat("a", pad) + suffix
	if len(line) != size {
		t.Fatalf("built line of %d bytes, want %d", len(line), size)
	}
	return line
}

func TestReadDeploymentStreamEventSizeCap(t *testing.T) {
	payload := []byte(`{"name":"demo"}`)
	oversized := progressLineOfSize(t, maxStreamEventSize+1)
	atCap := progressLineOfSize(t, maxStreamEventSize)
	successLine := `{"type":"success","message":"Application deployed","container_id":"abc123"}` + "\n"

	t.Run("oversized event with newline fails clearly", func(t *testing.T) {
		var out bytes.Buffer
		err := readDeploymentStream(&out, strings.NewReader(oversized+successLine), payload, defaultReach)
		if !errors.Is(err, errStreamEventTooLarge) {
			t.Fatalf("error = %v, want errStreamEventTooLarge", err)
		}
		for _, want := range []string{"read deployment progress", "exceeds maximum size"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("error %q does not contain %q", err, want)
			}
		}
		if strings.Contains(out.String(), "Application deployed successfully!") {
			t.Errorf("oversized event did not stop the stream: %q", out.String())
		}
	})

	t.Run("unterminated oversized event stops reading early", func(t *testing.T) {
		src := &countingReader{r: strings.NewReader(strings.Repeat("b", 16*maxStreamEventSize))}
		err := readDeploymentStream(&bytes.Buffer{}, src, payload, defaultReach)
		if !errors.Is(err, errStreamEventTooLarge) {
			t.Fatalf("error = %v, want errStreamEventTooLarge", err)
		}
		if src.n > 4*maxStreamEventSize {
			t.Errorf("read %d bytes before failing, want under %d", src.n, 4*maxStreamEventSize)
		}
	})

	t.Run("event at exact size cap succeeds", func(t *testing.T) {
		var out bytes.Buffer
		if err := readDeploymentStream(&out, strings.NewReader(atCap+successLine), payload, defaultReach); err != nil {
			t.Fatalf("unexpected error for at-cap event: %v", err)
		}
		if !strings.Contains(out.String(), "Application deployed successfully!") {
			t.Errorf("output missing success summary (output length %d)", out.Len())
		}
	})

	t.Run("blank lines and final line without newline still work", func(t *testing.T) {
		stream := "\n  \n" + `{"type":"progress","stage":"image","message":"Image ready"}` + "\n\n" +
			`{"type":"success","message":"Application deployed","container_id":"abc123"}`
		var out bytes.Buffer
		if err := readDeploymentStream(&out, strings.NewReader(stream), payload, defaultReach); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		want := "[IMAGE] Image ready\n" +
			"\n" +
			"Application deployed successfully!\n" +
			"Name:         demo\n" +
			"Status:       deployed\n" +
			"Container ID: abc123\n" +
			"URL:          http://demo.localhost:8080\n"
		if out.String() != want {
			t.Errorf("output:\n got %q\nwant %q", out.String(), want)
		}
	})
}

func TestReadRedeployStreamEventSizeCap(t *testing.T) {
	payload := []byte(`{"name":"demo"}`)
	oversized := progressLineOfSize(t, maxStreamEventSize+1)
	atCap := progressLineOfSize(t, maxStreamEventSize)
	successLine := `{"type":"success","stage":"redeploy","container_id":"` + cliNewID + `"}` + "\n"

	t.Run("oversized event fails with exit code 2 and manual hint", func(t *testing.T) {
		var out bytes.Buffer
		err := readRedeployStream(&out, strings.NewReader(oversized+successLine), payload, defaultReach)
		if !errors.Is(err, errStreamEventTooLarge) {
			t.Fatalf("error = %v, want errStreamEventTooLarge", err)
		}
		if got := exitCode(err); got != exitManualAction {
			t.Errorf("exit code = %d, want %d", got, exitManualAction)
		}
		for _, want := range []string{"read redeploy progress", "exceeds maximum size", "check: atlas apps list"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("error %q does not contain %q", err, want)
			}
		}
		if strings.Contains(out.String(), "Application redeployed successfully!") {
			t.Errorf("oversized event did not stop the redeploy stream: %q", out.String())
		}
	})

	t.Run("unterminated oversized event fails with exit code 2", func(t *testing.T) {
		err := readRedeployStream(&bytes.Buffer{},
			strings.NewReader(`{"type":"progress","message":"`+strings.Repeat("c", maxStreamEventSize+1)),
			payload, defaultReach)
		if !errors.Is(err, errStreamEventTooLarge) {
			t.Fatalf("error = %v, want errStreamEventTooLarge", err)
		}
		if got := exitCode(err); got != exitManualAction {
			t.Errorf("exit code = %d, want %d", got, exitManualAction)
		}
	})

	t.Run("event at exact size cap succeeds", func(t *testing.T) {
		var out bytes.Buffer
		if err := readRedeployStream(&out, strings.NewReader(atCap+successLine), payload, defaultReach); err != nil {
			t.Fatalf("unexpected error for at-cap event: %v", err)
		}
		if !strings.Contains(out.String(), "Application redeployed successfully!") {
			t.Errorf("output missing success summary (output length %d)", out.Len())
		}
	})
}
