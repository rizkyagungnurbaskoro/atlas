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
		6*time.Minute,
	)
	defer cancel()

	req, err := http.NewRequestWithContext(
		ctx,
		http.MethodPost,
		controllerURL+"/deploy/stream",
		bytes.NewReader(payload),
	)
	if err != nil {
		return fmt.Errorf("create deployment request: %w", err)
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/x-ndjson")

	client := &http.Client{
		Timeout: 6 * time.Minute,
	}

	// Inform the user that deployment has started.
	fmt.Println("Sending deployment request to Atlas Controller...")
	fmt.Println("Waiting for deployment to complete...")

	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("connect to Atlas Controller: %w", err)
	}

	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))

		return fmt.Errorf(
			"deployment failed (HTTP %d): %s",
			resp.StatusCode,
			strings.TrimSpace(string(body)),
		)
	}

	// Decode NDJSON events as they arrive.
	decoder := json.NewDecoder(resp.Body)

	for {
		var event struct {
			Type        string `json:"type"`
			Stage       string `json:"stage"`
			Message     string `json:"message"`
			ContainerID string `json:"container_id"`
		}

		if err := decoder.Decode(&event); err != nil {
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

			fmt.Printf(
				"[%s] %s\n",
				stage,
				event.Message,
			)

		case "error":
			return fmt.Errorf(
				"deployment failed: %s",
				event.Message,
			)

		case "success":
			if event.ContainerID == "" {
				return fmt.Errorf(
					"deployment succeeded but container ID is missing",
				)
			}

			// The submitted name is used only for display.
			var submitted struct {
				Name string `json:"name"`
			}

			if err := json.Unmarshal(payload, &submitted); err != nil {
				return fmt.Errorf(
					"decode submitted application name: %w",
					err,
				)
			}

			fmt.Println()
			fmt.Println("Application deployed successfully!")
			fmt.Printf("Name:         %s\n", submitted.Name)
			fmt.Println("Status:       deployed")
			fmt.Printf("Container ID: %s\n", event.ContainerID)

			return nil

		default:
			return fmt.Errorf(
				"unknown deployment event type: %q",
				event.Type,
			)
		}
	}
}
