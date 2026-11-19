package main

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/moby/moby/client"
	atlasdocker "github.com/rizkyagungnurbaskoro/atlas/internal/docker"
)

const (
	envIntegration = "ATLAS_INTEGRATION_TEST"
	envShared      = "ATLAS_INTEGRATION_SHARED"
)

// requireSharedAtlasEnv gates tests that act on shared Atlas
// resources (atlas-proxy, host port 8080). Once enabled, Docker
// must be reachable and atlas-proxy running, or the test fails.
func requireSharedAtlasEnv(t *testing.T) {
	t.Helper()
	if os.Getenv(envIntegration) != "1" || os.Getenv(envShared) != "1" {
		t.Skipf("set %s=1 and %s=1 to run; these tests require a disposable Docker daemon", envIntegration, envShared)
	}

	cli, err := atlasdocker.NewClient()
	if err != nil {
		t.Fatalf("create Docker client (integration enabled; Docker must be reachable): %v", err)
	}
	defer cli.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := cli.Ping(ctx, client.PingOptions{}); err != nil {
		t.Fatalf("ping Docker daemon (integration enabled; Docker must be reachable): %v", err)
	}

	result, err := cli.ContainerInspect(ctx, "atlas-proxy", client.ContainerInspectOptions{})
	if err != nil {
		t.Fatalf("inspect atlas-proxy (run: atlas init): %v", err)
	}
	if result.Container.State == nil || !result.Container.State.Running {
		t.Fatal("atlas-proxy must be running (run: atlas init)")
	}
}
