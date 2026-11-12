package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// deployApp deploys an application using a JSON file.
func deployApp(filePath string) error {
	file, err := os.Open(filePath)
	if err != nil {
		return fmt.Errorf("open deployment file: %w", err)
	}
	defer file.Close()

	// Limit deployment files to 1 MiB.
	const maxSize = 1 << 20

	payload, err := io.ReadAll(
		io.LimitReader(file, maxSize+1),
	)
	if err != nil {
		return fmt.Errorf("read deployment file: %w", err)
	}

	if len(payload) > maxSize {
		return fmt.Errorf("deployment file exceeds 1 MiB")
	}

	if !json.Valid(payload) {
		return fmt.Errorf("deployment file contains invalid JSON")
	}

	// Send the deployment request to Atlas Controller.
	ctx, cancel := context.WithTimeout(
		context.Background(),
		45*time.Second,
	)
	defer cancel()

	req, err := http.NewRequestWithContext(
		ctx,
		http.MethodPost,
		controllerURL+"/deploy",
		bytes.NewReader(payload),
	)
	if err != nil {
		return fmt.Errorf("create deployment request: %w", err)
	}

	req.Header.Set("Content-Type", "application/json")

	client := &http.Client{
		Timeout: 45 * time.Second,
	}

	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("connect to Atlas Controller: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusCreated {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))

		return fmt.Errorf(
			"deployment failed (HTTP %d): %s",
			resp.StatusCode,
			strings.TrimSpace(string(body)),
		)
	}

	var result struct {
		Status      string `json:"status"`
		App         string `json:"app"`
		ContainerID string `json:"container_id"`
	}

	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return fmt.Errorf("decode deployment response: %w", err)
	}

	fmt.Println("Application deployed successfully!")
	fmt.Printf("Name:         %s\n", result.App)
	fmt.Printf("Status:       %s\n", result.Status)
	fmt.Printf("Container ID: %s\n", result.ContainerID)

	return nil
}
