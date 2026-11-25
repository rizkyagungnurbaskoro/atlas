package docker

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/client"
)

// Application base domain (M6, ADR-0007). Shared tier: this test uses
// the init-created atlas-proxy on 127.0.0.1:8080 and atlas-network. It
// deploys one app per base domain, removes only the containers it
// created (by ID), and finally reconciles with the default base so the
// shared proxy configuration is left as the default controller would.

const integrationBaseDomain = "atlas-it.test"

// deployBaseDomainApp deploys a cached pinned nginx alpine (atlasProxyImage) app under a
// unique generated name through manager and registers removal of the
// created container by its ID.
func deployBaseDomainApp(ctx context.Context, t *testing.T, manager *Manager, base string) (name, id string) {
	t.Helper()

	name = uniqueName(t, base)
	requireNamesUnused(ctx, t, manager, []string{name}, nil)

	spec := DeploySpec{
		Name:          name,
		Image:         atlasProxyImage,
		HostPort:      freeHostPort(t),
		ContainerPort: 80,
		MemoryMB:      128,
		CPUs:          0.5,
	}
	id, err := manager.DeployFromSpec(ctx, spec)
	if err != nil {
		t.Fatalf("deploy %s: %v", name, err)
	}
	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if _, err := manager.client.ContainerRemove(cleanupCtx, id, client.ContainerRemoveOptions{Force: true}); err != nil && !errdefs.IsNotFound(err) {
			t.Errorf("cleanup container %s (%s): %v", name, shortContainerID(id), err)
		}
	})
	return name, id
}

func hasSkipped(skipped []SkippedRoute, id, reason string) bool {
	want := SkippedRoute{Container: shortContainerID(id), Reason: reason}
	for _, s := range skipped {
		if s == want {
			return true
		}
	}
	return false
}

func TestProxyBaseDomainRoutingIntegration(t *testing.T) {
	d := requireSharedAtlasEnv(t)
	defaultManager := requireDocker(t)
	requireCachedImage(t, defaultManager, atlasProxyImage)

	customCfg := Config{BaseDomain: integrationBaseDomain}
	if err := customCfg.validate(); err != nil {
		t.Fatalf("custom config: %v", err)
	}
	// Same guarded client as defaultManager; the guard closes it.
	customManager := &Manager{client: d.Client, cfg: customCfg}

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()

	requireRunningAtlasProxy(ctx, t, defaultManager)
	// Registered first so it runs last, after both apps are removed:
	// the shared proxy is left reconciled for the default base domain.
	registerFinalReconcile(t, defaultManager)

	appA, idA := deployBaseDomainApp(ctx, t, defaultManager, "m6-base-a")
	appB, idB := deployBaseDomainApp(ctx, t, customManager, "m6-base-b")

	hostA := appA + ".localhost"
	hostB := appB + "." + integrationBaseDomain

	// Custom base: only B is routed; A is skipped as a mismatch.
	custom, err := customManager.ReconcileProxyConfig(ctx)
	if err != nil {
		t.Fatalf("reconcile with custom base: %v", err)
	}
	if !hasSkipped(custom.Skipped, idA, skipHostnameMismatch) {
		t.Errorf("custom reconcile Skipped = %+v, want %s as %q", custom.Skipped, shortContainerID(idA), skipHostnameMismatch)
	}
	waitProxyStatus(ctx, t, hostB, http.StatusOK, 30*time.Second)
	waitProxyStatus(ctx, t, appB+".localhost", http.StatusNotFound, 30*time.Second)
	waitProxyStatus(ctx, t, hostA, http.StatusNotFound, 30*time.Second)
	waitProxyStatus(ctx, t, "unknown."+integrationBaseDomain, http.StatusNotFound, 30*time.Second)

	// Default base: only A is routed; B is skipped as a mismatch.
	def, err := defaultManager.ReconcileProxyConfig(ctx)
	if err != nil {
		t.Fatalf("reconcile with default base: %v", err)
	}
	if !def.Changed {
		t.Errorf("default reconcile = %+v, want Changed=true after the custom reconcile", def)
	}
	if !hasSkipped(def.Skipped, idB, skipHostnameMismatch) {
		t.Errorf("default reconcile Skipped = %+v, want %s as %q", def.Skipped, shortContainerID(idB), skipHostnameMismatch)
	}
	waitProxyStatus(ctx, t, hostA, http.StatusOK, 30*time.Second)
	waitProxyStatus(ctx, t, hostB, http.StatusNotFound, 30*time.Second)
}
