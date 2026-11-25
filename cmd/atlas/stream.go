package main

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/rizkyagungnurbaskoro/atlas/internal/appaddr"
)

// readDeploymentStream processes deployment events
// until success, failure, or unexpected stream termination, writing
// progress and the result to w. On success it prints the URL the
// application is reached at under reach.
func readDeploymentStream(w io.Writer, r io.Reader, payload []byte, reach reachability) error {
	decoder := json.NewDecoder(r)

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

			fmt.Fprintf(w, "[%s] %s\n", stage, event.Message)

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
			fmt.Fprintf(w, "Container ID: %s\n", event.ContainerID)
			fmt.Fprintf(w, "URL:          %s\n", appaddr.AppURL(submitted.Name, reach.baseDomain, reach.proxyPort))

			return nil

		default:
			return fmt.Errorf(
				"unknown deployment event type: %q",
				event.Type,
			)
		}
	}
}
