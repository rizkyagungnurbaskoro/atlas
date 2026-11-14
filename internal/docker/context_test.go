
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

// Ensure the os package remains available for future
// environment-related test cases.
var _ = os.Getenv
