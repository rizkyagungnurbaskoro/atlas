package main

import (
	"context"
	"testing"
	"time"
)

func TestWaitForProxyReadyIntegration(t *testing.T) {
	// Verifies Docker and atlas-proxy before any request to 127.0.0.1:8080.
	requireSharedAtlasEnv(t)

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
