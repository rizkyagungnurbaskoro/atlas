package docker

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"
)

func TestStartProxyWithOptionsIntegration(t *testing.T) {
	if os.Getenv("ATLAS_INTEGRATION_TEST") != "1" {
		t.Skip("set ATLAS_INTEGRATION_TEST=1 to enable")
	}

	const (
		testContainer = "atlas-proxy-start-test"
		testNetwork   = "atlas-proxy-start-test-network"
	)

	manager, err := NewManager()
	if err != nil {
		t.Fatalf("create Docker manager: %v", err)
	}
	defer manager.Close()

	ctx, cancel := context.WithTimeout(
		context.Background(), 90*time.Second,
	)
	defer cancel()

	exists, err := manager.proxyContainerExists(ctx, testContainer)
	if err != nil {
		t.Fatal(err)
	}
	if exists {
		t.Fatal("test container already exists; refusing to modify it")
	}

	_, err = manager.client.NetworkInspect(
		ctx, testNetwork, client.NetworkInspectOptions{},
	)
	if err == nil {
		t.Fatal("test network already exists; refusing to modify it")
	}
	if !errdefs.IsNotFound(err) {
		t.Fatalf("inspect test network: %v", err)
	}

	createdNetwork, err := manager.client.NetworkCreate(
		ctx,
		testNetwork,
		client.NetworkCreateOptions{Driver: "bridge"},
	)
	if err != nil {
		t.Fatalf("create test network: %v", err)
	}

	t.Cleanup(func() {
		cleanupCtx, done := context.WithTimeout(
			context.Background(), 20*time.Second,
		)
		defer done()

		if _, err := manager.client.NetworkRemove(
			cleanupCtx,
			createdNetwork.ID,
			client.NetworkRemoveOptions{},
		); err != nil {
			t.Errorf("remove test network: %v", err)
		}
	})

	configPath := filepath.Join(t.TempDir(), "default.conf")
	config := []byte(
		"server {\n" +
			"    listen 80 default_server;\n" +
			"    server_name _;\n" +
			"    return 404;\n" +
			"}\n",
	)

	if err := os.WriteFile(configPath, config, 0644); err != nil {
		t.Fatal(err)
	}

	opts := proxyOptions{
		ContainerName: testContainer,
		NetworkName:   testNetwork,
		Image:         atlasProxyImage,
		HostIP:        "127.0.0.1",
		HostPort:      "",
	}

	id, err := manager.createProxyWithOptions(ctx, configPath, opts)
	if err != nil {
		t.Fatalf("create isolated proxy: %v", err)
	}

	t.Cleanup(func() {
		cleanupCtx, done := context.WithTimeout(
			context.Background(), 20*time.Second,
		)
		defer done()

		if _, err := manager.client.ContainerRemove(
			cleanupCtx,
			id,
			client.ContainerRemoveOptions{Force: true},
		); err != nil {
			t.Errorf("remove test container: %v", err)
		}
	})

	if err := manager.startProxyWithOptions(
		ctx, configPath, opts,
	); err != nil {
		t.Fatalf("start isolated proxy: %v", err)
	}

	afterStart, err := manager.client.ContainerInspect(
		ctx, id, client.ContainerInspectOptions{},
	)
	if err != nil {
		t.Fatalf("inspect started proxy: %v", err)
	}

	if afterStart.Container.State == nil ||
		!afterStart.Container.State.Running {
		t.Fatal("isolated proxy is not running")
	}

	startedAt := afterStart.Container.State.StartedAt

	port := network.MustParsePort("80/tcp")
	bindings := afterStart.Container.NetworkSettings.Ports[port]
	if len(bindings) != 1 {
		t.Fatalf("expected one assigned host port, got %d", len(bindings))
	}

	hostPort, err := strconv.Atoi(bindings[0].HostPort)
	if err != nil || hostPort <= 0 {
		t.Fatalf("invalid assigned host port: %q", bindings[0].HostPort)
	}

	url := fmt.Sprintf("http://127.0.0.1:%d/", hostPort)
	httpClient := &http.Client{Timeout: 2 * time.Second}

	// Wait for Nginx to become ready.
	ready := false
	for i := 0; i < 20; i++ {
		req, err := http.NewRequestWithContext(
			ctx, http.MethodGet, url, nil,
		)
		if err != nil {
			t.Fatal(err)
		}
		req.Host = "unknown.localhost"

		resp, err := httpClient.Do(req)
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusNotFound {
				ready = true
				break
			}
		}

		time.Sleep(250 * time.Millisecond)
	}

	if !ready {
		t.Fatal("isolated proxy did not return HTTP 404")
	}

	// A second startup must not restart the container.
	if err := manager.startProxyWithOptions(
		ctx, configPath, opts,
	); err != nil {
		t.Fatalf("second startup failed: %v", err)
	}

	afterSecondStart, err := manager.client.ContainerInspect(
		ctx, id, client.ContainerInspectOptions{},
	)
	if err != nil {
		t.Fatalf("inspect proxy after second startup: %v", err)
	}

	if afterSecondStart.Container.State == nil ||
		!afterSecondStart.Container.State.Running {
		t.Fatal("proxy stopped after second startup")
	}

	if afterSecondStart.Container.State.StartedAt != startedAt {
		t.Fatal("second startup unexpectedly restarted the proxy")
	}

	t.Logf(
		"Isolated proxy passed startup, HTTP 404, and idempotency checks on port %d",
		hostPort,
	)
}
