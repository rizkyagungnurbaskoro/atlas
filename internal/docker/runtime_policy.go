package docker

import (
	"context"
	"fmt"
	"slices"
	"strings"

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
	return m.ensureProxyRestartPolicy(ctx, m.proxyOptions())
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

// Container runtime hardening (docs/runtime.md, "Container runtime
// hardening"). Every Atlas-created container drops all Linux
// capabilities and adds back only a small allow-list, may not gain
// privileges through setuid/setgid binaries or file capabilities, and
// has a bounded number of tasks. There is no per-app opt-out.
const (
	// runtimeNoNewPrivileges forbids privilege gain on execve.
	runtimeNoNewPrivileges = "no-new-privileges:true"

	// appPidsLimit bounds the tasks (processes and threads) of one
	// application container, which contains fork bombs.
	appPidsLimit int64 = 1024

	// proxyPidsLimit and proxyMemoryBytes bound a newly created
	// atlas-proxy. Nginx runs one master plus one worker per CPU; the
	// limits leave ample room for exec'd validation and readiness
	// probes.
	proxyPidsLimit   int64 = 512
	proxyMemoryBytes int64 = 256 * 1024 * 1024
)

// appCapAdd is the capability allow-list for application containers:
// the subset of Docker's default set that common images need to start
// as root and drop to an unprivileged user (chown of data directories,
// su-exec/gosu, binding ports below 1024). NET_RAW, MKNOD, SYS_CHROOT,
// SETFCAP, SETPCAP and AUDIT_WRITE are not granted.
var appCapAdd = []string{
	"CHOWN",
	"DAC_OVERRIDE",
	"FOWNER",
	"FSETID",
	"KILL",
	"NET_BIND_SERVICE",
	"SETGID",
	"SETUID",
}

// proxyCapAdd is the capability allow-list for atlas-proxy. The Nginx
// master runs as root, chowns its temp directories to the nginx user,
// switches its workers to that user, binds port 80 and signals the
// workers on reload. It never needs to bypass file permissions: the
// bind-mounted configuration must be world-readable
// (createProxyWithOptions refuses anything else).
var proxyCapAdd = []string{
	"CHOWN",
	"SETGID",
	"SETUID",
	"NET_BIND_SERVICE",
	"KILL",
}

// applyAppHardening sets the application runtime hardening on hc.
// Memory must already be set: swap is disabled by making MemorySwap
// equal to Memory (a zero Memory leaves both unset). Fresh slices are
// used so callers can never share or mutate the policy.
func applyAppHardening(hc *container.HostConfig) {
	applyHardening(hc, appCapAdd, appPidsLimit)
}

// applyProxyHardening sets the proxy runtime hardening on hc,
// including its fixed memory limit without swap.
func applyProxyHardening(hc *container.HostConfig) {
	hc.Memory = proxyMemoryBytes
	applyHardening(hc, proxyCapAdd, proxyPidsLimit)
}

func applyHardening(hc *container.HostConfig, capAdd []string, pids int64) {
	hc.Privileged = false
	hc.CapDrop = []string{"ALL"}
	hc.CapAdd = append([]string(nil), capAdd...)
	hc.SecurityOpt = []string{runtimeNoNewPrivileges}
	hc.PidsLimit = &pids
	if hc.Memory > 0 {
		hc.MemorySwap = hc.Memory
	}
}

// normalizeCapability returns the form Docker reports for a
// capability name without its prefix ("CAP_CHOWN" and "chown" both
// become "CHOWN").
func normalizeCapability(c string) string {
	return strings.TrimPrefix(strings.ToUpper(strings.TrimSpace(c)), "CAP_")
}

// sameCapabilities reports whether got and want name the same set of
// capabilities, ignoring case, order, duplicates and the CAP_ prefix.
func sameCapabilities(got, want []string) bool {
	set := func(caps []string) map[string]struct{} {
		out := make(map[string]struct{}, len(caps))
		for _, c := range caps {
			out[normalizeCapability(c)] = struct{}{}
		}
		return out
	}
	g, w := set(got), set(want)
	if len(g) != len(w) {
		return false
	}
	for c := range w {
		if _, ok := g[c]; !ok {
			return false
		}
	}
	return true
}

// proxyHardeningGaps lists, in a stable order, the proxy hardening
// settings hc lacks. An empty result means hc carries the full proxy
// policy. It is read-only and only used to warn: an existing proxy
// created before hardening is still valid (docs/runtime.md).
func proxyHardeningGaps(hc *container.HostConfig) []string {
	if hc == nil {
		return []string{"host configuration unavailable"}
	}

	gaps := hardeningGaps(hc, proxyCapAdd, proxyPidsLimit)
	if hc.Memory <= 0 || hc.Memory > proxyMemoryBytes || hc.MemorySwap != hc.Memory {
		gaps = append(gaps, "memory limit")
	}
	return gaps
}

// appHardeningGaps lists, in a stable order, the application hardening
// settings hc lacks, which is the case for a container created before
// hardening and not redeployed since. It is read-only. The memory limit
// is the application's own choice; only swap on top of it is a gap. A
// nil hc yields no claim.
func appHardeningGaps(hc *container.HostConfig) []string {
	if hc == nil {
		return nil
	}

	gaps := hardeningGaps(hc, appCapAdd, appPidsLimit)
	if hc.Memory > 0 && hc.MemorySwap != hc.Memory {
		gaps = append(gaps, "swap not disabled")
	}
	return gaps
}

// hardeningGaps checks the settings applications and the proxy share.
func hardeningGaps(hc *container.HostConfig, capAdd []string, pidsLimit int64) []string {
	var gaps []string
	if hc.Privileged {
		gaps = append(gaps, "privileged")
	}
	if !sameCapabilities(hc.CapDrop, []string{"ALL"}) {
		gaps = append(gaps, "capabilities not dropped")
	}
	if !sameCapabilities(hc.CapAdd, capAdd) {
		gaps = append(gaps, "capability allow-list")
	}
	if !slices.Contains(hc.SecurityOpt, runtimeNoNewPrivileges) &&
		!slices.Contains(hc.SecurityOpt, "no-new-privileges") {
		gaps = append(gaps, "no-new-privileges")
	}
	if hc.PidsLimit == nil || *hc.PidsLimit <= 0 || *hc.PidsLimit > pidsLimit {
		gaps = append(gaps, "pids limit")
	}
	return gaps
}
