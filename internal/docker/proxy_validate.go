package docker

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"path/filepath"
	"strings"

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
		m.proxyOptions(),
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

	// Never validate (and so never start) a container Atlas does not
	// own, even if it has the expected name and shape.
	if proxy.Config.Labels["atlas.proxy"] != "true" {
		return fmt.Errorf(
			"%w: container %q is not labeled atlas.proxy=true; refusing to use it",
			ErrUnmanaged,
			opts.ContainerName,
		)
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

	if len(bindings) != 1 ||
		bindings[0].HostIP != expectedIP ||
		bindings[0].HostPort != opts.HostPort {
		return fmt.Errorf(
			"proxy port binding mismatch: expected %s, got %s; "+
				"atlas init never recreates an existing proxy "+
				"(see docs/runtime.md, \"Changing the proxy address\")",
			net.JoinHostPort(opts.HostIP, opts.HostPort),
			describePortBindings(bindings),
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

// describePortBindings renders the published 80/tcp bindings of an
// existing proxy for an error message, for example "127.0.0.1:8080",
// "0.0.0.0:8080", "no 80/tcp binding" or "2 bindings (127.0.0.1:8080,
// [::1]:8080)". An unset host IP publishes on all interfaces.
func describePortBindings(bindings []network.PortBinding) string {
	if len(bindings) == 0 {
		return "no 80/tcp binding"
	}

	parts := make([]string, 0, len(bindings))
	for _, b := range bindings {
		host := "0.0.0.0"
		if b.HostIP.IsValid() {
			host = b.HostIP.String()
		}
		parts = append(parts, net.JoinHostPort(host, b.HostPort))
	}

	if len(parts) == 1 {
		return parts[0]
	}
	return fmt.Sprintf("%d bindings (%s)", len(parts), strings.Join(parts, ", "))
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
