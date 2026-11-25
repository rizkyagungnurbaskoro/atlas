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

	"github.com/rizkyagungnurbaskoro/atlas/internal/appaddr"
)

// deployApp deploys an application using a JSON file.
// deployTimeout bounds a streaming deployment. The controller allows the
// deploy itself, including the readiness check (at most 120s plus 5s
// slack), up to 5 minutes, then may wait 10s for the proxy-sync lock
// and run up to two 60s sync attempts before the final event, so the CLI
// waits longer than that worst case (about 7m10s).
const deployTimeout = 8 * time.Minute

func deployApp(filePath string) error {
	baseURL, err := controllerBaseURL()
	if err != nil {
		return err
	}

	return deployAppAt(baseURL, filePath)
}

func deployAppAt(baseURL, filePath string) error {
	// Resolve where the application will be reachable before sending
	// anything, so an invalid value fails with zero requests.
	reach, err := loadReachability(os.LookupEnv)
	if err != nil {
		return err
	}

	payload, err := readDeploymentFile(filePath)
	if err != nil {
		return err
	}

	// Send the deployment request to Atlas Controller.
	ctx, cancel := context.WithTimeout(
		context.Background(),
		deployTimeout,
	)
	defer cancel()

	req, err := newControllerRequest(
		ctx,
		http.MethodPost,
		baseURL+"/deploy/stream",
		bytes.NewReader(payload),
	)
	if err != nil {
		return fmt.Errorf("create deployment request: %w", err)
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/x-ndjson")

	client := newControllerClient(deployTimeout)

	// Inform the user that deployment has started.
	fmt.Println("Sending deployment request to Atlas Controller...")
	fmt.Println("Waiting for deployment to complete...")

	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("connect to Atlas Controller: %w", err)
	}

	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized {
		return fmt.Errorf(
			"deployment failed (HTTP %d): %s",
			resp.StatusCode,
			unauthorizedHint,
		)
	}

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))

		return fmt.Errorf(
			"deployment failed (HTTP %d): %s",
			resp.StatusCode,
			terminalSafe(strings.TrimSpace(string(body))),
		)
	}

	// Decode NDJSON events as they arrive.
	// Process streaming deployment events.
	return readDeploymentStream(os.Stdout, resp.Body, payload, reach)
}

// readDeploymentFile reads a deployment file of at most 1 MiB that
// contains valid JSON.
func readDeploymentFile(filePath string) ([]byte, error) {
	file, err := os.Open(filePath)
	if err != nil {
		return nil, fmt.Errorf("open deployment file: %w", err)
	}
	defer file.Close()

	// Limit deployment files to 1 MiB.
	const maxSize = 1 << 20

	payload, err := io.ReadAll(
		io.LimitReader(file, maxSize+1),
	)
	if err != nil {
		return nil, fmt.Errorf("read deployment file: %w", err)
	}

	if len(payload) > maxSize {
		return nil, fmt.Errorf("deployment file exceeds 1 MiB")
	}

	if !json.Valid(payload) {
		return nil, fmt.Errorf("deployment file contains invalid JSON")
	}

	return payload, nil
}

// reachability is where deployed applications are reached through the
// proxy: <name>.<baseDomain> on proxyPort.
type reachability struct {
	baseDomain string
	proxyPort  uint16
}

// loadReachability reads ATLAS_BASE_DOMAIN and ATLAS_PROXY_ADDR through
// lookup. It must agree with the controller's base domain and the
// address atlas init published the proxy on. Errors never contain the
// configured values.
func loadReachability(lookup func(string) (string, bool)) (reachability, error) {
	base, _, err := appaddr.LoadBaseDomain(lookup)
	if err != nil {
		return reachability{}, err
	}

	addr, _, err := appaddr.LoadProxyAddr(lookup)
	if err != nil {
		return reachability{}, err
	}

	return reachability{baseDomain: base, proxyPort: addr.Port()}, nil
}
