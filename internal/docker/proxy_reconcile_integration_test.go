package docker

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"
)

// Proxy reconciliation (M3). Shared tier: these tests use the
// init-created atlas-proxy on 127.0.0.1:8080 and atlas-network, remove
// only the containers they generated, and leave the shared proxy
// configuration reconciled. Recovery after proxy recreation is covered
// by the missing-routes-file path; the shared proxy is never recreated.

// registerFinalReconcile registers, before any app is created, a
// cleanup that runs last: after the test's apps are removed, it
// reconciles so the shared proxy no longer routes them.
func registerFinalReconcile(t *testing.T, manager *Manager) {
	t.Helper()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		if _, err := manager.ReconcileProxyConfig(ctx); err != nil {
			t.Errorf("reconcile shared proxy after cleanup: %v", err)
		}
	})
}

func requireRunningAtlasProxy(ctx context.Context, t *testing.T, manager *Manager) {
	t.Helper()
	status, err := manager.InspectAtlasProxy(ctx)
	if err != nil {
		t.Fatalf("inspect atlas-proxy: %v", err)
	}
	if !status.Exists || !status.Running {
		t.Fatal("atlas-proxy is not running (run: atlas init)")
	}
}

func TestProxyReconcileRepairsDriftIntegration(t *testing.T) {
	d := requireSharedAtlasEnv(t)
	manager := requireDocker(t)
	requireCachedImage(t, manager, atlasProxyImage)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	requireRunningAtlasProxy(ctx, t, manager)
	registerFinalReconcile(t, manager)

	appA := deployRuntimeApp(ctx, t, manager, "rc-drift-a")
	hostA := appA + ".localhost"

	first, err := manager.ReconcileProxyConfig(ctx)
	if err != nil {
		t.Fatalf("first reconcile: %v", err)
	}
	if !first.Changed {
		t.Fatalf("first reconcile = %+v, want Changed=true for a new app", first)
	}
	waitProxyStatus(ctx, t, hostA, http.StatusOK, 30*time.Second)

	second, err := manager.ReconcileProxyConfig(ctx)
	if err != nil {
		t.Fatalf("second reconcile: %v", err)
	}
	if second.Changed {
		t.Fatalf("second reconcile = %+v, want Changed=false (no reload churn)", second)
	}
	if second.Routes != first.Routes {
		t.Fatalf("route count changed between reconciles: %d -> %d", first.Routes, second.Routes)
	}

	// Simulate drift: the active routes file disappears, as after a
	// proxy recreation. Nginx keeps serving its loaded config until the
	// next reload, so only the file is gone.
	if out, err := d.DockerCmd(ctx, t, "exec", atlasProxyContainer,
		"rm", "-f", "/etc/nginx/conf.d/atlas-routes.conf").CombinedOutput(); err != nil {
		t.Fatalf("remove active routes file: %v\n%s", err, out)
	}

	repaired, err := manager.ReconcileProxyConfig(ctx)
	if err != nil {
		t.Fatalf("reconcile after drift: %v", err)
	}
	if !repaired.Changed {
		t.Fatalf("reconcile after drift = %+v, want Changed=true", repaired)
	}
	waitProxyStatus(ctx, t, hostA, http.StatusOK, 30*time.Second)

	converged, err := manager.ReconcileProxyConfig(ctx)
	if err != nil {
		t.Fatalf("reconcile after repair: %v", err)
	}
	if converged.Changed {
		t.Fatalf("reconcile after repair = %+v, want Changed=false", converged)
	}
}

func TestProxyReconcileSkipsInvalidRouteIntegration(t *testing.T) {
	requireSharedAtlasEnv(t)
	manager := requireDocker(t)
	requireCachedImage(t, manager, atlasProxyImage)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	requireRunningAtlasProxy(ctx, t, manager)
	registerFinalReconcile(t, manager)

	appB := deployRuntimeApp(ctx, t, manager, "rc-valid-b")
	hostB := appB + ".localhost"

	// A managed container on atlas-network with only the hostname
	// label: incomplete routing metadata that must be skipped.
	broken := uniqueName(t, "rc-broken")
	requireNamesUnused(ctx, t, manager, []string{broken}, nil)
	t.Cleanup(func() { cleanupTestResources(t, manager, []string{broken}, nil) })

	created, err := manager.client.ContainerCreate(ctx, client.ContainerCreateOptions{
		Name: broken,
		Config: &container.Config{
			Image: atlasProxyImage,
			Labels: map[string]string{
				labelManaged:       "true",
				labelRouteHostname: broken + ".localhost",
			},
		},
		HostConfig: &container.HostConfig{
			NetworkMode: container.NetworkMode(atlasNetworkName),
		},
		NetworkingConfig: &network.NetworkingConfig{
			EndpointsConfig: map[string]*network.EndpointSettings{
				atlasNetworkName: {},
			},
		},
	})
	if err != nil {
		t.Fatalf("create %s: %v", broken, err)
	}
	if _, err := manager.client.ContainerStart(ctx, created.ID, client.ContainerStartOptions{}); err != nil {
		t.Fatalf("start %s: %v", broken, err)
	}

	result, err := manager.ReconcileProxyConfig(ctx)
	if err != nil {
		t.Fatalf("reconcile with an invalid container: %v", err)
	}

	want := SkippedRoute{Container: shortContainerID(created.ID), Reason: skipIncompleteLabels}
	found := false
	for _, skipped := range result.Skipped {
		if skipped == want {
			found = true
		}
	}
	if !found {
		t.Fatalf("Skipped = %+v, want it to contain %+v", result.Skipped, want)
	}

	waitProxyStatus(ctx, t, hostB, http.StatusOK, 30*time.Second)
}
