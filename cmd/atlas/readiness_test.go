package main

import (
	"context"
	"os"
	"testing"
	"time"
)

func TestWaitForProxyReadyIntegration(t *testing.T) {
	if os.Getenv("ATLAS_INTEGRATION_TEST") != "1" {
		t.Skip("set ATLAS_INTEGRATION_TEST=1 to enable")
	}

	ctx, cancel := context.WithTimeout(
		context.Background(),
		15*time.Second,
	)
	defer cancel()

	if err := waitForProxyReady(ctx); err != nil {
		t.Fatalf("Atlas proxy readiness check failed: %v", err)
	}

	t.Log("Atlas proxy returned the expected HTTP 404 response")
}
