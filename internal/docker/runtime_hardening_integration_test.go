package docker

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/rizkyagungnurbaskoro/atlas/internal/testenv"
)

// Container runtime hardening (docs/runtime.md). Shared tier: the app
// tests deploy atlas.managed containers onto atlas-network, and the
// proxy test exercises the init-created (therefore hardened)
// atlas-proxy, which it only stages, activates and probes through the
// normal pipeline; a final reconcile leaves it clean. Only containers
// and volumes the tests generated are removed.

// hardeningCompatImage is a widely used image whose entrypoint starts
// as root, chowns its data directory and drops to an unprivileged user
// with su-exec. scripts/integration-test.sh pulls it (COMPAT_IMAGE).
const hardeningCompatImage = "redis:7.4-alpine"

// Linux capability bit numbers (include/uapi/linux/capability.h).
var capabilityBits = map[string]uint{
	"CHOWN":            0,
	"DAC_OVERRIDE":     1,
	"FOWNER":           3,
	"FSETID":           4,
	"KILL":             5,
	"SETGID":           6,
	"SETUID":           7,
	"NET_BIND_SERVICE": 10,
}

const capNetRaw = 13

func capabilityMask(t *testing.T, caps []string) uint64 {
	t.Helper()
	var mask uint64
	for _, c := range caps {
		bit, ok := capabilityBits[c]
		if !ok {
			t.Fatalf("unknown capability %q in test table", c)
		}
		mask |= 1 << bit
	}
	return mask
}

// procStatus returns the fields of /proc/<pid>/status inside the
// container, read with a bounded docker exec.
func procStatus(ctx context.Context, t *testing.T, d *testenv.Daemon, ref, pid string) map[string]string {
	t.Helper()

	out, err := d.DockerCmd(ctx, t, "exec", ref, "cat", "/proc/"+pid+"/status").CombinedOutput()
	if err != nil {
		t.Fatalf("read /proc/%s/status in %s: %v\n%s", pid, ref, err, out)
	}
	fields := make(map[string]string)
	for _, line := range strings.Split(string(out), "\n") {
		key, value, ok := strings.Cut(line, ":")
		if ok {
			fields[key] = strings.TrimSpace(value)
		}
	}
	return fields
}

// assertProcessHardened checks NoNewPrivs and that the effective
// capabilities of PID 1 stay within allowed and exclude NET_RAW.
func assertProcessHardened(ctx context.Context, t *testing.T, d *testenv.Daemon, ref string, allowed []string) {
	t.Helper()

	status := procStatus(ctx, t, d, ref, "1")
	if got := status["NoNewPrivs"]; got != "1" {
		t.Errorf("%s PID 1 NoNewPrivs = %q, want 1", ref, got)
	}
	capEff, err := strconv.ParseUint(status["CapEff"], 16, 64)
	if err != nil {
		t.Fatalf("%s PID 1 CapEff = %q: %v", ref, status["CapEff"], err)
	}
	if capEff&(1<<capNetRaw) != 0 {
		t.Errorf("%s PID 1 CapEff = %#x includes NET_RAW (bit %d)", ref, capEff, capNetRaw)
	}
	if extra := capEff &^ capabilityMask(t, allowed); extra != 0 {
		t.Errorf("%s PID 1 CapEff = %#x has capabilities outside the allow-list: %#x", ref, capEff, extra)
	}
	t.Logf("%s PID 1: NoNewPrivs=%s CapEff=%#x", ref, status["NoNewPrivs"], capEff)
}

// cgroupPidsMax reads the pids.max of the container's cgroup (v2, or
// the v1 pids controller).
func cgroupPidsMax(ctx context.Context, t *testing.T, d *testenv.Daemon, ref string) string {
	t.Helper()

	out, err := d.DockerCmd(ctx, t, "exec", ref, "sh", "-c",
		"cat /sys/fs/cgroup/pids.max 2>/dev/null || cat /sys/fs/cgroup/pids/pids.max").CombinedOutput()
	if err != nil {
		t.Fatalf("read pids.max in %s: %v\n%s", ref, err, out)
	}
	return strings.TrimSpace(string(out))
}

// assertHostConfigHardened checks the inspected (daemon-normalized)
// HostConfig against the expected policy.
func assertHostConfigHardened(t *testing.T, ref string, hc *container.HostConfig, capAdd []string, pids, memory int64) {
	t.Helper()

	if hc.Privileged {
		t.Errorf("%s: Privileged = true", ref)
	}
	if !sameCapabilities(hc.CapDrop, []string{"ALL"}) {
		t.Errorf("%s: CapDrop = %q, want [ALL]", ref, hc.CapDrop)
	}
	if !sameCapabilities(hc.CapAdd, capAdd) {
		t.Errorf("%s: CapAdd = %q, want %q", ref, hc.CapAdd, capAdd)
	}
	if !slices.Contains(hc.SecurityOpt, runtimeNoNewPrivileges) {
		t.Errorf("%s: SecurityOpt = %q, want %s", ref, hc.SecurityOpt, runtimeNoNewPrivileges)
	}
	if hc.PidsLimit == nil || *hc.PidsLimit != pids {
		t.Errorf("%s: PidsLimit = %v, want %d", ref, hc.PidsLimit, pids)
	}
	if hc.Memory != memory || hc.MemorySwap != memory {
		t.Errorf("%s: Memory = %d, MemorySwap = %d, want both %d", ref, hc.Memory, hc.MemorySwap, memory)
	}
}

func TestAppContainerHardeningIntegration(t *testing.T) {
	requireSharedAtlasEnv(t)
	manager, d := requireDockerDaemon(t)
	requireCachedImage(t, manager, atlasProxyImage)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	requireRunningAtlasProxy(ctx, t, manager)

	// deployReadinessApp deploys with MemoryMB 128.
	_, id := deployReadinessApp(ctx, t, manager, "hard-app", 80)

	app := inspectContainer(ctx, t, manager, id)
	assertHostConfigHardened(t, "app", app.HostConfig, appCapAdd, appPidsLimit, 128*1024*1024)

	assertProcessHardened(ctx, t, d, id, appCapAdd)

	if got := cgroupPidsMax(ctx, t, d, id); got != "1024" {
		t.Errorf("app pids.max = %q, want 1024", got)
	}

	// The hardened app is still probed ready through the proxy.
	if got := manager.WaitForReady(ctx, id, ReadinessOptions{Port: 80, Timeout: 20 * time.Second}); !got.Ready() {
		t.Fatalf("WaitForReady = %+v (err %v), want ready", got, got.Err)
	}
}

// TestAppHardeningCompatibilityIntegration deploys an image that
// starts as root, chowns a named volume and drops privileges, and
// requires it to keep running under the hardening.
func TestAppHardeningCompatibilityIntegration(t *testing.T) {
	requireSharedAtlasEnv(t)
	manager, d := requireDockerDaemon(t)
	requireCachedImage(t, manager, hardeningCompatImage)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	name := uniqueName(t, "hard-redis")
	volume := uniqueName(t, "hard-redis-data")
	requireNamesUnused(ctx, t, manager, []string{name}, []string{volume})
	t.Cleanup(func() { cleanupTestResources(t, manager, []string{name}, []string{volume}) })

	id, err := manager.DeployFromSpec(ctx, DeploySpec{
		Name:          name,
		Image:         hardeningCompatImage,
		HostPort:      freeHostPort(t),
		ContainerPort: 6379,
		MemoryMB:      128,
		CPUs:          0.5,
		Volumes:       []VolumeSpec{{Name: volume, ContainerPath: "/data"}},
	})
	if err != nil {
		t.Fatalf("deploy %s: %v", hardeningCompatImage, err)
	}

	// Stay running for at least 10s without a restart.
	deadline := time.Now().Add(12 * time.Second)
	for time.Now().Before(deadline) {
		c := inspectContainer(ctx, t, manager, id)
		if !c.State.Running || c.RestartCount != 0 {
			out, _ := d.DockerCmd(ctx, t, "logs", "--tail", "50", id).CombinedOutput()
			t.Fatalf("%s: running=%v restarts=%d (exit %d); logs:\n%s",
				hardeningCompatImage, c.State.Running, c.RestartCount, c.State.ExitCode, out)
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(time.Second):
		}
	}

	out, err := d.DockerCmd(ctx, t, "exec", id, "redis-cli", "ping").CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "PONG" {
		t.Fatalf("redis-cli ping = %q, %v; want PONG", out, err)
	}
	// The entrypoint chowned the volume and dropped to the redis user.
	out, err = d.DockerCmd(ctx, t, "exec", id, "sh", "-c",
		"stat -c %U /data && (echo SET k v; echo SAVE) | redis-cli >/dev/null && ls /data").CombinedOutput()
	if err != nil || !strings.HasPrefix(string(out), "redis\n") || !strings.Contains(string(out), "dump.rdb") {
		t.Fatalf("volume ownership/write check = %q, %v; want /data owned by redis with dump.rdb", out, err)
	}

	assertProcessHardened(ctx, t, d, id, appCapAdd)
}

func TestProxyHardeningIntegration(t *testing.T) {
	requireSharedAtlasEnv(t)
	manager, d := requireDockerDaemon(t)
	requireCachedImage(t, manager, atlasProxyImage)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	requireRunningAtlasProxy(ctx, t, manager)
	registerFinalReconcile(t, manager)

	// atlas init created the proxy on this fresh daemon: pinned image,
	// full hardening, and therefore no upgrade warnings.
	proxy := inspectContainer(ctx, t, manager, atlasProxyContainer)
	if proxy.Config.Image != atlasProxyImage {
		t.Errorf("atlas-proxy image = %q, want %q", proxy.Config.Image, atlasProxyImage)
	}
	assertHostConfigHardened(t, atlasProxyContainer, proxy.HostConfig, proxyCapAdd, proxyPidsLimit, proxyMemoryBytes)
	if gaps := proxyHardeningGaps(proxy.HostConfig); len(gaps) != 0 {
		t.Errorf("proxyHardeningGaps(init-created proxy) = %q, want none", gaps)
	}
	status, err := manager.InspectAtlasProxy(ctx)
	if err != nil {
		t.Fatalf("InspectAtlasProxy: %v", err)
	}
	if len(status.Warnings) != 0 {
		t.Errorf("init-created proxy warnings = %q, want none", status.Warnings)
	}

	assertProcessHardened(ctx, t, d, atlasProxyContainer, proxyCapAdd)
	if got := cgroupPidsMax(ctx, t, d, atlasProxyContainer); got != "512" {
		t.Errorf("atlas-proxy pids.max = %q, want 512", got)
	}

	requireNginxWorkers := func(when string) {
		t.Helper()
		out, err := d.DockerCmd(ctx, t, "exec", atlasProxyContainer, "ps", "-o", "user,args").CombinedOutput()
		if err != nil {
			t.Fatalf("ps in atlas-proxy (%s): %v\n%s", when, err, out)
		}
		workers := 0
		for _, line := range strings.Split(string(out), "\n") {
			fields := strings.Fields(line)
			if len(fields) >= 2 && strings.Contains(line, "nginx: worker process") {
				if fields[0] != "nginx" {
					t.Errorf("nginx worker runs as %q, want nginx (%s): %s", fields[0], when, line)
				}
				workers++
			}
		}
		if workers == 0 {
			t.Fatalf("no nginx worker processes in atlas-proxy (%s):\n%s", when, out)
		}
	}
	requireNginxWorkers("before reload")

	// Stage, validate and activate (with reload) through the hardened proxy.
	name := deployRuntimeApp(ctx, t, manager, "hard-proxy")
	if _, err := manager.SyncProxyConfig(ctx); err != nil {
		t.Fatalf("SyncProxyConfig through hardened proxy: %v", err)
	}
	waitProxyStatus(ctx, t, name+".localhost", 200, 30*time.Second)
	requireNginxWorkers("after reload")

	// The readiness probe execs nc inside the hardened proxy.
	app := inspectContainer(ctx, t, manager, name)
	if got := manager.WaitForReady(ctx, app.ID, ReadinessOptions{Port: 80, Timeout: 20 * time.Second}); !got.Ready() {
		t.Fatalf("WaitForReady via hardened proxy = %+v (err %v), want ready", got, got.Err)
	}

	if err := manager.ValidateRunningProxy(ctx); err != nil {
		t.Fatalf("ValidateRunningProxy: %v", err)
	}
	t.Logf("hardened proxy %s served %s after reload", shortContainerID(proxy.ID), name)
}
