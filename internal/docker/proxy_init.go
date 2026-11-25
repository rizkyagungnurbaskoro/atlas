package docker

import (
	"context"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strings"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"
)

// ProxyStatus describes the current Atlas proxy state.
type ProxyStatus struct {
	Exists  bool
	Running bool
	Image   string
	// Warnings lists non-fatal upgrade notices for an existing proxy
	// (legacy image, missing runtime hardening). atlas init prints them.
	Warnings []string
}

// InspectAtlasProxy checks whether the Atlas proxy exists.
// This method is read-only.
func (m *Manager) InspectAtlasProxy(
	ctx context.Context,
) (ProxyStatus, error) {
	result, err := m.client.ContainerInspect(
		ctx,
		atlasProxyContainer,
		client.ContainerInspectOptions{},
	)

	if err != nil {
		if errdefs.IsNotFound(err) {
			return ProxyStatus{Exists: false}, nil
		}

		return ProxyStatus{}, fmt.Errorf(
			"inspect Atlas proxy: %w", err,
		)
	}

	if result.Container.State == nil {
		return ProxyStatus{}, fmt.Errorf(
			"Atlas proxy has no container state",
		)
	}

	if result.Container.Config == nil {
		return ProxyStatus{}, fmt.Errorf(
			"Atlas proxy has no container configuration",
		)
	}

	return ProxyStatus{
		Exists:   true,
		Running:  result.Container.State.Running,
		Image:    result.Container.Config.Image,
		Warnings: proxyWarnings(result.Container),
	}, nil
}

// proxyWarnings returns the upgrade warnings for an existing Atlas
// proxy: a legacy (unpinned) image, or a container created before
// runtime hardening. Neither makes the proxy invalid; adopting either
// requires recreating it (docs/runtime.md). A container that is not
// labeled atlas.proxy=true gets no warnings: validation refuses it.
func proxyWarnings(c container.InspectResponse) []string {
	if c.Config == nil || c.Config.Labels["atlas.proxy"] != "true" {
		return nil
	}

	var warnings []string
	// Any other image is refused by validation, not warned about.
	if isLegacyProxyImage(c.Config.Image) {
		warnings = append(warnings, fmt.Sprintf(
			"%s uses the legacy image %q, not the pinned %q; recreate it to adopt the pin (see docs/runtime.md, \"Recreating the proxy\")",
			atlasProxyContainer, c.Config.Image, atlasProxyImage,
		))
	}
	if gaps := proxyHardeningGaps(c.HostConfig); len(gaps) > 0 {
		warnings = append(warnings, fmt.Sprintf(
			"%s was created without runtime hardening (missing: %s); recreate it to adopt (see docs/runtime.md, \"Recreating the proxy\")",
			atlasProxyContainer, strings.Join(gaps, ", "),
		))
	}
	return warnings
}

// CreateAtlasProxy creates the Atlas Nginx proxy container.

// proxyContainerExists checks whether a named Docker
// container already exists.
//
// This helper is read-only and supports isolated testing
// without depending on the production proxy name.
func (m *Manager) proxyContainerExists(
	ctx context.Context,
	name string,
) (bool, error) {
	if name == "" {
		return false, fmt.Errorf("proxy container name cannot be empty")
	}

	_, err := m.client.ContainerInspect(
		ctx,
		name,
		client.ContainerInspectOptions{},
	)

	if err == nil {
		return true, nil
	}

	if errdefs.IsNotFound(err) {
		return false, nil
	}

	return false, fmt.Errorf(
		"inspect proxy container %q: %w",
		name,
		err,
	)
}

// The container is created but not started. Existing containers
// are never replaced or removed.

// CreateAtlasProxy creates the production Atlas Nginx proxy.
// It creates the container but does not start it.
// Existing containers are never replaced.
func (m *Manager) CreateAtlasProxy(
	ctx context.Context,
	configPath string,
) (string, error) {
	return m.createProxyWithOptions(
		ctx,
		configPath,
		m.proxyOptions(),
	)
}

// createProxyWithOptions creates a proxy using the supplied
// configuration. It supports isolated integration tests.
func (m *Manager) createProxyWithOptions(
	ctx context.Context,
	configPath string,
	opts proxyOptions,
) (string, error) {
	if !filepath.IsAbs(configPath) {
		return "", fmt.Errorf(
			"proxy configuration path must be absolute",
		)
	}

	info, err := os.Stat(configPath)
	if err != nil {
		return "", fmt.Errorf(
			"inspect proxy configuration file: %w",
			err,
		)
	}

	if !info.Mode().IsRegular() {
		return "", fmt.Errorf(
			"proxy configuration path is not a regular file",
		)
	}

	// The hardened proxy has no DAC_OVERRIDE, so root inside it can
	// read the bind-mounted file only through its "other" permission
	// bits. Refuse before creating a proxy that could not start.
	if info.Mode().Perm()&0o004 == 0 {
		return "", fmt.Errorf(
			"proxy configuration file must be world-readable (mode %#o); "+
				"run: chmod 0644 %s",
			info.Mode().Perm(),
			configPath,
		)
	}

	// Reject an incomplete configuration before contacting Docker.

	if opts.ContainerName == "" ||
		opts.NetworkName == "" ||
		opts.Image == "" {
		return "", fmt.Errorf("incomplete proxy options")
	}

	hostIP, err := netip.ParseAddr(opts.HostIP)
	if err != nil {
		return "", fmt.Errorf("invalid proxy host IP: %w", err)
	}

	exists, err := m.proxyContainerExists(ctx, opts.ContainerName)
	if err != nil {
		return "", err
	}

	if exists {
		return "", fmt.Errorf(
			"proxy container %q already exists; refusing to replace it",
			opts.ContainerName,
		)
	}

	// Production initialization ensures atlas-network beforehand.
	// Isolated tests must supply an existing test network.
	if opts.NetworkName == atlasNetworkName {
		if err := m.ensureAtlasNetwork(ctx); err != nil {
			return "", fmt.Errorf("prepare Atlas network: %w", err)
		}
	}

	if err := m.ensureImage(ctx, opts.Image); err != nil {
		return "", fmt.Errorf("prepare proxy image: %w", err)
	}

	port := network.MustParsePort("80/tcp")

	config := &container.Config{
		Image: opts.Image,
		ExposedPorts: network.PortSet{
			port: struct{}{},
		},
		Labels: map[string]string{
			"atlas.proxy": "true",
		},
	}

	hostConfig := &container.HostConfig{
		NetworkMode: container.NetworkMode(opts.NetworkName),
		PortBindings: network.PortMap{
			port: []network.PortBinding{
				{
					HostIP:   hostIP,
					HostPort: opts.HostPort,
				},
			},
		},
		Mounts: []mount.Mount{
			{
				Type:     mount.TypeBind,
				Source:   filepath.Clean(configPath),
				Target:   atlasProxyConfigMount,
				ReadOnly: true,
			},
		},
		// Survive crashes and daemon/host restarts; bound log growth.
		RestartPolicy: runtimeRestartPolicy(),
		LogConfig:     runtimeLogConfig(),
	}

	// Harden only newly created proxies; an existing proxy is never
	// updated in place (docs/runtime.md, "Container runtime hardening").
	applyProxyHardening(hostConfig)

	result, err := m.client.ContainerCreate(
		ctx,
		client.ContainerCreateOptions{
			Name:       opts.ContainerName,
			Config:     config,
			HostConfig: hostConfig,
			NetworkingConfig: &network.NetworkingConfig{
				EndpointsConfig: map[string]*network.EndpointSettings{
					opts.NetworkName: {},
				},
			},
		},
	)
	if err != nil {
		if errdefs.IsConflict(err) {
			return "", fmt.Errorf(
				"proxy container %q already exists: %w",
				opts.ContainerName,
				err,
			)
		}

		return "", fmt.Errorf(
			"create proxy container %q: %w",
			opts.ContainerName,
			err,
		)
	}

	return result.ID, nil
}

// StartAtlasProxy ensures an existing, correctly configured
// Atlas proxy container is running.
//
// It never recreates or replaces the container.

// StartAtlasProxy ensures the production Atlas proxy is running.
// It never recreates or replaces an existing container.
func (m *Manager) StartAtlasProxy(
	ctx context.Context,
	configPath string,
) error {
	return m.startProxyWithOptions(
		ctx,
		configPath,
		m.proxyOptions(),
	)
}

// startProxyWithOptions starts a validated proxy container.
// It supports production and isolated integration tests.
func (m *Manager) startProxyWithOptions(
	ctx context.Context,
	configPath string,
	opts proxyOptions,
) error {
	if opts.ContainerName == "" {
		return fmt.Errorf("proxy container name cannot be empty")
	}

	result, err := m.client.ContainerInspect(
		ctx,
		opts.ContainerName,
		client.ContainerInspectOptions{},
	)
	if err != nil {
		return fmt.Errorf(
			"inspect proxy %q: %w",
			opts.ContainerName,
			err,
		)
	}

	if result.Container.State == nil {
		return fmt.Errorf(
			"proxy %q has no container state",
			opts.ContainerName,
		)
	}

	// Validate the configuration before changing container state.
	if err := m.validateProxyWithOptions(
		ctx,
		configPath,
		opts,
	); err != nil {
		return fmt.Errorf("validate proxy: %w", err)
	}

	// Preserve running containers without restarting them.
	if result.Container.State.Running {
		return nil
	}

	_, err = m.client.ContainerStart(
		ctx,
		opts.ContainerName,
		client.ContainerStartOptions{},
	)
	if err != nil {
		return fmt.Errorf(
			"start proxy %q: %w",
			opts.ContainerName,
			err,
		)
	}

	return nil
}
