package docker

import (
	"context"
	"testing"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"
)

// Application readiness (M8, ADR-0008). Shared tier: the probe runs nc
// inside the init-created atlas-proxy against apps on atlas-network.
// These tests never stop or reconfigure the shared proxy, and remove
// only the containers they created, by ID.

// removeContainerByID registers forced removal of id at cleanup.
func removeContainerByID(t *testing.T, manager *Manager, name, id string) {
	t.Helper()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if _, err := manager.client.ContainerRemove(ctx, id, client.ContainerRemoveOptions{Force: true}); err != nil && !errdefs.IsNotFound(err) {
			t.Errorf("cleanup container %s (%s): %v", name, shortContainerID(id), err)
		}
	})
}

// deployReadinessApp deploys cached pinned nginx alpine (atlasProxyImage) under a unique
// name with the given container port (nginx listens on 80 only).
func deployReadinessApp(ctx context.Context, t *testing.T, manager *Manager, base string, containerPort uint16) (string, string) {
	t.Helper()
	name := uniqueName(t, base)
	requireNamesUnused(ctx, t, manager, []string{name}, nil)

	id, err := manager.DeployFromSpec(ctx, DeploySpec{
		Name:          name,
		Image:         atlasProxyImage,
		HostPort:      freeHostPort(t),
		ContainerPort: containerPort,
		MemoryMB:      128,
		CPUs:          0.5,
	})
	if err != nil {
		t.Fatalf("deploy %s: %v", name, err)
	}
	removeContainerByID(t, manager, name, id)
	return name, id
}

func TestReadinessReadyIntegration(t *testing.T) {
	requireSharedAtlasEnv(t)
	manager := requireDocker(t)
	requireCachedImage(t, manager, atlasProxyImage)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	requireRunningAtlasProxy(ctx, t, manager)

	_, id := deployReadinessApp(ctx, t, manager, "m8-ready", 80)

	// Explicit port (as the deploy path passes it).
	got := manager.WaitForReady(ctx, id, ReadinessOptions{Port: 80, Timeout: 15 * time.Second})
	if !got.Ready() {
		t.Fatalf("WaitForReady = %+v (err %v), want ready", got, got.Err)
	}
	if got.Elapsed > 15*time.Second {
		t.Errorf("ready after %s, want within 15s", got.Elapsed)
	}

	// Port derived from the validated route labels (start/restart).
	if got := manager.WaitForReady(ctx, id, ReadinessOptions{Timeout: 15 * time.Second}); !got.Ready() {
		t.Fatalf("WaitForReady with derived port = %+v (err %v), want ready", got, got.Err)
	}

	// A configured path that answers 404 is not ready.
	got = manager.WaitForReady(ctx, id, ReadinessOptions{Path: "/atlas-readiness-missing", Timeout: 6 * time.Second})
	if got.Status != ReadinessNotReady || got.Reason != ReadinessReasonHTTPStatus || got.HTTPStatus != 404 {
		t.Fatalf("WaitForReady on a missing path = %+v (err %v), want not_ready http_status 404", got, got.Err)
	}
}

func TestReadinessCrashingAppIntegration(t *testing.T) {
	requireSharedAtlasEnv(t)
	manager := requireDocker(t)
	requireCachedImage(t, manager, atlasProxyImage)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	requireRunningAtlasProxy(ctx, t, manager)

	name := uniqueName(t, "m8-crash")
	requireNamesUnused(ctx, t, manager, []string{name}, nil)

	// A managed app whose command exits 1, with the runtime restart
	// policy deploys use. DeploySpec has no command field, so the
	// container is created directly with the same labels and network.
	deployID, err := newDeployID()
	if err != nil {
		t.Fatal(err)
	}
	spec := DeploySpec{Name: name, Image: atlasProxyImage, ContainerPort: 80}
	port := network.MustParsePort("80/tcp")
	created, err := manager.client.ContainerCreate(ctx, client.ContainerCreateOptions{
		Name: name,
		Config: &container.Config{
			Image:        atlasProxyImage,
			Cmd:          []string{"sh", "-c", "exit 1"},
			Labels:       appContainerLabels(spec, deployID, manager.baseDomain()),
			ExposedPorts: network.PortSet{port: struct{}{}},
		},
		HostConfig: &container.HostConfig{
			NetworkMode:   container.NetworkMode(atlasNetworkName),
			RestartPolicy: runtimeRestartPolicy(),
			LogConfig:     runtimeLogConfig(),
			Resources:     container.Resources{Memory: 128 * 1024 * 1024},
		},
		NetworkingConfig: &network.NetworkingConfig{
			EndpointsConfig: map[string]*network.EndpointSettings{atlasNetworkName: {}},
		},
	})
	if err != nil {
		t.Fatalf("create %s: %v", name, err)
	}
	removeContainerByID(t, manager, name, created.ID)

	if _, err := manager.client.ContainerStart(ctx, created.ID, client.ContainerStartOptions{}); err != nil {
		t.Fatalf("start %s: %v", name, err)
	}

	got := manager.WaitForReady(ctx, created.ID, ReadinessOptions{Port: 80, Timeout: 15 * time.Second})
	if got.Status != ReadinessNotReady ||
		(got.Reason != ReadinessReasonExited && got.Reason != ReadinessReasonRestarting) {
		t.Fatalf("WaitForReady = %+v (err %v), want not_ready exited or restarting", got, got.Err)
	}
	if got.Reason == ReadinessReasonExited && got.ExitCode != 1 {
		t.Errorf("exit code = %d, want 1", got.ExitCode)
	}

	// Readiness is read-only: the container still exists afterwards.
	if _, err := manager.client.ContainerInspect(ctx, created.ID, client.ContainerInspectOptions{}); err != nil {
		t.Fatalf("container %s after readiness: %v (readiness must not remove it)", shortContainerID(created.ID), err)
	}
}

func TestReadinessNoListenerIntegration(t *testing.T) {
	requireSharedAtlasEnv(t)
	manager := requireDocker(t)
	requireCachedImage(t, manager, atlasProxyImage)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	requireRunningAtlasProxy(ctx, t, manager)

	// nginx listens on 80; nothing listens on 8081.
	_, id := deployReadinessApp(ctx, t, manager, "m8-nolisten", 8081)

	got := manager.WaitForReady(ctx, id, ReadinessOptions{Port: 8081, Timeout: 8 * time.Second})
	if got.Status != ReadinessNotReady || got.Reason != ReadinessReasonTimeout {
		t.Fatalf("WaitForReady = %+v (err %v), want not_ready timeout", got, got.Err)
	}
	if got.Elapsed < 8*time.Second {
		t.Errorf("gave up after %s, want the full 8s", got.Elapsed)
	}

	// The container is untouched and still running.
	inspected, err := manager.client.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
	if err != nil || inspected.Container.State == nil || !inspected.Container.State.Running {
		t.Fatalf("container after readiness = %+v, %v; want it still running", inspected.Container.State, err)
	}
}
