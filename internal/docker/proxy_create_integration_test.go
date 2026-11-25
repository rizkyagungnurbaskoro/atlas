package docker

import (
	"context"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"
)

func TestCreateProxyWithOptionsIntegration(t *testing.T) {
	requireIntegration(t)

	testContainer := uniqueName(t, "atlas-proxy-test")
	testNetwork := uniqueName(t, "atlas-proxy-test-network")

	manager := requireDocker(t)
	requireCachedImage(t, manager, atlasProxyImage)

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	// Require unused test resource names.
	exists, err := manager.proxyContainerExists(ctx, testContainer)
	if err != nil {
		t.Fatal(err)
	}
	if exists {
		t.Fatal("test container already exists; refusing to modify it")
	}

	// Create an isolated test network.
	_, err = manager.client.NetworkInspect(
		ctx,
		testNetwork,
		client.NetworkInspectOptions{},
	)
	if err == nil {
		t.Fatal("test network already exists; refusing to modify it")
	}
	if !errdefs.IsNotFound(err) {
		t.Fatalf("inspect test network: %v", err)
	}

	netResult, err := manager.client.NetworkCreate(
		ctx,
		testNetwork,
		client.NetworkCreateOptions{
			Driver: "bridge",
		},
	)
	if err != nil {
		t.Fatalf("create test network: %v", err)
	}

	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(
			context.Background(), 20*time.Second,
		)
		defer cleanupCancel()

		if _, err := manager.client.NetworkRemove(
			cleanupCtx,
			netResult.ID,
			client.NetworkRemoveOptions{},
		); err != nil {
			t.Errorf("remove test network: %v", err)
		}
	})

	// Prepare a temporary Nginx configuration.
	configPath := filepath.Join(t.TempDir(), "default.conf")
	configContent := []byte(
		"server {\n" +
			"    listen 80 default_server;\n" +
			"    server_name _;\n" +
			"    return 404;\n" +
			"}\n",
	)

	if err := os.WriteFile(configPath, configContent, 0644); err != nil {
		t.Fatal(err)
	}

	opts := proxyOptions{
		ContainerName: testContainer,
		NetworkName:   testNetwork,
		Image:         atlasProxyImage,
		HostIP:        "127.0.0.1",
		HostPort:      "0",
	}

	id, err := manager.createProxyWithOptions(ctx, configPath, opts)
	if err != nil {
		t.Fatalf("create isolated proxy: %v", err)
	}

	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(
			context.Background(), 20*time.Second,
		)
		defer cleanupCancel()

		_, err := manager.client.ContainerRemove(
			cleanupCtx,
			id,
			client.ContainerRemoveOptions{Force: true},
		)
		if err != nil {
			t.Errorf("remove test container: %v", err)
		}
	})

	// Verify the created container.
	result, err := manager.client.ContainerInspect(
		ctx,
		id,
		client.ContainerInspectOptions{},
	)
	if err != nil {
		t.Fatalf("inspect created proxy: %v", err)
	}

	proxy := result.Container

	if proxy.Config == nil || proxy.Config.Image != atlasProxyImage {
		t.Fatal("incorrect proxy image")
	}

	if proxy.State == nil || proxy.State.Running {
		t.Fatal("new proxy should exist but not be running")
	}

	if proxy.NetworkSettings == nil {
		t.Fatal("missing network settings")
	}

	if _, ok := proxy.NetworkSettings.Networks[testNetwork]; !ok {
		t.Fatal("proxy is not connected to test network")
	}

	port := network.MustParsePort("80/tcp")
	bindings := proxy.HostConfig.PortBindings[port]

	if len(bindings) != 1 ||
		bindings[0].HostIP != netip.MustParseAddr("127.0.0.1") ||
		bindings[0].HostPort != "0" {
		t.Fatal("incorrect host port binding")
	}

	if err := validateProxyMount(proxy.Mounts, configPath); err != nil {
		t.Fatalf("invalid proxy mount: %v", err)
	}

	// The daemon-normalized HostConfig carries the full runtime
	// hardening, so a freshly created proxy is never warned about.
	if gaps := proxyHardeningGaps(proxy.HostConfig); len(gaps) != 0 {
		t.Fatalf("created proxy lacks runtime hardening: %q (HostConfig CapAdd=%q CapDrop=%q SecurityOpt=%q)",
			gaps, proxy.HostConfig.CapAdd, proxy.HostConfig.CapDrop, proxy.HostConfig.SecurityOpt)
	}

	t.Logf("Isolated proxy created successfully: %s", id)
}
