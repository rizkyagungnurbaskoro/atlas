package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// appAction performs a lifecycle operation through Atlas Controller.
// lifecycleTimeout bounds a lifecycle request. The controller may spend up
// to about 30s on the operation (restart), up to 10s (plus 5s slack) on
// the readiness check after start or restart, 10s waiting for the
// proxy-sync lock and up to two 60s sync attempts before it responds
// (30+15+10+120 = 175s, about 2m55s), so the CLI must wait longer than
// that to avoid reporting a timeout for a change that succeeded.
const lifecycleTimeout = 4 * time.Minute

func appAction(name, action string) error {
	baseURL, err := controllerBaseURL()
	if err != nil {
		return err
	}

	return appActionAt(baseURL, name, action)
}

func appActionAt(baseURL, name, action string) error {
	return appActionTo(os.Stdout, baseURL, name, action)
}

// appActionTo is appActionAt writing the result to w.
func appActionTo(w io.Writer, baseURL, name, action string) error {
	if strings.TrimSpace(name) == "" ||
		strings.ContainsAny(name, "/\\?#") {
		return fmt.Errorf("invalid application name or ID")
	}

	// Only support explicitly allowed operations.
	switch action {
	case "stop", "start", "restart", "delete":
	default:
		return fmt.Errorf("unsupported action: %s", action)
	}
	ctx, cancel := context.WithTimeout(
		context.Background(),
		lifecycleTimeout,
	)
	defer cancel()

	method := http.MethodPost
	path := "/apps/" + url.PathEscape(name)

	if action == "delete" {
		method = http.MethodDelete
	} else {
		path += "/" + action
	}

	req, err := newControllerRequest(
		ctx,
		method,
		baseURL+path,
		nil,
	)
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}

	client := newControllerClient(lifecycleTimeout)

	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("connect to Atlas Controller: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized {
		return fmt.Errorf(
			"operation failed (HTTP %d): %s",
			resp.StatusCode,
			unauthorizedHint,
		)
	}

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))

		return fmt.Errorf(
			"operation failed (HTTP %d): %s",
			resp.StatusCode,
			terminalSafe(strings.TrimSpace(string(body))),
		)
	}

	var result struct {
		Status      string `json:"status"`
		ContainerID string `json:"container_id"`
		ProxySync   string `json:"proxy_sync"`
		// Readiness fields are reported after start and restart by
		// controllers since M8; absent otherwise.
		Readiness       string `json:"readiness"`
		ReadinessReason string `json:"readiness_reason"`
	}

	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}

	fmt.Fprintf(w, "Application: %s\n", name)
	fmt.Fprintf(w, "Status:      %s\n", terminalSafe(result.Status))

	readiness := readinessToken(result.Readiness)
	if readiness != "" {
		fmt.Fprintf(w, "Readiness:   %s\n", readiness)
	}
	if proxySync := readinessToken(result.ProxySync); proxySync != "" {
		fmt.Fprintf(w, "Proxy sync:  %s\n", proxySync)
	}
	printReadinessWarning(w, name, readiness, readinessToken(result.ReadinessReason))

	return nil
}
