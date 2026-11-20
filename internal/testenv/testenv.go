// Package testenv guards Atlas integration tests so they only ever run
// against a disposable Docker daemon.
//
// It is test-support code: it must never be imported by production code
// (cmd/... binaries or internal/docker). CI enforces this with
// `go list -deps`.
//
// A daemon is accepted only when:
//   - it is reached through ATLAS_TEST_DOCKER_HOST, which must be a
//     unix:// socket (DOCKER_HOST and Docker contexts are ignored);
//   - GET /info reports the engine label atlas.test.disposable=true;
//   - it is not Docker Desktop (no override exists);
//   - for the shared tier, its ID equals ATLAS_TEST_DAEMON_ID.
//
// Every refusal message contains the word "refusing".
package testenv

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/moby/moby/api/types/system"
	"github.com/moby/moby/client"
)

const (
	// EnvHost selects the disposable daemon. Required once any
	// integration gate is enabled; must start with unix://.
	EnvHost = "ATLAS_TEST_DOCKER_HOST"

	// EnvDaemonID pins the expected daemon ID. Required for the
	// shared tier; scripts/integration-test.sh exports it.
	EnvDaemonID = "ATLAS_TEST_DAEMON_ID"

	// Marker is the exact engine label a disposable daemon must carry.
	Marker = "atlas.test.disposable=true"

	refusing = "refusing to run integration tests"

	infoTimeout      = 5 * time.Second
	cliVerifyTimeout = 30 * time.Second
)

// Daemon is a verified disposable Docker daemon.
type Daemon struct {
	Host   string
	ID     string
	Name   string
	Client *client.Client

	cliOnce sync.Once
	cliErr  error
}

// Check queries info and returns an error containing "refusing" unless
// the daemon is marked disposable, is not Docker Desktop, and (when
// wantID is non-empty) has ID wantID. It performs no other requests.
func Check(
	ctx context.Context,
	info func(context.Context) (system.Info, error),
	wantID string,
) (system.Info, error) {
	got, err := info(ctx)
	if err != nil {
		return system.Info{}, fmt.Errorf("%s: query daemon info: %w", refusing, err)
	}

	if got.Name == "docker-desktop" || got.OperatingSystem == "Docker Desktop" {
		return got, fmt.Errorf(
			"%s: daemon %s (%s) is Docker Desktop (%s); integration tests never run against it",
			refusing, got.Name, got.ID, got.OperatingSystem,
		)
	}

	if !slices.Contains(got.Labels, Marker) {
		return got, fmt.Errorf(
			"%s: daemon %s (%s) is not marked %s",
			refusing, got.Name, got.ID, Marker,
		)
	}

	if wantID != "" && got.ID != wantID {
		return got, fmt.Errorf(
			"%s: daemon %s (%s) does not match %s=%s",
			refusing, got.Name, got.ID, EnvDaemonID, wantID,
		)
	}

	return got, nil
}

// config reads and validates the guard environment without contacting
// any daemon.
func config(getenv func(string) string, requireID bool) (host, wantID string, err error) {
	host = strings.TrimSpace(getenv(EnvHost))
	if host == "" {
		return "", "", fmt.Errorf(
			"%s: %s is not set; set %s to a disposable daemon socket (unix://...), see docs/testing-integration.md",
			refusing, EnvHost, EnvHost,
		)
	}
	// Require an absolute socket path (unix:///...), matching the
	// runner script, so relative paths cannot resolve differently.
	if !strings.HasPrefix(host, "unix:///") || len(host) == len("unix:///") {
		return "", "", fmt.Errorf(
			"%s: %s=%q must be a unix:// socket path",
			refusing, EnvHost, host,
		)
	}

	wantID = strings.TrimSpace(getenv(EnvDaemonID))
	if requireID && wantID == "" {
		return "", "", fmt.Errorf(
			"%s: %s is not set; shared-tier tests must be run via scripts/integration-test.sh",
			refusing, EnvDaemonID,
		)
	}

	return host, wantID, nil
}

// RequireDisposableDaemon fails t unless EnvHost names a disposable
// daemon (see package doc). requireID additionally pins the daemon to
// EnvDaemonID. It points DOCKER_HOST at the daemon and clears
// DOCKER_CONTEXT for the rest of the test so indirect clients and child
// processes resolve to the same daemon. The client is closed on cleanup.
func RequireDisposableDaemon(t testing.TB, requireID bool) *Daemon {
	t.Helper()

	host, wantID, err := config(os.Getenv, requireID)
	if err != nil {
		t.Fatal(err)
	}

	t.Setenv("DOCKER_HOST", host)
	t.Setenv("DOCKER_CONTEXT", "")

	// WithHost must come last so it overrides anything FromEnv applied.
	cli, err := client.New(client.FromEnv, client.WithHost(host))
	if err != nil {
		t.Fatalf("%s: create Docker client for %s: %v", refusing, host, err)
	}
	t.Cleanup(func() { _ = cli.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), infoTimeout)
	defer cancel()

	info, err := Check(ctx, func(ctx context.Context) (system.Info, error) {
		result, err := cli.Info(ctx, client.InfoOptions{})
		return result.Info, err
	}, wantID)
	if err != nil {
		t.Fatalf("%v (host %s)", err, host)
	}

	return &Daemon{Host: host, ID: info.ID, Name: info.Name, Client: cli}
}

// DockerCmd returns a docker CLI command pinned to d: `--host d.Host`,
// DOCKER_HOST=d.Host, no DOCKER_CONTEXT, and an empty per-test
// DOCKER_CONFIG. On first use it verifies that the CLI reaches the same
// daemon ID as the SDK and fails t otherwise.
func (d *Daemon) DockerCmd(ctx context.Context, t testing.TB, args ...string) *exec.Cmd {
	t.Helper()

	d.cliOnce.Do(func() { d.cliErr = d.verifyCLI(ctx, t) })
	if d.cliErr != nil {
		t.Fatal(d.cliErr)
	}

	return d.command(ctx, t, args...)
}

func (d *Daemon) command(ctx context.Context, t testing.TB, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "docker", dockerArgs(d.Host, args)...)
	cmd.Env = dockerEnv(os.Environ(), d.Host, t.TempDir())
	return cmd
}

func (d *Daemon) verifyCLI(ctx context.Context, t testing.TB) error {
	ctx, cancel := context.WithTimeout(ctx, cliVerifyTimeout)
	defer cancel()

	output, err := d.command(ctx, t, "info", "--format", "{{.ID}}").Output()
	if err != nil {
		return fmt.Errorf("%s: docker CLI info against %s: %w", refusing, d.Host, err)
	}
	if got := strings.TrimSpace(string(output)); got != d.ID {
		return fmt.Errorf(
			"%s: CLI and SDK target different daemons (CLI %q, SDK %q, host %s)",
			refusing, got, d.ID, d.Host,
		)
	}
	return nil
}

// dockerArgs prefixes args with --host so the CLI cannot fall back to
// a context or default socket.
func dockerArgs(host string, args []string) []string {
	return append([]string{"--host", host}, args...)
}

// dockerEnv returns environ without DOCKER_HOST, DOCKER_CONTEXT and
// DOCKER_CONFIG, plus DOCKER_HOST=host and DOCKER_CONFIG=configDir.
func dockerEnv(environ []string, host, configDir string) []string {
	env := make([]string, 0, len(environ)+2)
	for _, kv := range environ {
		key, _, _ := strings.Cut(kv, "=")
		switch key {
		case "DOCKER_HOST", "DOCKER_CONTEXT", "DOCKER_CONFIG":
			continue
		}
		env = append(env, kv)
	}
	return append(env, "DOCKER_HOST="+host, "DOCKER_CONFIG="+configDir)
}
