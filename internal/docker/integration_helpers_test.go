package docker

import (
	"context"
	"fmt"
	"net"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/moby/moby/client"
	"github.com/rizkyagungnurbaskoro/atlas/internal/testenv"
)

const (
	envIntegration = "ATLAS_INTEGRATION_TEST"
	envShared      = "ATLAS_INTEGRATION_SHARED"
	envProxyConfig = "ATLAS_PROXY_CONFIG"
)

// daemons holds the guarded daemon for each gated test, keyed by
// testing.TB, so requireDocker reuses the tier's verified daemon.
var daemons sync.Map

// requireIntegration gates tests that create only their own
// uniquely named, isolated Docker resources. Once enabled, the
// daemon at ATLAS_TEST_DOCKER_HOST must be a disposable daemon.
func requireIntegration(t *testing.T) *testenv.Daemon {
	t.Helper()
	if os.Getenv(envIntegration) != "1" {
		t.Skipf("set %s=1 to run Docker integration tests", envIntegration)
	}
	return storeDaemon(t, testenv.RequireDisposableDaemon(t, false))
}

// requireSharedAtlasEnv gates tests that read or act on shared
// Atlas resources (atlas-proxy, atlas-network, port 8080,
// atlas.managed containers). Once enabled, the daemon must be the
// disposable daemon pinned by ATLAS_TEST_DAEMON_ID.
func requireSharedAtlasEnv(t *testing.T) *testenv.Daemon {
	t.Helper()
	if os.Getenv(envIntegration) != "1" || os.Getenv(envShared) != "1" {
		t.Skipf("set %s=1 and %s=1 to run; these tests require a disposable Docker daemon", envIntegration, envShared)
	}
	return storeDaemon(t, testenv.RequireDisposableDaemon(t, true))
}

func storeDaemon(t *testing.T, d *testenv.Daemon) *testenv.Daemon {
	daemons.Store(t, d)
	t.Cleanup(func() { daemons.Delete(t) })
	return d
}

// requireDocker returns a Manager bound to the daemon verified by this
// test's gate, after pinging it. It fails, never skips.
func requireDocker(t *testing.T) *Manager {
	t.Helper()
	manager, _ := requireDockerDaemon(t)
	return manager
}

// requireDockerDaemon is requireDocker that also returns the guarded
// daemon, for tests that need Daemon.DockerCmd.
func requireDockerDaemon(t *testing.T) (*Manager, *testenv.Daemon) {
	t.Helper()
	value, ok := daemons.Load(t)
	if !ok {
		t.Fatal("requireDocker: call requireIntegration(t) or requireSharedAtlasEnv(t) first")
	}
	d := value.(*testenv.Daemon)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := d.Client.Ping(ctx, client.PingOptions{}); err != nil {
		t.Fatalf("ping Docker daemon %s (integration enabled; Docker must be reachable): %v", d.Host, err)
	}
	// The client is closed by the guard's cleanup.
	return &Manager{client: d.Client}, d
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
