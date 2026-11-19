package docker

import (
	"context"
	"fmt"
	"net"
	"os"
	"testing"
	"time"

	"github.com/moby/moby/client"
)

const (
	envIntegration = "ATLAS_INTEGRATION_TEST"
	envShared      = "ATLAS_INTEGRATION_SHARED"
	envProxyConfig = "ATLAS_PROXY_CONFIG"
)

// requireIntegration gates tests that create only their own
// uniquely named, isolated Docker resources.
func requireIntegration(t *testing.T) {
	t.Helper()
	if os.Getenv(envIntegration) != "1" {
		t.Skipf("set %s=1 to run Docker integration tests", envIntegration)
	}
}

// requireSharedAtlasEnv gates tests that read or act on shared
// Atlas resources (atlas-proxy, atlas-network, port 8080,
// atlas.managed containers).
func requireSharedAtlasEnv(t *testing.T) {
	t.Helper()
	if os.Getenv(envIntegration) != "1" || os.Getenv(envShared) != "1" {
		t.Skipf("set %s=1 and %s=1 to run; these tests require a disposable Docker daemon", envIntegration, envShared)
	}
}

// requireDocker returns a Manager for a reachable daemon or fails.
// Close is registered first so it runs after per-test cleanups.
func requireDocker(t *testing.T) *Manager {
	t.Helper()
	manager, err := NewManager()
	if err != nil {
		t.Fatalf("create Docker manager (integration enabled; Docker must be reachable): %v", err)
	}
	t.Cleanup(func() { _ = manager.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := manager.client.Ping(ctx, client.PingOptions{}); err != nil {
		t.Fatalf("ping Docker daemon (integration enabled; Docker must be reachable): %v", err)
	}
	return manager
}

// requireCachedImage fails unless ref is already present locally.
func requireCachedImage(t *testing.T, manager *Manager, ref string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := manager.client.ImageInspect(ctx, ref); err != nil {
		t.Fatalf("required local image %s unavailable (run: docker pull %s): %v", ref, ref, err)
	}
}

// requireEnv returns the value of key or fails.
func requireEnv(t *testing.T, key string) string {
	t.Helper()
	value := os.Getenv(key)
	if value == "" {
		t.Fatalf("%s must be set for this integration test (see README, Testing)", key)
	}
	return value
}

// uniqueName returns base with a per-run suffix.
func uniqueName(t *testing.T, base string) string {
	t.Helper()
	return fmt.Sprintf("%s-%d", base, time.Now().UnixNano())
}

// freeHostPort returns a currently unused 127.0.0.1 TCP port.
func freeHostPort(t *testing.T) uint16 {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve host port: %v", err)
	}
	defer listener.Close()
	return uint16(listener.Addr().(*net.TCPAddr).Port)
}
