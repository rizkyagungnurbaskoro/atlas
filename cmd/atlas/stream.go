package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/rizkyagungnurbaskoro/atlas/internal/appaddr"
)

// maxStreamEventSize is the largest NDJSON event line (including its
// newline) the CLI reads from the controller. Controller events carry
// short status strings; 1 MiB matches the deploy spec body limit and
// stops a hostile listener from making the CLI buffer an unbounded event.
const maxStreamEventSize = 1 << 20

// errStreamEventTooLarge reports an NDJSON event line over
// maxStreamEventSize.
var errStreamEventTooLarge = fmt.Errorf("NDJSON event exceeds maximum size of %d bytes", maxStreamEventSize)

// ndjsonEventDecoder decodes newline-delimited JSON objects one line at a
// time with a per-event size cap. Blank lines are skipped and a final
// line without a newline is decoded, matching json.Decoder on NDJSON
// while bounding memory per event.
type ndjsonEventDecoder struct {
	r *bufio.Reader
}

func newNDJSONEventDecoder(r io.Reader) *ndjsonEventDecoder {
	return &ndjsonEventDecoder{r: bufio.NewReader(r)}
}

// decode reads the next non-blank event line into v, or returns io.EOF
// when the stream ends cleanly.
func (d *ndjsonEventDecoder) decode(v any) error {
	for {
		line, err := d.readLine()
		if err != nil {
			return err
		}
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		return json.Unmarshal(line, v)
	}
}

func (d *ndjsonEventDecoder) readLine() ([]byte, error) {
	var line []byte
	for {
		chunk, err := d.r.ReadSlice('\n')
		if len(line)+len(chunk) > maxStreamEventSize {
			return nil, errStreamEventTooLarge
		}
		line = append(line, chunk...)

		switch err {
		case nil:
			return line, nil
		case bufio.ErrBufferFull:
			continue
		case io.EOF:
			if len(line) > 0 {
				return line, nil
			}
			return nil, io.EOF
		default:
			return nil, err
		}
	}
}

// readDeploymentStream processes deployment events
// until success, failure, or unexpected stream termination, writing
// progress and the result to w. On success it prints the URL the
// application is reached at under reach.
func readDeploymentStream(w io.Writer, r io.Reader, payload []byte, reach reachability) error {
	decoder := newNDJSONEventDecoder(r)

	for {
		var event struct {
			Type        string `json:"type"`
			Stage       string `json:"stage"`
			Message     string `json:"message"`
			ContainerID string `json:"container_id"`
			// Readiness fields are absent from controllers before M8.
			Readiness       string `json:"readiness"`
			ReadinessReason string `json:"readiness_reason"`
		}

		if err := decoder.decode(&event); err != nil {
			if err == io.EOF {
				return fmt.Errorf(
					"deployment stream ended without a final result",
				)
			}

			return fmt.Errorf(
				"read deployment progress: %w",
				err,
			)
		}

		switch event.Type {
		case "progress":
			stage := strings.ToUpper(event.Stage)

			if stage == "" {
				stage = "DEPLOYMENT"
			}

			fmt.Fprintf(w, "[%s] %s\n", terminalSafe(stage), terminalSafe(event.Message))

		case "error":
			return fmt.Errorf(
				"deployment failed: %s",
				terminalSafe(event.Message),
			)

		case "success":
			if event.ContainerID == "" {
				return fmt.Errorf(
					"deployment succeeded but container ID is missing",
				)
			}

			var submitted struct {
				Name string `json:"name"`
			}

			if err := json.Unmarshal(payload, &submitted); err != nil {
				return fmt.Errorf(
					"decode submitted application name: %w",
					err,
				)
			}

			fmt.Fprintln(w)
			fmt.Fprintln(w, "Application deployed successfully!")
			fmt.Fprintf(w, "Name:         %s\n", submitted.Name)
			fmt.Fprintln(w, "Status:       deployed")
			readiness := readinessToken(event.Readiness)
			if readiness != "" {
				fmt.Fprintf(w, "Readiness:    %s\n", readiness)
			}
			fmt.Fprintf(w, "Container ID: %s\n", terminalSafe(event.ContainerID))
			fmt.Fprintf(w, "URL:          %s\n", appaddr.AppURL(submitted.Name, reach.baseDomain, reach.proxyPort))
			printReadinessWarning(w, submitted.Name, readiness, readinessToken(event.ReadinessReason))

			return nil

		default:
			return fmt.Errorf(
				"unknown deployment event type: %q",
				event.Type,
			)
		}
	}
}

// maxReadinessTokenLength bounds readiness values printed from the
// controller.
const maxReadinessTokenLength = 32

// readinessToken returns s when it is a plain readiness token (lowercase
// letters, digits and underscores), otherwise "". Anything else from the
// controller is not printed.
func readinessToken(s string) string {
	if s == "" || len(s) > maxReadinessTokenLength {
		return ""
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z') && !(r >= '0' && r <= '9') && r != '_' {
			return ""
		}
	}
	return s
}

// printReadinessWarning prints a warning for a not_ready or unknown
// readiness result. It prints nothing when the application is ready or
// the controller did not report readiness.
func printReadinessWarning(w io.Writer, name, readiness, reason string) {
	var subject string
	switch readiness {
	case "not_ready":
		subject = "application is not ready"
	case "unknown":
		subject = "application readiness is unknown"
	default:
		return
	}

	if reason != "" {
		subject += " (" + reason + ")"
	}

	fmt.Fprintf(w, "Warning: %s; check: atlas apps logs %s\n", subject, name)
}
