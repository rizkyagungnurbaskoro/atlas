package docker

import (
	"context"
	"fmt"
	"net/netip"
	"path/filepath"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"
)

const (
	atlasProxyImage       = "nginx:stable-alpine"
	atlasProxyConfigMount = "/etc/nginx/conf.d/default.conf"
)

// ValidateAtlasProxy verifies that an existing proxy
// matches Atlas's expected infrastructure configuration.
//
// The method is read-only.

// ValidateAtlasProxy validates the production Atlas proxy.
// This method is read-only.
func (m *Manager) ValidateAtlasProxy(
	ctx context.Context,
	configPath string,
) error {
	return m.validateProxyWithOptions(
		ctx,
		configPath,
		defaultProxyOptions(),
	)
}

// validateProxyWithOptions validates a proxy using the
// supplied configuration.
//
// This supports both production and isolated test proxies.
func (m *Manager) validateProxyWithOptions(
	ctx context.Context,
	configPath string,
	opts proxyOptions,
) error {
	if !filepath.IsAbs(configPath) {
		return fmt.Errorf("proxy configuration path must be absolute")
	}

	if opts.ContainerName == "" ||
		opts.NetworkName == "" ||
		opts.Image == "" {
		return fmt.Errorf("incomplete proxy options")
	}

	expectedIP, err := netip.ParseAddr(opts.HostIP)
	if err != nil {
		return fmt.Errorf("invalid proxy host IP: %w", err)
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

	proxy := result.Container

	if proxy.Config == nil ||
		proxy.HostConfig == nil ||
		proxy.NetworkSettings == nil {
		return fmt.Errorf("proxy inspection is incomplete")
	}

	if proxy.Config.Image != opts.Image {
		return fmt.Errorf(
			"proxy image mismatch: expected %q, got %q",
			opts.Image,
			proxy.Config.Image,
		)
	}

	if _, ok := proxy.NetworkSettings.Networks[opts.NetworkName]; !ok {
		return fmt.Errorf(
			"proxy is not connected to %s",
			opts.NetworkName,
		)
	}

	port := network.MustParsePort("80/tcp")
	bindings := proxy.HostConfig.PortBindings[port]

	if len(bindings) != 1 {
		return fmt.Errorf(
			"proxy must have exactly one 80/tcp port binding",
		)
	}

	if bindings[0].HostIP != expectedIP ||
		bindings[0].HostPort != opts.HostPort {
		return fmt.Errorf(
			"proxy port binding mismatch: expected %s:%s",
			opts.HostIP,
			opts.HostPort,
		)
	}

	if err := validateProxyMount(
		proxy.Mounts,
		configPath,
	); err != nil {
		return err
	}

	return nil
}

// validateProxyMount verifies the read-only Nginx
// configuration bind mount.
func validateProxyMount(
	mounts []container.MountPoint,
	configPath string,
) error {
	expectedPath := filepath.Clean(configPath)

	for _, entry := range mounts {
		if entry.Destination != atlasProxyConfigMount {
			continue
		}

		if entry.Type != mount.TypeBind {
			return fmt.Errorf(
				"Atlas proxy configuration must use a bind mount",
			)
		}

		if filepath.Clean(entry.Source) != expectedPath {
			return fmt.Errorf(
				"Atlas proxy mount source mismatch: expected %q, got %q",
				expectedPath,
				entry.Source,
			)
		}

		if entry.RW {
			return fmt.Errorf(
				"Atlas proxy configuration mount must be read-only",
			)
		}

		return nil
	}

	return fmt.Errorf(
		"Atlas proxy configuration mount is missing",
	)
}
