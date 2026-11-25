package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// appAction performs a lifecycle operation through Atlas Controller.
// lifecycleTimeout bounds a lifecycle request. The controller may spend up
// to about 30s on the operation, 10s waiting for the proxy-sync lock and
// up to two 60s sync attempts before it responds, so the CLI must wait
// longer than that to avoid reporting a timeout for a change that
// succeeded.
const lifecycleTimeout = 3 * time.Minute

func appAction(name, action string) error {
	baseURL, err := controllerBaseURL()
	if err != nil {
		return err
	}

	return appActionAt(baseURL, name, action)
}

func appActionAt(baseURL, name, action string) error {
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

	client := &http.Client{
		Timeout: lifecycleTimeout,
	}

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
			strings.TrimSpace(string(body)),
		)
	}

	var result struct {
		Status      string `json:"status"`
		ContainerID string `json:"container_id"`
	}

	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}

	fmt.Printf("Application: %s\n", name)
	fmt.Printf("Status:      %s\n", result.Status)

	return nil
}
