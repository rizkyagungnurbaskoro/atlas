package docker

import (
	"context"
	"fmt"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
)

// Runtime policy shared by Atlas application containers and the
// Atlas proxy. See docs/adr/0002-reboot-safe-runtime.md.
const (
	runtimeLogDriver  = "json-file"
	runtimeLogMaxSize = "10m"
	runtimeLogMaxFile = "3"
)

// runtimeRestartPolicy returns the restart policy for Atlas-created
// containers. unless-stopped restarts a container after a crash or a
// daemon/host restart, but keeps an intentionally stopped container
// stopped.
func runtimeRestartPolicy() container.RestartPolicy {
	return container.RestartPolicy{
		Name: container.RestartPolicyUnlessStopped,
	}
}

// runtimeLogConfig returns the bounded json-file log configuration for
// Atlas-created containers. A fresh map is returned on every call so
// callers can never share or mutate it.
func runtimeLogConfig() container.LogConfig {
	return container.LogConfig{
		Type: runtimeLogDriver,
		Config: map[string]string{
			"max-size": runtimeLogMaxSize,
			"max-file": runtimeLogMaxFile,
		},
	}
}

// EnsureAtlasProxyRestartPolicy ensures the existing production Atlas
// proxy uses the Atlas restart policy. It only changes the restart
// policy; the log configuration of an existing container cannot be
// changed without recreating it.
func (m *Manager) EnsureAtlasProxyRestartPolicy(ctx context.Context) error {
	return m.ensureProxyRestartPolicy(ctx, defaultProxyOptions())
}

// ensureProxyRestartPolicy inspects the named proxy, refuses to act on
// a container that is not labeled as the Atlas proxy, and updates its
// restart policy only when it differs. It never creates, restarts, or
// removes the container.
func (m *Manager) ensureProxyRestartPolicy(
	ctx context.Context,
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
		if errdefs.IsNotFound(err) {
			return fmt.Errorf("proxy %q does not exist", opts.ContainerName)
		}

		return fmt.Errorf("inspect proxy %q: %w", opts.ContainerName, err)
	}

	proxy := result.Container
	if proxy.Config == nil || proxy.HostConfig == nil {
		return fmt.Errorf("proxy %q inspection is incomplete", opts.ContainerName)
	}

	if proxy.Config.Labels["atlas.proxy"] != "true" {
		return fmt.Errorf(
			"container %q is not labeled atlas.proxy=true; refusing to update it",
			opts.ContainerName,
		)
	}

	want := runtimeRestartPolicy()
	if proxy.HostConfig.RestartPolicy.Name == want.Name {
		return nil
	}

	// Update by the inspected ID so a concurrently recreated container
	// with the same name is never touched.
	if _, err := m.client.ContainerUpdate(
		ctx,
		proxy.ID,
		client.ContainerUpdateOptions{RestartPolicy: &want},
	); err != nil {
		return fmt.Errorf(
			"update proxy %q restart policy: %w",
			opts.ContainerName,
			err,
		)
	}

	return nil
}
