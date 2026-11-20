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
func appAction(name, action string) error {
	return appActionAt(controllerURL, name, action)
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
		30*time.Second,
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
		Timeout: 30 * time.Second,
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
