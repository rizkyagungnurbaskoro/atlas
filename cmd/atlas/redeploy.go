package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/rizkyagungnurbaskoro/atlas/internal/appaddr"
)

// Redeploy and rollback (docs/adr/0009-redeploy-rollback.md).

// redeployTimeout bounds a streaming redeploy: the controller's 5 minute
// forward path and readiness gate, then a commit or rollback (each up to
// 60s), an informational readiness check after a rollback (15s), and a
// proxy sync (10s lock wait plus up to two 60s attempts), with margin.
const redeployTimeout = 10 * time.Minute

// exitManualAction is the exit code when a redeploy failed and the
// previous version was not restored, so manual action is needed.
const exitManualAction = 2

// exitCodeError carries a process exit code other than 1.
type exitCodeError struct {
	code int
	err  error
}

func (e *exitCodeError) Error() string { return e.err.Error() }
func (e *exitCodeError) Unwrap() error { return e.err }

// exitCode returns the process exit code for err: the code of an
// exitCodeError, otherwise 1.
func exitCode(err error) int {
	var coded *exitCodeError
	if errors.As(err, &coded) {
		return coded.code
	}
	return 1
}

// containerIDPattern matches container IDs the CLI prints.
var containerIDPattern = regexp.MustCompile(`^[0-9a-f]{12,64}$`)

// containerIDToken returns id when it is a plain hex container ID,
// otherwise "".
func containerIDToken(id string) string {
	if containerIDPattern.MatchString(id) {
		return id
	}
	return ""
}

// isJSONResponse reports whether resp declares a JSON body. Controllers
// answer every API error with JSON; a plain 404 comes from a controller
// that does not have the route.
func isJSONResponse(resp *http.Response) bool {
	mediaType, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	return err == nil && mediaType == "application/json"
}

func redeployApp(filePath string) error {
	baseURL, err := controllerBaseURL()
	if err != nil {
		return err
	}

	return redeployAppAt(os.Stdout, baseURL, filePath)
}

func redeployAppAt(w io.Writer, baseURL, filePath string) error {
	reach, err := loadReachability(os.LookupEnv)
	if err != nil {
		return err
	}

	payload, err := readDeploymentFile(filePath)
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), redeployTimeout)
	defer cancel()

	req, err := newControllerRequest(ctx, http.MethodPost, baseURL+"/redeploy/stream", bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("create redeploy request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/x-ndjson")

	client := newControllerClient(redeployTimeout)

	fmt.Fprintln(w, "Sending redeploy request to Atlas Controller...")
	fmt.Fprintln(w, "Waiting for redeploy to complete...")

	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("connect to Atlas Controller: %w", err)
	}
	defer resp.Body.Close()

	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		return fmt.Errorf("redeploy failed (HTTP %d): %s", resp.StatusCode, unauthorizedHint)

	case resp.StatusCode == http.StatusNotFound && !isJSONResponse(resp):
		return errors.New("controller does not support redeploy; upgrade it")

	case resp.StatusCode != http.StatusOK:
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("redeploy failed (HTTP %d): %s", resp.StatusCode, terminalSafe(strings.TrimSpace(string(body))))
	}

	return readRedeployStream(w, resp.Body, payload, reach)
}

// readRedeployStream prints redeploy events until the final one. A
// failure whose previous version was not restored, or a stream that
// ends without a result (the outcome is unknown), returns an error with
// exit code 2.
func readRedeployStream(w io.Writer, r io.Reader, payload []byte, reach reachability) error {
	var submitted struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(payload, &submitted); err != nil {
		return fmt.Errorf("decode submitted application name: %w", err)
	}

	manualHint := "check: atlas apps list; if " + submitted.Name + "_previous exists, run: atlas apps rollback " +
		submitted.Name + " --yes"

	decoder := newNDJSONEventDecoder(r)
	for {
		var event struct {
			Type                string `json:"type"`
			Stage               string `json:"stage"`
			Message             string `json:"message"`
			ContainerID         string `json:"container_id"`
			PreviousContainerID string `json:"previous_container_id"`
			Readiness           string `json:"readiness"`
			ReadinessReason     string `json:"readiness_reason"`
			Rollback            string `json:"rollback"`
		}

		if err := decoder.decode(&event); err != nil {
			if err == io.EOF {
				err = errors.New("redeploy stream ended without a final result")
			} else {
				err = fmt.Errorf("read redeploy progress: %w", err)
			}
			return &exitCodeError{code: exitManualAction, err: fmt.Errorf("%w; %s", err, manualHint)}
		}

		switch event.Type {
		case "progress":
			stage := strings.ToUpper(event.Stage)
			if stage == "" {
				stage = "REDEPLOY"
			}
			fmt.Fprintf(w, "[%s] %s\n", terminalSafe(stage), terminalSafe(event.Message))

		case "error":
			switch event.Rollback {
			case "":
				return fmt.Errorf("redeploy failed: %s", terminalSafe(event.Message))
			case "restored":
				fmt.Fprintln(w)
				fmt.Fprintln(w, "Previous version restored.")
				if readiness := readinessToken(event.Readiness); readiness != "" {
					fmt.Fprintf(w, "Readiness:    %s\n", readiness)
				}
				if id := containerIDToken(event.ContainerID); id != "" {
					fmt.Fprintf(w, "Container ID: %s\n", id)
				}
				return fmt.Errorf("redeploy failed: %s", terminalSafe(event.Message))
			default:
				// "failed", or a value this CLI does not know: the
				// previous version may not be running.
				return &exitCodeError{
					code: exitManualAction,
					err:  fmt.Errorf("redeploy failed and the previous version was not restored: %s", terminalSafe(event.Message)),
				}
			}

		case "success":
			id := containerIDToken(event.ContainerID)
			if id == "" {
				return &exitCodeError{
					code: exitManualAction,
					err:  fmt.Errorf("redeploy reported success without a valid container ID; %s", manualHint),
				}
			}

			fmt.Fprintln(w)
			fmt.Fprintln(w, "Application redeployed successfully!")
			fmt.Fprintf(w, "Name:         %s\n", submitted.Name)
			fmt.Fprintln(w, "Status:       redeployed")
			readiness := readinessToken(event.Readiness)
			if readiness != "" {
				fmt.Fprintf(w, "Readiness:    %s\n", readiness)
			}
			fmt.Fprintf(w, "Container ID: %s\n", id)
			if previous := containerIDToken(event.PreviousContainerID); previous != "" {
				fmt.Fprintf(w, "Previous:     %s\n", previous)
			}
			fmt.Fprintf(w, "URL:          %s\n", appaddr.AppURL(submitted.Name, reach.baseDomain, reach.proxyPort))
			printReadinessWarning(w, submitted.Name, readiness, readinessToken(event.ReadinessReason))
			return nil

		default:
			return &exitCodeError{
				code: exitManualAction,
				err:  fmt.Errorf("unknown redeploy event type: %q; %s", event.Type, manualHint),
			}
		}
	}
}

func rollbackApp(name string) error {
	baseURL, err := controllerBaseURL()
	if err != nil {
		return err
	}

	return rollbackAppTo(os.Stdout, baseURL, name)
}

// rollbackAppTo restores the previous version of name after an
// incomplete redeploy and writes the result to w.
func rollbackAppTo(w io.Writer, baseURL, name string) error {
	if strings.TrimSpace(name) == "" || strings.ContainsAny(name, "/\\?#") {
		return fmt.Errorf("invalid application name")
	}

	ctx, cancel := context.WithTimeout(context.Background(), lifecycleTimeout)
	defer cancel()

	req, err := newControllerRequest(ctx, http.MethodPost, baseURL+"/apps/"+url.PathEscape(name)+"/rollback", nil)
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}

	client := newControllerClient(lifecycleTimeout)

	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("connect to Atlas Controller: %w", err)
	}
	defer resp.Body.Close()

	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		return fmt.Errorf("rollback failed (HTTP %d): %s", resp.StatusCode, unauthorizedHint)

	case resp.StatusCode == http.StatusNotFound && !isJSONResponse(resp):
		return errors.New("controller does not support rollback; upgrade it")

	case resp.StatusCode != http.StatusOK:
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("rollback failed (HTTP %d): %s", resp.StatusCode, terminalSafe(strings.TrimSpace(string(body))))
	}

	var result struct {
		Status             string `json:"status"`
		ContainerID        string `json:"container_id"`
		RemovedContainerID string `json:"removed_container_id"`
		Readiness          string `json:"readiness"`
		ReadinessReason    string `json:"readiness_reason"`
		ProxySync          string `json:"proxy_sync"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}

	fmt.Fprintf(w, "Application:  %s\n", name)
	fmt.Fprintf(w, "Status:       %s\n", readinessToken(result.Status))
	if id := containerIDToken(result.ContainerID); id != "" {
		fmt.Fprintf(w, "Container ID: %s\n", id)
	}
	if removed := containerIDToken(result.RemovedContainerID); removed != "" {
		fmt.Fprintf(w, "Removed:      %s\n", removed)
	}
	readiness := readinessToken(result.Readiness)
	if readiness != "" {
		fmt.Fprintf(w, "Readiness:    %s\n", readiness)
	}
	if proxySync := readinessToken(result.ProxySync); proxySync != "" {
		fmt.Fprintf(w, "Proxy sync:   %s\n", proxySync)
	}
	printReadinessWarning(w, name, readiness, readinessToken(result.ReadinessReason))

	return nil
}
