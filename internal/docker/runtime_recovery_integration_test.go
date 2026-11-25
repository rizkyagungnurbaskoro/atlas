package docker

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
)

// Reboot-safe runtime (ADR-0002). Shared tier: these tests deploy
// atlas.managed apps onto atlas-network and use the init-created
// atlas-proxy on 127.0.0.1:8080. They only ever remove the apps they
// generated, and leave the shared proxy configuration resynced.

const runtimeProxyURL = "http://127.0.0.1:8080/"

// deployRuntimeApp deploys a cached pinned nginx alpine (atlasProxyImage) app under a
// unique generated name and registers its forced removal.
func deployRuntimeApp(ctx context.Context, t *testing.T, manager *Manager, base string) string {
	t.Helper()

	name := uniqueName(t, base)
	requireNamesUnused(ctx, t, manager, []string{name}, nil)
	t.Cleanup(func() { cleanupTestResources(t, manager, []string{name}, nil) })

	spec := DeploySpec{
		Name:          name,
		Image:         atlasProxyImage,
		HostPort:      freeHostPort(t),
		ContainerPort: 80,
		MemoryMB:      128,
		CPUs:          0.5,
	}
	if _, err := manager.DeployFromSpec(ctx, spec); err != nil {
		t.Fatalf("deploy %s: %v", name, err)
	}
	return name
}

// pollUntil calls check every interval until it returns true or ctx
// ends; it returns the last observation for diagnostics.
func pollUntil(ctx context.Context, interval time.Duration, check func() (bool, string)) (bool, string) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	var last string
	for {
		ok, observed := check()
		last = observed
		if ok {
			return true, last
		}
		select {
		case <-ctx.Done():
			return false, last
		case <-ticker.C:
		}
	}
}

// proxyStatus performs one GET through atlas-proxy with the given Host
// and returns the HTTP status, or an error for transport failures
// (for example, connection refused while Nginx is down).
func proxyStatus(ctx context.Context, host string) (int, error) {
	// Longer than resolver_timeout (5s) so a DNS timeout surfaces as 502.
	reqCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, runtimeProxyURL, nil)
	if err != nil {
		return 0, err
	}
	req.Host = host

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, nil
}

// waitProxyStatus polls until host returns want through the proxy.
func waitProxyStatus(ctx context.Context, t *testing.T, host string, want int, timeout time.Duration) {
	t.Helper()

	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	ok, last := pollUntil(waitCtx, 250*time.Millisecond, func() (bool, string) {
		status, err := proxyStatus(waitCtx, host)
		if err != nil {
			return false, err.Error()
		}
		return status == want, fmt.Sprintf("HTTP %d", status)
	})
	if !ok {
		t.Fatalf("Host %s: want HTTP %d within %s, last observed: %s", host, want, timeout, last)
	}
}

func inspectContainer(ctx context.Context, t *testing.T, manager *Manager, name string) container.InspectResponse {
	t.Helper()

	result, err := manager.client.ContainerInspect(ctx, name, client.ContainerInspectOptions{})
	if err != nil {
		t.Fatalf("inspect %s: %v", name, err)
	}
	if result.Container.HostConfig == nil || result.Container.State == nil {
		t.Fatalf("inspect %s: incomplete response", name)
	}
	return result.Container
}

func TestRuntimeRestartPolicyIntegration(t *testing.T) {
	requireSharedAtlasEnv(t)
	manager := requireDocker(t)
	requireCachedImage(t, manager, atlasProxyImage)

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	name := deployRuntimeApp(ctx, t, manager, "rt-policy")

	app := inspectContainer(ctx, t, manager, name)
	if got := app.HostConfig.RestartPolicy.Name; got != container.RestartPolicyUnlessStopped {
		t.Errorf("app restart policy = %q, want %q", got, container.RestartPolicyUnlessStopped)
	}
	logConfig := app.HostConfig.LogConfig
	if logConfig.Type != "json-file" ||
		logConfig.Config["max-size"] != "10m" ||
		logConfig.Config["max-file"] != "3" {
		t.Errorf("app log config = %+v, want json-file max-size=10m max-file=3", logConfig)
	}

	// atlas init created (or upgraded) the proxy with the same policy.
	proxy := inspectContainer(ctx, t, manager, atlasProxyContainer)
	if got := proxy.HostConfig.RestartPolicy.Name; got != container.RestartPolicyUnlessStopped {
		t.Errorf("atlas-proxy restart policy = %q, want %q", got, container.RestartPolicyUnlessStopped)
	}

	// Re-running the ensure step converges without changing anything.
	if err := manager.EnsureAtlasProxyRestartPolicy(ctx); err != nil {
		t.Fatalf("EnsureAtlasProxyRestartPolicy on converged proxy: %v", err)
	}
}

func TestRuntimeAppCrashRecoveryIntegration(t *testing.T) {
	d := requireSharedAtlasEnv(t)
	manager := requireDocker(t)
	requireCachedImage(t, manager, atlasProxyImage)

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	name := deployRuntimeApp(ctx, t, manager, "rt-crash")

	before := inspectContainer(ctx, t, manager, name)
	if !before.State.Running {
		t.Fatalf("%s is not running after deploy", name)
	}

	// PID 1 is the nginx master. SIGTERM from inside the container makes
	// it exit; this is not a `docker stop`, so unless-stopped must
	// restart it. (SIGKILL from inside the PID namespace is ignored by
	// PID 1, so TERM is the deterministic choice.) The exec may report
	// an error if the container dies first; the restart is what matters.
	if out, err := d.DockerCmd(ctx, t, "exec", name, "kill", "-TERM", "1").CombinedOutput(); err != nil {
		t.Logf("exec kill 1 returned %v: %s (container may have exited first)", err, out)
	}

	waitCtx, waitCancel := context.WithTimeout(ctx, 30*time.Second)
	defer waitCancel()

	ok, last := pollUntil(waitCtx, 250*time.Millisecond, func() (bool, string) {
		result, err := manager.client.ContainerInspect(waitCtx, name, client.ContainerInspectOptions{})
		if err != nil {
			return false, err.Error()
		}
		c := result.Container
		if c.State == nil {
			return false, "no state"
		}
		// Docker sets Running=true while a container waits in restart
		// back-off, so require the running state without Restarting.
		return c.RestartCount >= before.RestartCount+1 &&
				c.State.Status == container.StateRunning && !c.State.Restarting,
			fmt.Sprintf("RestartCount=%d Running=%t Restarting=%t Status=%s",
				c.RestartCount, c.State.Running, c.State.Restarting, c.State.Status)
	})
	if !ok {
		t.Fatalf("%s was not restarted by its restart policy within 30s; last: %s", name, last)
	}
}

// TestRuntimeProxyRestartWithStoppedUpstreamIntegration is the M1
// regression test: before ADR-0002, a proxy restart with a routed app
// stopped failed with `[emerg] host not found in upstream`, taking
// every route down. Now the healthy app keeps serving and the stopped
// app returns 502.
func TestRuntimeProxyRestartWithStoppedUpstreamIntegration(t *testing.T) {
	requireSharedAtlasEnv(t)
	manager := requireDocker(t)
	requireCachedImage(t, manager, atlasProxyImage)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	// Registered first, so it runs last: after the apps are removed,
	// resync so the shared proxy no longer routes them.
	t.Cleanup(func() {
		syncCtx, syncCancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer syncCancel()
		if out, err := manager.SyncProxyConfig(syncCtx); err != nil {
			t.Errorf("resync shared proxy after cleanup: %v\n%s", err, out)
		}
	})

	appA := deployRuntimeApp(ctx, t, manager, "rt-up-a")
	appB := deployRuntimeApp(ctx, t, manager, "rt-up-b")
	hostA, hostB := appA+".localhost", appB+".localhost"

	if out, err := manager.SyncProxyConfig(ctx); err != nil {
		t.Fatalf("sync proxy with both apps: %v\n%s", err, out)
	}

	waitProxyStatus(ctx, t, hostA, http.StatusOK, 30*time.Second)
	waitProxyStatus(ctx, t, hostB, http.StatusOK, 30*time.Second)

	// Stop A intentionally and do NOT resync: the active config still
	// routes A, as after a crash or a daemon restart with drift.
	if err := manager.StopApp(ctx, appA); err != nil {
		t.Fatalf("stop %s: %v", appA, err)
	}

	timeout := 10
	if _, err := manager.client.ContainerRestart(ctx, atlasProxyContainer, client.ContainerRestartOptions{
		Timeout: &timeout,
	}); err != nil {
		t.Fatalf("restart atlas-proxy: %v", err)
	}

	waitCtx, waitCancel := context.WithTimeout(ctx, 30*time.Second)
	defer waitCancel()
	ok, last := pollUntil(waitCtx, 250*time.Millisecond, func() (bool, string) {
		result, err := manager.client.ContainerInspect(waitCtx, atlasProxyContainer, client.ContainerInspectOptions{})
		if err != nil {
			return false, err.Error()
		}
		c := result.Container
		if c.State == nil {
			return false, "no state"
		}
		if !c.State.Running {
			return false, fmt.Sprintf("Status=%s ExitCode=%d", c.State.Status, c.State.ExitCode)
		}
		// Unknown hostnames hit the default 404 server once Nginx listens.
		status, err := proxyStatus(waitCtx, "atlas_readiness_check.invalid")
		if err != nil {
			return false, err.Error()
		}
		return status == http.StatusNotFound, fmt.Sprintf("HTTP %d", status)
	})
	if !ok {
		t.Fatalf("atlas-proxy did not come back after restart with a stopped upstream; last: %s", last)
	}

	waitProxyStatus(ctx, t, hostB, http.StatusOK, 30*time.Second)

	// A is unresolvable: a per-request 502, never a refused connection.
	status, err := proxyStatus(ctx, hostA)
	if err != nil {
		t.Fatalf("Host %s: transport error %v, want HTTP 502", hostA, err)
	}
	if status != http.StatusBadGateway {
		t.Fatalf("Host %s: HTTP %d, want 502", hostA, status)
	}
}
