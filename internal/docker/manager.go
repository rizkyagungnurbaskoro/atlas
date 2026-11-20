package docker

import (
	"context"
	"fmt"
	"net/netip"
	"sort"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"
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
}

// NewManager creates a Docker manager using the selected Docker endpoint.
func NewManager() (*Manager, error) {
	cli, err := NewClient()
	if err != nil {
		return nil, err
	}

	return &Manager{client: cli}, nil
}

// Close releases the Docker client resources.
func (m *Manager) Close() error {
	return m.client.Close()
}

// DeployApp creates and starts an Nginx container.

func (m *Manager) DeployApp(ctx context.Context) (string, error) {
	const (
		appName = "atlas-web"
		image   = "nginx:alpine"
	)

	// Step 1: Check whether the application already exists.
	_, err := m.client.ContainerInspect(
		ctx,
		appName,
		client.ContainerInspectOptions{},
	)

	if err == nil {
		return "", fmt.Errorf(
			"%w: application %s already exists",
			ErrConflict,
			appName,
		)
	}

	// Only continue when Docker confirms the container
	// does not exist. Other errors must not be ignored.
	if !errdefs.IsNotFound(err) {
		return "", fmt.Errorf("check existing application: %w", err)
	}

	// Step 2: Define the container configuration.
	port := network.MustParsePort("80/tcp")

	config := &container.Config{
		Image: image,
		Labels: map[string]string{
			"atlas.managed": "true",
			"atlas.app":     appName,
		},
		ExposedPorts: network.PortSet{
			port: struct{}{},
		},
	}

	hostConfig := &container.HostConfig{
		PortBindings: network.PortMap{
			port: []network.PortBinding{
				{
					HostIP:   netip.MustParseAddr("127.0.0.1"),
					HostPort: "8081",
				},
			},
		},
		Resources: container.Resources{
			Memory:   256 * 1024 * 1024,
			NanoCPUs: 500_000_000,
		},
	}

	// Step 3: Create the container.
	result, err := m.client.ContainerCreate(
		ctx,
		client.ContainerCreateOptions{
			Name:       appName,
			Config:     config,
			HostConfig: hostConfig,
		},
	)
	if err != nil {

		// Check whether the deployment was canceled after
		// the container was successfully created.
		if ctxErr := ctx.Err(); ctxErr != nil {

			// Use an independent context because the original
			// deployment context is already canceled.
			cleanupCtx, cleanupCancel := context.WithTimeout(
				context.Background(),
				10*time.Second,
			)
			defer cleanupCancel()

			// Remove only the container created by this deployment.
			_, cleanupErr := m.client.ContainerRemove(
				cleanupCtx,
				result.ID,
				client.ContainerRemoveOptions{
					Force: true,
				},
			)

			if cleanupErr != nil {
				return "", fmt.Errorf(
					"deployment interrupted after container creation: %w; cleanup of %s failed: %v",
					ctxErr,
					result.ID,
					cleanupErr,
				)
			}

			return "", fmt.Errorf(
				"deployment interrupted after container creation: %w (container %s removed)",
				ctxErr,
				result.ID,
			)
		}

	}

	// Step 4: Start the container.

	_, err = m.client.ContainerStart(
		ctx,
		result.ID,
		client.ContainerStartOptions{},
	)
	if err != nil {
		// Use a separate context so cleanup can still run
		// if the deployment request was canceled.
		cleanupCtx, cancel := context.WithTimeout(
			context.Background(),
			10*time.Second,
		)
		defer cancel()

		// Remove only the container created by this deployment.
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

	return result.ID, nil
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
			return fmt.Errorf("%w: %s", ErrNotFound, containerID)
		}

		return fmt.Errorf("inspect container: %w", err)
	}

	if result.Container.Config == nil ||
		result.Container.Config.Labels["atlas.managed"] != "true" {
		return ErrUnmanaged
	}

	_, err = m.client.ContainerStop(
		ctx,
		containerID,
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
			return fmt.Errorf("%w: %s", ErrNotFound, containerID)
		}

		return fmt.Errorf("inspect container: %w", err)
	}

	if result.Container.Config == nil ||
		result.Container.Config.Labels["atlas.managed"] != "true" {
		return ErrUnmanaged
	}

	_, err = m.client.ContainerStart(
		ctx,
		containerID,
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
			return fmt.Errorf("%w: %s", ErrNotFound, containerID)
		}

		return fmt.Errorf("inspect container: %w", err)
	}

	// Only allow Atlas-managed containers.
	if result.Container.Config == nil ||
		result.Container.Config.Labels["atlas.managed"] != "true" {
		return ErrUnmanaged
	}

	// Restart the container.
	_, err = m.client.ContainerRestart(
		ctx,
		containerID,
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
			return fmt.Errorf("%w: %s", ErrNotFound, containerID)
		}

		return fmt.Errorf("inspect container: %w", err)
	}

	// Only delete Atlas-managed containers.
	if result.Container.Config == nil ||
		result.Container.Config.Labels["atlas.managed"] != "true" {
		return ErrUnmanaged
	}

	// Refuse to delete running containers.
	if result.Container.State == nil {
		return fmt.Errorf("container state unavailable")
	}

	if result.Container.State.Running {
		return fmt.Errorf("%w: stop the application before deleting it", ErrConflict)
	}

	// Remove the stopped container.
	_, err = m.client.ContainerRemove(
		ctx,
		containerID,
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

	// Step 2: Check whether the application already exists.
	_, err := m.client.ContainerInspect(
		ctx,
		spec.Name,
		client.ContainerInspectOptions{},
	)

	if err == nil {
		return "", fmt.Errorf(
			"%w: application %s already exists",
			ErrConflict,
			spec.Name,
		)
	}

	if !errdefs.IsNotFound(err) {
		return "", fmt.Errorf("check existing application: %w", err)
	}

	// Step 3: Ensure the Docker image is available.
	if err := m.ensureImageWithProgress(
		ctx,
		spec.Image,
		reporter,
	); err != nil {
		return "", fmt.Errorf("prepare image: %w", err)
	}

	// Ensure the shared Atlas network exists before the container
	// is created, so a network failure cannot orphan a container.
	if err := m.ensureAtlasNetwork(ctx); err != nil {
		return "", fmt.Errorf(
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
			return "", fmt.Errorf("prepare volume: %w", err)
		}
	}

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
		Image: spec.Image,
		Env:   envVars,
		Labels: map[string]string{
			"atlas.managed":        "true",
			"atlas.route.hostname": spec.Name + ".localhost",
			"atlas.route.port":     fmt.Sprintf("%d", spec.ContainerPort),
		},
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
		if c.Labels["atlas.managed"] != "true" {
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
