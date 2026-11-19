package main

import (
	"context"
	"net/netip"
	"os"
	"testing"
	"time"

	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"
	"github.com/rizkyagungnurbaskoro/atlas/internal/testenv"
)

const (
	envIntegration = "ATLAS_INTEGRATION_TEST"
	envShared      = "ATLAS_INTEGRATION_SHARED"
)

// requireSharedAtlasEnv gates tests that act on shared Atlas
// resources (atlas-proxy, host port 8080). Once enabled, the daemon
// must be the disposable daemon pinned by ATLAS_TEST_DAEMON_ID, and
// its atlas-proxy must be running and publish 127.0.0.1:8080, or the
// test fails. The binding check only proves this daemon's proxy
// declares 127.0.0.1:8080; that a request to that address actually
// reaches it (and not another daemon's proxy) is guaranteed by
// scripts/integration-test.sh refusing to run when the port is
// already in use before atlas init.
func requireSharedAtlasEnv(t *testing.T) *testenv.Daemon {
	t.Helper()
	if os.Getenv(envIntegration) != "1" || os.Getenv(envShared) != "1" {
		t.Skipf("set %s=1 and %s=1 to run; these tests require a disposable Docker daemon", envIntegration, envShared)
	}

	d := testenv.RequireDisposableDaemon(t, true)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := d.Client.Ping(ctx, client.PingOptions{}); err != nil {
		t.Fatalf("ping Docker daemon %s (integration enabled; Docker must be reachable): %v", d.Host, err)
	}

	result, err := d.Client.ContainerInspect(ctx, "atlas-proxy", client.ContainerInspectOptions{})
	if err != nil {
		t.Fatalf("inspect atlas-proxy on %s (run: atlas init): %v", d.Host, err)
	}
	proxy := result.Container
	if proxy.State == nil || !proxy.State.Running {
		t.Fatal("atlas-proxy must be running (run: atlas init)")
	}

	var published network.PortMap
	if proxy.NetworkSettings != nil {
		published = proxy.NetworkSettings.Ports
	}
	if !publishesProxyPort(published) {
		t.Fatalf("atlas-proxy on %s must publish 80/tcp on 127.0.0.1:8080; got %v", d.Host, published[network.MustParsePort("80/tcp")])
	}
	return d
}

// publishesProxyPort reports whether ports maps 80/tcp to
// 127.0.0.1:8080, the address waitForProxyReady requests.
func publishesProxyPort(ports network.PortMap) bool {
	want := netip.MustParseAddr("127.0.0.1")
	for _, binding := range ports[network.MustParsePort("80/tcp")] {
		if binding.HostIP == want && binding.HostPort == "8080" {
			return true
		}
	}
	return false
}
