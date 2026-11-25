package docker

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"
	"github.com/rizkyagungnurbaskoro/atlas/internal/testenv"
)

// Redeploy and rollback (M9, ADR-0009). Shared tier: apps are deployed
// onto atlas-network, resolved and probed from the init-created
// atlas-proxy, and routed through it on 127.0.0.1:8080. The tests never
// stop or reconfigure the shared proxy, remove only the containers they
// created (by ID) and the volumes they generated, and finish with a
// default reconcile so the proxy no longer routes them.

const redeployMarker = "atlas-m9-marker"

// redeployTestSpec is a cached nginx app with one named volume.
func redeployTestSpec(app, volume string, hostPort uint16, version string) DeploySpec {
	return DeploySpec{
		Name:          app,
		Image:         atlasProxyImage,
		HostPort:      hostPort,
		ContainerPort: 80,
		MemoryMB:      128,
		CPUs:          0.5,
		Env:           map[string]string{"ATLAS_TEST_VERSION": version},
		Volumes:       []VolumeSpec{{Name: volume, ContainerPath: "/data"}},
	}
}

// removeVolumeAtCleanup removes the generated volume name at cleanup.
// Register it before the containers using it, so it runs after them.
func removeVolumeAtCleanup(t *testing.T, manager *Manager, name string) {
	t.Helper()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if _, err := manager.client.VolumeRemove(ctx, name, client.VolumeRemoveOptions{}); err != nil && !errdefs.IsNotFound(err) {
			t.Errorf("cleanup volume %s: %v", name, err)
		}
	})
}

// deployRedeployApp deploys version 1 of app, writes the marker file to
// its volume, and checks that the proxy serves it.
func deployRedeployApp(ctx context.Context, t *testing.T, manager *Manager, d *testenv.Daemon) (spec DeploySpec, volume, id string) {
	t.Helper()

	app := uniqueName(t, "m9-rd")
	volume = uniqueName(t, "m9-rd-vol")
	requireNamesUnused(ctx, t, manager, []string{app, previousName(app)}, []string{volume})

	registerFinalReconcile(t, manager)
	removeVolumeAtCleanup(t, manager, volume)

	spec = redeployTestSpec(app, volume, freeHostPort(t), "1")
	id, err := manager.DeployFromSpec(ctx, spec)
	if err != nil {
		t.Fatalf("deploy %s: %v", app, err)
	}
	removeContainerByID(t, manager, app, id)

	if got := manager.WaitForReady(ctx, id, ReadinessOptions{Port: 80, Timeout: 30 * time.Second}); !got.Ready() {
		t.Fatalf("version 1 readiness = %+v (err %v), want ready", got, got.Err)
	}
	if out, err := d.DockerCmd(ctx, t, "exec", id, "sh", "-c", "echo "+redeployMarker+" > /data/marker").CombinedOutput(); err != nil {
		t.Fatalf("write marker: %v: %s", err, out)
	}

	if _, err := manager.ReconcileProxyConfig(ctx); err != nil {
		t.Fatalf("reconcile after deploy: %v", err)
	}
	waitProxyStatus(ctx, t, app+".localhost", 200, 30*time.Second)

	return spec, volume, id
}

// requireMarker fails unless the container's /data/marker is intact.
func requireMarker(ctx context.Context, t *testing.T, d *testenv.Daemon, id string) {
	t.Helper()
	out, err := d.DockerCmd(ctx, t, "exec", id, "cat", "/data/marker").CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != redeployMarker {
		t.Fatalf("marker in %s = %q, %v; want %q", shortContainerID(id), out, err, redeployMarker)
	}
}

// requireContainerGone fails unless id no longer exists.
func requireContainerGone(ctx context.Context, t *testing.T, manager *Manager, id string) {
	t.Helper()
	_, err := manager.client.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
	if !errdefs.IsNotFound(err) {
		t.Fatalf("container %s: inspect error %v, want NotFound", shortContainerID(id), err)
	}
}

func hostPortOf(t *testing.T, manager *Manager, ctx context.Context, name string) string {
	t.Helper()
	c := inspectContainer(ctx, t, manager, name)
	bindings := c.HostConfig.PortBindings[network.MustParsePort("80/tcp")]
	if len(bindings) == 0 {
		t.Fatalf("%s has no 80/tcp host binding", name)
	}
	return bindings[0].HostPort
}

// proxyFetches reports whether atlas-proxy can resolve name through the
// Docker DNS and fetch http://name/ from it.
func proxyFetches(ctx context.Context, t *testing.T, d *testenv.Daemon, name string) bool {
	t.Helper()
	cmdCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	err := d.DockerCmd(cmdCtx, t, "exec", atlasProxyContainer,
		"wget", "-q", "-T", "3", "-O", "/dev/null", "http://"+name+"/").Run()
	return err == nil
}

func waitProxyFetch(ctx context.Context, t *testing.T, d *testenv.Daemon, name string, want bool) {
	t.Helper()
	waitCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	ok, _ := pollUntil(waitCtx, 500*time.Millisecond, func() (bool, string) {
		return proxyFetches(waitCtx, t, d, name) == want, ""
	})
	if !ok {
		t.Fatalf("atlas-proxy fetching http://%s/: want success=%v within 30s", name, want)
	}
}

// TestRedeployRenameDNSIntegration (IT0) pins the Docker behavior the
// design depends on: renaming a running container on atlas-network
// releases its old DNS name, and renaming it back makes the proxy reach
// it under <name> again, as a rollback does.
func TestRedeployRenameDNSIntegration(t *testing.T) {
	d := requireSharedAtlasEnv(t)
	manager := requireDocker(t)
	requireCachedImage(t, manager, atlasProxyImage)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	requireRunningAtlasProxy(ctx, t, manager)

	name, id := deployReadinessApp(ctx, t, manager, "m9-dns", 80)
	prev := previousName(name)
	requireNamesUnused(ctx, t, manager, []string{prev}, nil)

	waitProxyFetch(ctx, t, d, name, true)

	if _, err := manager.client.ContainerRename(ctx, id, client.ContainerRenameOptions{NewName: prev}); err != nil {
		t.Fatalf("rename %s to %s: %v", name, prev, err)
	}
	// The old name no longer reaches the renamed container, so a
	// candidate created as <name> takes it over. (Resolving the
	// underscore name itself is not relied on.)
	waitProxyFetch(ctx, t, d, name, false)

	if _, err := manager.client.ContainerRename(ctx, id, client.ContainerRenameOptions{NewName: name}); err != nil {
		t.Fatalf("rename %s back to %s: %v", prev, name, err)
	}
	waitProxyFetch(ctx, t, d, name, true)
}

// TestRedeployReplacesAppIntegration (IT1): an nginx redeploy with a new
// environment passes the gate and is committed; the volume and its data
// survive, the host port and route are unchanged, and nothing of the old
// version remains.
func TestRedeployReplacesAppIntegration(t *testing.T) {
	d := requireSharedAtlasEnv(t)
	manager := requireDocker(t)
	requireCachedImage(t, manager, atlasProxyImage)

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	requireRunningAtlasProxy(ctx, t, manager)

	spec, volume, oldID := deployRedeployApp(ctx, t, manager, d)
	app := spec.Name
	oldPort := hostPortOf(t, manager, ctx, app)
	oldNonce := inspectContainer(ctx, t, manager, app).Config.Labels[labelDeployID]

	next := redeployTestSpec(app, volume, spec.HostPort, "2")
	h, err := manager.BeginRedeploy(ctx, next, nil)
	if err != nil {
		t.Fatalf("BeginRedeploy: %v", err)
	}
	removeContainerByID(t, manager, app, h.CandidateID)

	if got := manager.WaitForReady(ctx, h.CandidateID, ReadinessOptions{Port: 80, Timeout: 30 * time.Second}); !got.Ready() {
		t.Fatalf("candidate readiness = %+v (err %v), want ready", got, got.Err)
	}
	if err := manager.CommitRedeploy(ctx, h); err != nil {
		t.Fatalf("CommitRedeploy: %v", err)
	}

	requireContainerGone(ctx, t, manager, oldID)
	requireContainerAbsent(ctx, t, manager, previousName(app))

	current := inspectContainer(ctx, t, manager, app)
	if current.ID != h.CandidateID {
		t.Fatalf("%s is %s, want the candidate %s", app, shortContainerID(current.ID), shortContainerID(h.CandidateID))
	}
	if nonce := current.Config.Labels[labelDeployID]; nonce == oldNonce || nonce != h.CandidateDeployID {
		t.Errorf("deploy ID = %q, want the new %q (old %q)", nonce, h.CandidateDeployID, oldNonce)
	}
	if got := hostPortOf(t, manager, ctx, app); got != oldPort {
		t.Errorf("host port = %s, want unchanged %s", got, oldPort)
	}
	if !slices.Contains(current.Config.Env, "ATLAS_TEST_VERSION=2") {
		t.Errorf("env = %q, want ATLAS_TEST_VERSION=2", current.Config.Env)
	}
	requireVolumeOwnedBy(ctx, t, manager, volume, app)
	requireMarker(ctx, t, d, h.CandidateID)

	if _, err := manager.ReconcileProxyConfig(ctx); err != nil {
		t.Fatalf("reconcile after redeploy: %v", err)
	}
	waitProxyStatus(ctx, t, app+".localhost", 200, 30*time.Second)

	requireNoIncompleteRedeploy(ctx, t, manager, app)
}

// TestRedeployRollbackOnFailedReadinessIntegration (IT2): a candidate
// that never answers on its route port fails the gate; the rollback
// restores the old container (same ID, running, serving) and its data.
func TestRedeployRollbackOnFailedReadinessIntegration(t *testing.T) {
	d := requireSharedAtlasEnv(t)
	manager := requireDocker(t)
	requireCachedImage(t, manager, atlasProxyImage)

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	requireRunningAtlasProxy(ctx, t, manager)

	spec, volume, oldID := deployRedeployApp(ctx, t, manager, d)
	app := spec.Name

	// nginx listens on 80 only; nothing answers on 8081.
	broken := redeployTestSpec(app, volume, spec.HostPort, "2")
	broken.ContainerPort = 8081
	h, err := manager.BeginRedeploy(ctx, broken, nil)
	if err != nil {
		t.Fatalf("BeginRedeploy: %v", err)
	}
	removeContainerByID(t, manager, app, h.CandidateID)

	got := manager.WaitForReady(ctx, h.CandidateID, ReadinessOptions{Port: 8081, Timeout: 4 * time.Second})
	if got.Ready() {
		t.Fatalf("candidate readiness = %+v, want not ready", got)
	}
	if err := manager.RollbackRedeploy(ctx, h, nil); err != nil {
		t.Fatalf("RollbackRedeploy: %v", err)
	}

	requireContainerGone(ctx, t, manager, h.CandidateID)
	requireContainerAbsent(ctx, t, manager, previousName(app))
	restored := inspectContainer(ctx, t, manager, app)
	if restored.ID != oldID || !restored.State.Running {
		t.Fatalf("%s = %s running=%v, want the old %s running", app, shortContainerID(restored.ID), restored.State.Running, shortContainerID(oldID))
	}
	requireVolumeOwnedBy(ctx, t, manager, volume, app)
	requireMarker(ctx, t, d, oldID)

	if got := manager.WaitForReady(ctx, oldID, ReadinessOptions{Port: 80, Timeout: 30 * time.Second}); !got.Ready() {
		t.Fatalf("restored readiness = %+v (err %v), want ready", got, got.Err)
	}
	if _, err := manager.ReconcileProxyConfig(ctx); err != nil {
		t.Fatalf("reconcile after rollback: %v", err)
	}
	waitProxyStatus(ctx, t, app+".localhost", 200, 30*time.Second)

	requireNoIncompleteRedeploy(ctx, t, manager, app)
}

// TestRedeployManualRollbackIntegration: a redeploy left uncommitted (as
// after a controller crash in D5) is reported by IncompleteRedeploys and
// restored by RollbackApp with the old ID running as the app.
func TestRedeployManualRollbackIntegration(t *testing.T) {
	d := requireSharedAtlasEnv(t)
	manager := requireDocker(t)
	requireCachedImage(t, manager, atlasProxyImage)

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	requireRunningAtlasProxy(ctx, t, manager)

	spec, volume, oldID := deployRedeployApp(ctx, t, manager, d)
	app := spec.Name

	h, err := manager.BeginRedeploy(ctx, redeployTestSpec(app, volume, spec.HostPort, "2"), nil)
	if err != nil {
		t.Fatalf("BeginRedeploy: %v", err)
	}
	removeContainerByID(t, manager, app, h.CandidateID)

	found, err := manager.IncompleteRedeploys(ctx)
	if err != nil {
		t.Fatalf("IncompleteRedeploys: %v", err)
	}
	var entry *IncompleteRedeploy
	for i := range found {
		if found[i].App == app {
			entry = &found[i]
		}
	}
	if entry == nil || entry.State != RedeployStateCandidateRunning ||
		entry.PreviousID != oldID || entry.CandidateID != h.CandidateID {
		t.Fatalf("IncompleteRedeploys entry for %s = %+v, want D5 (previous %s, candidate %s)",
			app, entry, shortContainerID(oldID), shortContainerID(h.CandidateID))
	}

	// A plain deploy is refused while the previous version exists.
	if _, err := manager.DeployFromSpec(ctx, redeployTestSpec(app, volume, spec.HostPort, "3")); err == nil {
		t.Fatal("deploy succeeded while the previous version exists")
	}

	result, err := manager.RollbackApp(ctx, app)
	if err != nil {
		t.Fatalf("RollbackApp: %v", err)
	}
	if result.ContainerID != oldID || result.RemovedContainerID != h.CandidateID {
		t.Errorf("RollbackApp = %+v, want old %s and removed %s", result, oldID, h.CandidateID)
	}

	requireContainerGone(ctx, t, manager, h.CandidateID)
	restored := inspectContainer(ctx, t, manager, app)
	if restored.ID != oldID || !restored.State.Running {
		t.Fatalf("%s = %s running=%v, want the old %s running", app, shortContainerID(restored.ID), restored.State.Running, shortContainerID(oldID))
	}
	requireMarker(ctx, t, d, oldID)
	requireNoIncompleteRedeploy(ctx, t, manager, app)
}

func requireNoIncompleteRedeploy(ctx context.Context, t *testing.T, manager *Manager, app string) {
	t.Helper()
	found, err := manager.IncompleteRedeploys(ctx)
	if err != nil {
		t.Fatalf("IncompleteRedeploys: %v", err)
	}
	for _, r := range found {
		if r.App == app {
			t.Fatalf("incomplete redeploy left for %s: %s", app, fmt.Sprintf("%+v", r))
		}
	}
}

// TestRedeployRefusesAnonymousVolumeIntegration: a managed app whose
// container has an image-style anonymous volume (Config.Volumes, not an
// Atlas named volume) is refused before anything changes. DeploySpec
// cannot declare one, so the container is created directly with the
// labels and runtime policy deploys use.
func TestRedeployRefusesAnonymousVolumeIntegration(t *testing.T) {
	requireSharedAtlasEnv(t)
	manager := requireDocker(t)
	requireCachedImage(t, manager, atlasProxyImage)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	requireRunningAtlasProxy(ctx, t, manager)

	name := uniqueName(t, "m9-anon")
	requireNamesUnused(ctx, t, manager, []string{name, previousName(name)}, nil)
	// The container carries route labels on atlas-network, so leave the
	// shared proxy reconciled once it is removed.
	registerFinalReconcile(t, manager)

	deployID, err := newDeployID()
	if err != nil {
		t.Fatal(err)
	}
	spec := DeploySpec{Name: name, Image: atlasProxyImage, HostPort: freeHostPort(t), ContainerPort: 80, MemoryMB: 128, CPUs: 0.5}
	port := network.MustParsePort("80/tcp")
	created, err := manager.client.ContainerCreate(ctx, client.ContainerCreateOptions{
		Name: name,
		Config: &container.Config{
			Image:        atlasProxyImage,
			Labels:       appContainerLabels(spec, deployID, manager.baseDomain()),
			ExposedPorts: network.PortSet{port: struct{}{}},
			Volumes:      map[string]struct{}{"/data": {}},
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
	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		// TEST-ONLY: RemoveVolumes removes the anonymous volume this
		// test's own container created (Docker never removes named
		// volumes this way). Production code never removes volumes.
		if _, err := manager.client.ContainerRemove(cleanupCtx, created.ID, client.ContainerRemoveOptions{
			Force:         true,
			RemoveVolumes: true,
		}); err != nil && !errdefs.IsNotFound(err) {
			t.Errorf("cleanup container %s (%s): %v", name, shortContainerID(created.ID), err)
		}
	})

	if _, err := manager.client.ContainerStart(ctx, created.ID, client.ContainerStartOptions{}); err != nil {
		t.Fatalf("start %s: %v", name, err)
	}

	before := inspectContainer(ctx, t, manager, name)
	hasAnonymous := false
	for _, mp := range before.Mounts {
		if mp.Type == mount.TypeVolume && mp.Destination == "/data" {
			hasAnonymous = true
		}
	}
	if !hasAnonymous {
		t.Fatalf("%s mounts = %+v, want an anonymous volume at /data (test setup)", name, before.Mounts)
	}

	_, err = manager.BeginRedeploy(ctx, spec, nil)
	if !errors.Is(err, ErrAnonymousVolume) || !errors.Is(err, ErrConflict) {
		t.Fatalf("BeginRedeploy error = %v, want ErrAnonymousVolume and ErrConflict", err)
	}

	// Nothing was renamed or stopped.
	after := inspectContainer(ctx, t, manager, name)
	if after.ID != created.ID || after.Name != "/"+name || !after.State.Running {
		t.Fatalf("%s after refusal = %s %s running=%v, want unchanged and running",
			name, shortContainerID(after.ID), after.Name, after.State.Running)
	}
	requireContainerAbsent(ctx, t, manager, previousName(name))
}
