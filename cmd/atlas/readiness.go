package main

import (
	"context"
	"fmt"
	"net/http"
	"net/netip"
	"time"

	"github.com/rizkyagungnurbaskoro/atlas/internal/appaddr"
)

// readinessHost is the Host header of readiness probes. It can never be
// an application hostname: app names cannot contain an underscore, and
// the .invalid domain is rejected as a base domain, so the request must
// reach the default 404 server.
const readinessHost = "atlas_readiness_check.invalid"

// proxyReadinessURL returns the readiness probe URL for a proxy
// published on addr, for example http://127.0.0.1:8080/ or
// http://[::1]:18080/.
func proxyReadinessURL(addr netip.AddrPort) string {
	return "http://" + addr.String() + "/"
}

// waitForProxyReady verifies that the production Atlas proxy on the
// default address responds with HTTP 404 for an unknown hostname.
func waitForProxyReady(ctx context.Context) error {
	return waitForProxyReadyAt(ctx, proxyReadinessURL(netip.MustParseAddrPort(appaddr.DefaultProxyAddr)))
}

// waitForProxyReadyAt checks HTTP readiness at a supplied URL.
// It supports isolated integration tests without changing the
// production proxy endpoint.
func waitForProxyReadyAt(
	ctx context.Context,
	proxyURL string,
) error {
	httpClient := &http.Client{
		Timeout: 2 * time.Second,
	}

	const maxAttempts = 20

	var lastErr error

	for attempt := 0; attempt < maxAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("proxy readiness canceled: %w", err)
		}

		req, err := http.NewRequestWithContext(
			ctx,
			http.MethodGet,
			proxyURL,
			nil,
		)
		if err != nil {
			return fmt.Errorf(
				"create proxy readiness request: %w",
				err,
			)
		}

		req.Host = readinessHost

		resp, err := httpClient.Do(req)
		if err == nil {
			resp.Body.Close()

			if resp.StatusCode == http.StatusNotFound {
				return nil
			}

			lastErr = fmt.Errorf(
				"unexpected HTTP status: %d",
				resp.StatusCode,
			)
		} else {
			lastErr = err
		}

		select {
		case <-ctx.Done():
			return fmt.Errorf(
				"proxy readiness canceled: %w",
				ctx.Err(),
			)
		case <-time.After(250 * time.Millisecond):
		}
	}

	return fmt.Errorf(
		"Atlas proxy readiness failed after %d attempts: %w",
		maxAttempts,
		lastErr,
	)
}
