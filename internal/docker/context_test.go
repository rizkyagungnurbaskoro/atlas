package docker

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestResolveDockerHostExplicitOverride(t *testing.T) {
	t.Setenv("DOCKER_CONTEXT", "")
	t.Setenv("DOCKER_HOST", "unix:///tmp/atlas-test.sock")

	host, err := resolveDockerHost()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	expected := "unix:///tmp/atlas-test.sock"
	if host != expected {
		t.Fatalf("expected %q, got %q", expected, host)
	}
}

func TestResolveDockerHostActiveContext(t *testing.T) {
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("Docker CLI is not installed")
	}

	t.Setenv("DOCKER_CONTEXT", "")
	t.Setenv("DOCKER_HOST", "")

	contextOutput, err := exec.Command(
		"docker", "context", "show",
	).Output()
	if err != nil {
		t.Skipf("cannot determine Docker context: %v", err)
	}

	contextName := strings.TrimSpace(string(contextOutput))

	endpointOutput, err := exec.Command(
		"docker",
		"context",
		"inspect",
		contextName,
		"--format",
		"{{.Endpoints.docker.Host}}",
	).Output()
	if err != nil {
		t.Skipf("cannot inspect Docker context: %v", err)
	}

	expected := strings.TrimSpace(string(endpointOutput))
	if !strings.HasPrefix(expected, "unix://") {
		t.Skip("active context does not use a Unix socket")
	}

	host, err := resolveDockerHost()
	if err != nil {
		t.Fatalf("failed to resolve Docker host: %v", err)
	}

	if host != expected {
		t.Fatalf("expected %q, got %q", expected, host)
	}
}

func TestResolveDockerHostContextPrecedence(t *testing.T) {
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("Docker CLI is not installed")
	}

	t.Setenv("DOCKER_HOST", "unix:///tmp/ignored.sock")
	t.Setenv("DOCKER_CONTEXT", "default")

	endpointOutput, err := exec.Command(
		"docker",
		"context",
		"inspect",
		"default",
		"--format",
		"{{.Endpoints.docker.Host}}",
	).Output()
	if err != nil {
		t.Skipf("cannot inspect default context: %v", err)
	}

	expected := strings.TrimSpace(string(endpointOutput))
	if !strings.HasPrefix(expected, "unix://") {
		t.Skip("default context does not use a Unix socket")
	}

	host, err := resolveDockerHost()
	if err != nil {
		t.Fatalf("failed to resolve Docker host: %v", err)
	}

	if host != expected {
		t.Fatalf("expected %q, got %q", expected, host)
	}
}

func TestResolveDockerHostRejectsUnsupportedScheme(t *testing.T) {
	tests := []struct {
		name string
		host string
	}{
		{name: "tcp", host: "tcp://127.0.0.1:2375"},
		{name: "ssh", host: "ssh://user@127.0.0.1"},
		{name: "http", host: "http://127.0.0.1:2375"},
		{name: "https", host: "https://127.0.0.1:2376"},
		{name: "npipe", host: "npipe:////./pipe/docker_engine"},
		{name: "fd", host: "fd://3"},
		{name: "uppercase unix scheme", host: "UNIX:///var/run/docker.sock"},
		{name: "unix without socket path", host: "unix://"},
		{name: "bare path without scheme", host: "/tmp/atlas-bare-socket.sock"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("DOCKER_CONTEXT", "")
			t.Setenv("DOCKER_HOST", tt.host)

			host, err := resolveDockerHost()
			if err == nil {
				t.Fatalf("resolveDockerHost() = %q, want error for %q", host, tt.host)
			}
			if host != "" {
				t.Errorf("host = %q on error, want empty", host)
			}
			for _, want := range []string{"DOCKER_HOST", "unix://"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q does not contain %q", err, want)
				}
			}
			if len(tt.host) > len("unix://") && strings.Contains(err.Error(), tt.host) {
				t.Errorf("error %q echoes configured DOCKER_HOST %q", err, tt.host)
			}
		})
	}
}

func TestNewClientRejectsNonUnixDockerHost(t *testing.T) {
	t.Setenv("DOCKER_CONTEXT", "")
	t.Setenv("DOCKER_HOST", "tcp://127.0.0.1:2375")

	cli, err := NewClient()
	if err == nil {
		if cli != nil {
			_ = cli.Close()
		}
		t.Fatal("NewClient() succeeded with a tcp:// DOCKER_HOST, want error")
	}
	if !strings.Contains(err.Error(), "DOCKER_HOST") || !strings.Contains(err.Error(), "unix://") {
		t.Fatalf("NewClient() error = %q, want clear DOCKER_HOST scheme message", err)
	}
}

// Ensure the os package remains available for future
// environment-related test cases.
var _ = os.Getenv
