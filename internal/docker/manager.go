package docker

import (
	"context"
	"fmt"
	"net/netip"
	"sort"
	"strings"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"
	"github.com/rizkyagungnurbaskoro/atlas/internal/appaddr"
)

type App struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Image  string `json:"image"`
	State  string `json:"state"`
	Status string `json:"status"`
}

type Manager struct {
	client *client.Client
	cfg    Config
	// readinessTiming overrides the readiness clock and intervals in
	// tests; nil selects the defaults.
	readinessTiming *readinessTiming
	// stopSettle overrides defaultStopSettleTimeout in tests; zero
	// selects the default.
	stopSettle time.Duration
}

// Config selects where applications are reached. The zero value of
// each field selects the default, so Config{} behaves exactly like
// NewManager.
type Config struct {
	// BaseDomain is the domain application hostnames are built from
	// (<name>.<BaseDomain>). Empty means appaddr.DefaultBaseDomain.
	BaseDomain string
	// ProxyAddr is the loopback host address atlas-proxy publishes
	// 80/tcp on. The zero value means appaddr.DefaultProxyAddr.
	ProxyAddr netip.AddrPort
}

// NewManager creates a Docker manager using the selected Docker endpoint
// and the default configuration.
func NewManager() (*Manager, error) {
	return NewManagerWithConfig(Config{})
}

// NewManagerWithConfig creates a Docker manager using the selected Docker
// endpoint and cfg. A non-empty BaseDomain must satisfy
// appaddr.ValidBaseDomain, and a non-zero ProxyAddr must be 127.0.0.1 or
// ::1 with a non-zero port; otherwise an error is returned before Docker
// is contacted. Errors never contain the configured values.
func NewManagerWithConfig(cfg Config) (*Manager, error) {
	if err := cfg.validate(); err != nil {
		return nil, err
	}

	cli, err := NewClient()
	if err != nil {
		return nil, err
	}

	return &Manager{client: cli, cfg: cfg}, nil
}

// validate checks the non-zero fields of cfg. Errors never contain the
// configured values.
func (cfg Config) validate() error {
	if cfg.BaseDomain != "" && !appaddr.ValidBaseDomain(cfg.BaseDomain) {
		return fmt.Errorf("invalid base domain: see %s in docs/runtime.md", appaddr.EnvBaseDomain)
	}

	if cfg.ProxyAddr != (netip.AddrPort{}) && !validProxyAddr(cfg.ProxyAddr) {
		return fmt.Errorf("invalid proxy address: must be 127.0.0.1 or ::1 with a port 1-65535")
	}

	return nil
}

// validProxyAddr reports whether addr is a loopback address Atlas may
// publish the proxy on: exactly 127.0.0.1 or ::1 (no zone, no
// IPv4-mapped form) with a non-zero port.
func validProxyAddr(addr netip.AddrPort) bool {
	ip := addr.Addr()
	return addr.Port() != 0 &&
		(ip == netip.AddrFrom4([4]byte{127, 0, 0, 1}) || ip == netip.IPv6Loopback())
}

// baseDomain returns the configured base domain, or the default when
// none is configured (including a Manager built directly in tests).
func (m *Manager) baseDomain() string {
	if m.cfg.BaseDomain == "" {
		return appaddr.DefaultBaseDomain
	}
	return m.cfg.BaseDomain
}

// Close releases the Docker client resources.
func (m *Manager) Close() error {
	return m.client.Close()
}

// refusePreviousByOtherReference refuses a lifecycle mutation of a
// <app>_previous container addressed by anything but that exact name
// (a full ID or an ID prefix). The exact name is locked by the
// controller for the application; an ID is not, so it could otherwise
// remove or restart the previous version while a redeploy is in
// progress (docs/adr/0009-redeploy-rollback.md, I5).
func refusePreviousByOtherReference(ref string, c container.InspectResponse) error {
	if previousNamePattern.MatchString(c.Name) && "/"+ref != c.Name {
		return fmt.Errorf("%w: %w", ErrConflict, ErrPreviousByNameOnly)
	}
	return nil
}

// refuseSecondRunningVersion enforces ADR-0009 I1 for start and restart
// of the inspected container c: <app>_previous may not run while a
// container named <app> exists (a rollback is the supported way back),
// and <app> may not run while an Atlas-managed <app>_previous is running.
// Names are compared exactly, because Docker may resolve <app> as an ID
// prefix of an unrelated container.
func (m *Manager) refuseSecondRunningVersion(ctx context.Context, c container.InspectResponse) error {
	if match := previousNamePattern.FindStringSubmatch(c.Name); match != nil {
		app := match[1]
		current, found, err := m.inspectContainer(ctx, app)
		if err != nil {
			return fmt.Errorf("check current version: %w", err)
		}
		if found && current.Name == "/"+app {
			return fmt.Errorf("%w: %w: application %s", ErrConflict, ErrTwoVersions, app)
		}
		return nil
	}

	app := strings.TrimPrefix(c.Name, "/")
	if !appNamePattern.MatchString(app) {
		return nil
	}
	prev, found, err := m.inspectContainer(ctx, previousName(app))
	if err != nil {
		return fmt.Errorf("check previous version: %w", err)
	}
	if found && prev.Name == "/"+previousName(app) &&
		prev.Config != nil && prev.Config.Labels[labelManaged] == "true" &&
		prev.State != nil && prev.State.Running {
		return fmt.Errorf("%w: %w: application %s", ErrConflict, ErrTwoVersions, app)
	}
	return nil
}

// StopApp stops an Atlas-managed container.
func (m *Manager) StopApp(ctx context.Context, containerID string) error {
	if containerID == "" {
		return fmt.Errorf("container ID cannot be empty")
	}

	result, err := m.client.ContainerInspect(
		ctx,
		containerID,
		client.ContainerInspectOptions{},
	)
	if err != nil {
		if errdefs.IsNotFound(err) {
			return fmt.Errorf("%w: %q", ErrNotFound, containerID)
		}

		return fmt.Errorf("inspect container: %w", err)
	}

	if result.Container.Config == nil ||
		result.Container.Config.Labels[labelManaged] != "true" {
		return ErrUnmanaged
	}

	if err := refusePreviousByOtherReference(containerID, result.Container); err != nil {
		return err
	}

	// Act on the inspected ID, never the caller's reference: Docker
	// resolves a reference by ID, then name, then ID prefix, so the raw
	// reference could select a different container than the one checked.
	_, err = m.client.ContainerStop(
		ctx,
		result.Container.ID,
		client.ContainerStopOptions{},
	)
	if err != nil {
		return fmt.Errorf("stop container: %w", err)
	}

	return nil
}

// StartApp starts an existing Atlas-managed container.
func (m *Manager) StartApp(ctx context.Context, containerID string) error {
	if containerID == "" {
		return fmt.Errorf("container ID cannot be empty")
	}

	result, err := m.client.ContainerInspect(
		ctx,
		containerID,
		client.ContainerInspectOptions{},
	)
	if err != nil {
		if errdefs.IsNotFound(err) {
			return fmt.Errorf("%w: %q", ErrNotFound, containerID)
		}

		return fmt.Errorf("inspect container: %w", err)
	}

	if result.Container.Config == nil ||
		result.Container.Config.Labels[labelManaged] != "true" {
		return ErrUnmanaged
	}

	if err := refusePreviousByOtherReference(containerID, result.Container); err != nil {
		return err
	}

	if err := m.refuseSecondRunningVersion(ctx, result.Container); err != nil {
		return err
	}

	// Act on the inspected ID, never the caller's reference (see StopApp).
	_, err = m.client.ContainerStart(
		ctx,
		result.Container.ID,
		client.ContainerStartOptions{},
	)
	if err != nil {
		return fmt.Errorf("start container: %w", err)
	}

	return nil
}

func (m *Manager) RestartApp(ctx context.Context, containerID string) error {
	if containerID == "" {
		return fmt.Errorf("container ID cannot be empty")
	}

	// Inspect the container before restarting.
	result, err := m.client.ContainerInspect(
		ctx,
		containerID,
		client.ContainerInspectOptions{},
	)
	if err != nil {
		if errdefs.IsNotFound(err) {
			return fmt.Errorf("%w: %q", ErrNotFound, containerID)
		}

		return fmt.Errorf("inspect container: %w", err)
	}

	// Only allow Atlas-managed containers.
	if result.Container.Config == nil ||
		result.Container.Config.Labels[labelManaged] != "true" {
		return ErrUnmanaged
	}

	if err := refusePreviousByOtherReference(containerID, result.Container); err != nil {
		return err
	}

	// A restart starts a stopped container, so it is held to I1 too.
	if err := m.refuseSecondRunningVersion(ctx, result.Container); err != nil {
		return err
	}

	// Act on the inspected ID, never the caller's reference (see StopApp).
	_, err = m.client.ContainerRestart(
		ctx,
		result.Container.ID,
		client.ContainerRestartOptions{},
	)
	if err != nil {
		return fmt.Errorf("restart container: %w", err)
	}

	return nil
}

func (m *Manager) DeleteApp(ctx context.Context, containerID string) error {
	if containerID == "" {
		return fmt.Errorf("container ID cannot be empty")
	}

	// Inspect the container.
	result, err := m.client.ContainerInspect(
		ctx,
		containerID,
		client.ContainerInspectOptions{},
	)
	if err != nil {
		if errdefs.IsNotFound(err) {
			return fmt.Errorf("%w: %q", ErrNotFound, containerID)
		}

		return fmt.Errorf("inspect container: %w", err)
	}

	// Only delete Atlas-managed containers.
	if result.Container.Config == nil ||
		result.Container.Config.Labels[labelManaged] != "true" {
		return ErrUnmanaged
	}

	if err := refusePreviousByOtherReference(containerID, result.Container); err != nil {
		return err
	}

	// Refuse to delete running containers.
	if result.Container.State == nil {
		return fmt.Errorf("container state unavailable")
	}

	if result.Container.State.Running {
		return fmt.Errorf("%w: stop the application before deleting it", ErrConflict)
	}

	// Remove the stopped container by its inspected ID (see StopApp).
	_, err = m.client.ContainerRemove(
		ctx,
		result.Container.ID,
		client.ContainerRemoveOptions{
			Force: false,
		},
	)
	if err != nil {
		return fmt.Errorf("remove container: %w", err)
	}

	return nil
}

// DeployFromSpec preserves the existing deployment API.
func (m *Manager) DeployFromSpec(
	ctx context.Context,
	spec DeploySpec,
) (string, error) {
	return m.DeployFromSpecWithProgress(ctx, spec, nil)
}

// DeployFromSpecWithProgress deploys an application
// and optionally reports progress.

func (m *Manager) DeployFromSpecWithProgress(
	ctx context.Context,
	spec DeploySpec,
	reporter ProgressReporter,
) (string, error) {

	// Step 1: Validate the deployment specification.
	if err := spec.Validate(); err != nil {
		return "", fmt.Errorf("invalid deployment: %w", err)
	}

	// Every deploy call gets its own identity, recorded on the container,
	// so cleanup can tell this deploy's container from anyone else's.
	deployID, err := newDeployID()
	if err != nil {
		return "", err
	}

	// Step 2: Check whether the application already exists.
	existing, err := m.client.ContainerInspect(
		ctx,
		spec.Name,
		client.ContainerInspectOptions{},
	)

	// Docker also resolves a reference by ID prefix, so a short hex name
	// can return another container; only the exact name is a conflict.
	if err == nil && existing.Container.Name == "/"+spec.Name {
		return "", fmt.Errorf(
			"%w: application %s already exists",
			ErrConflict,
			spec.Name,
		)
	}

	if err != nil && !errdefs.IsNotFound(err) {
		return "", fmt.Errorf("check existing application: %w", err)
	}

	// An Atlas-managed <name>_previous means a redeploy of this name is
	// incomplete; a fresh deploy would hide the version it keeps.
	if err := m.refuseManagedPrevious(ctx, spec.Name); err != nil {
		return "", err
	}

	if err := m.prepareDeploy(ctx, spec, reporter); err != nil {
		return "", err
	}

	return m.createAndStartApp(ctx, spec, deployID, reporter)
}

// prepareDeploy makes everything the application container depends on
// available before it is created: the image, the shared Atlas network,
// and the application's named volumes. Doing this first means none of
// these failures can orphan a container. spec must already be valid.
func (m *Manager) prepareDeploy(
	ctx context.Context,
	spec DeploySpec,
	reporter ProgressReporter,
) error {
	// Step 3: Ensure the Docker image is available.
	if err := m.ensureImageWithProgress(
		ctx,
		spec.Image,
		reporter,
	); err != nil {
		return fmt.Errorf("prepare image: %w", err)
	}

	// Ensure the shared Atlas network exists before the container
	// is created, so a network failure cannot orphan a container.
	if err := m.ensureAtlasNetwork(ctx); err != nil {
		return fmt.Errorf(
			"prepare Atlas network: %w",
			err,
		)
	}

	// Ensure every named volume exists and is owned by this application
	// before the container is created, so a foreign or unmanaged volume
	// is never mounted. Volumes are never relabeled or removed here.
	prepared := make(map[string]bool, len(spec.Volumes))

	for _, volume := range spec.Volumes {
		if prepared[volume.Name] {
			continue
		}
		prepared[volume.Name] = true

		reportProgress(
			reporter,
			"volume",
			"Preparing volume: "+volume.Name,
		)

		if err := m.ensureAppVolume(ctx, spec.Name, volume.Name); err != nil {
			return fmt.Errorf("prepare volume: %w", err)
		}
	}

	return nil
}

// createAndStartApp creates the application container named spec.Name,
// labeled with deployID, and starts it, returning the container ID. A
// container left behind by a failed create is removed only if it carries
// deployID; a container that fails to start is force-removed by its ID.
// prepareDeploy must have succeeded first.
func (m *Manager) createAndStartApp(
	ctx context.Context,
	spec DeploySpec,
	deployID string,
	reporter ProgressReporter,
) (string, error) {
	// Configure the application's container port.
	port := network.MustParsePort(
		fmt.Sprintf("%d/tcp", spec.ContainerPort),
	)

	// Convert environment variables to Docker's KEY=VALUE format.
	var envVars []string

	for key, value := range spec.Env {
		envVars = append(envVars, key+"="+value)
	}

	// Ensure deterministic ordering.
	sort.Strings(envVars)

	config := &container.Config{
		Image:  spec.Image,
		Env:    envVars,
		Labels: appContainerLabels(spec, deployID, m.baseDomain()),
		ExposedPorts: network.PortSet{
			port: struct{}{},
		},
	}

	// Convert Atlas volumes into Docker mount configurations.
	var mounts []mount.Mount

	for _, volume := range spec.Volumes {
		mounts = append(mounts, mount.Mount{
			Type:     mount.TypeVolume,
			Source:   volume.Name,
			Target:   volume.ContainerPath,
			ReadOnly: volume.ReadOnly,
			// Defense in depth: if Docker auto-creates the volume at
			// container create, it still carries the owner labels.
			VolumeOptions: &mount.VolumeOptions{
				Labels: volumeOwnerLabels(spec.Name),
			},
		})
	}

	// Configure networking and resource limits.

	// Configure networking, storage, and resource limits.
	hostConfig := &container.HostConfig{
		Mounts:      mounts,
		NetworkMode: container.NetworkMode(atlasNetworkName),

		PortBindings: network.PortMap{
			port: []network.PortBinding{
				{
					HostIP: netip.MustParseAddr("127.0.0.1"),
					HostPort: fmt.Sprintf(
						"%d",
						spec.HostPort,
					),
				},
			},
		},

		Resources: container.Resources{
			Memory:   spec.MemoryMB * 1024 * 1024,
			NanoCPUs: int64(spec.CPUs * 1_000_000_000),
		},

		// Survive crashes and daemon/host restarts; bound log growth.
		RestartPolicy: runtimeRestartPolicy(),
		LogConfig:     runtimeLogConfig(),
	}

	// Drop capabilities, forbid privilege gain, bound tasks, and
	// disable swap beyond the memory limit (docs/runtime.md). Applies
	// to first deploys and redeploy candidates alike.
	applyAppHardening(hostConfig)

	reportProgress(
		reporter,
		"container",
		"Creating container: "+spec.Name,
	)

	// Create the container.
	result, err := m.client.ContainerCreate(
		ctx,
		client.ContainerCreateOptions{

			NetworkingConfig: &network.NetworkingConfig{
				EndpointsConfig: map[string]*network.EndpointSettings{
					atlasNetworkName: {},
				},
			},

			Name:       spec.Name,
			Config:     config,
			HostConfig: hostConfig,
		},
	)
	if err != nil {
		if errdefs.IsConflict(err) {
			return "", fmt.Errorf(
				"%w: application %s already exists",
				ErrConflict,
				spec.Name,
			)
		}
		reportProgress(
			reporter,
			"container",
			"Starting container: "+spec.Name,
		)

		// The daemon may have created the container even though the
		// request failed (typically a canceled deploy context). Remove it
		// only if it carries this deploy's identity.
		removedID, cleanupErr := m.removeInFlightContainer(ctx, spec.Name, deployID)
		switch {
		case cleanupErr != nil:
			return "", fmt.Errorf(
				"create container: %w; cleanup check failed: %v",
				err,
				cleanupErr,
			)
		case removedID != "":
			return "", fmt.Errorf(
				"create container: %w (orphaned container %s removed)",
				err,
				removedID,
			)
		}

		return "", fmt.Errorf("create container: %w", err)
	}

	// Docker successfully created the container.
	reportProgress(
		reporter,
		"container",
		"Container created: "+spec.Name,
	)

	// Start the container.
	_, err = m.client.ContainerStart(
		ctx,
		result.ID,
		client.ContainerStartOptions{},
	)
	reportProgress(
		reporter,
		"container",
		"Starting container: "+spec.Name,
	)

	if err != nil {
		// Clean up if the container fails to start.
		cleanupCtx, cancel := context.WithTimeout(
			context.Background(),
			10*time.Second,
		)
		defer cancel()

		_, cleanupErr := m.client.ContainerRemove(
			cleanupCtx,
			result.ID,
			client.ContainerRemoveOptions{
				Force: true,
			},
		)

		if cleanupErr != nil {
			return "", fmt.Errorf(
				"start container %s: %w; cleanup failed: %v",
				result.ID,
				err,
				cleanupErr,
			)
		}

		return "", fmt.Errorf(
			"start container %s: %w (created container removed)",
			result.ID,
			err,
		)
	}

	reportProgress(
		reporter,
		"container",
		"Container started: "+spec.Name,
	)

	return result.ID, nil
}

// ListApps returns only Atlas-managed containers.
func (m *Manager) ListApps(ctx context.Context) ([]App, error) {
	result, err := m.client.ContainerList(
		ctx,
		client.ContainerListOptions{
			All: true,
		},
	)
	if err != nil {
		return nil, fmt.Errorf("list Docker containers: %w", err)
	}

	apps := make([]App, 0)

	for _, c := range result.Items {
		if c.Labels[labelManaged] != "true" {
			continue
		}

		name := ""
		if len(c.Names) > 0 {
			name = c.Names[0]
		}

		apps = append(apps, App{
			ID:     c.ID,
			Name:   name,
			Image:  c.Image,
			State:  string(c.State),
			Status: c.Status,
		})
	}

	return apps, nil
}
