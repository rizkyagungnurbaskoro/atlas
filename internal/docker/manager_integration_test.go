package docker

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/client"
)

func TestDeployCanceledAfterCreate(t *testing.T) {
	// Only run when explicitly requested.
	if os.Getenv("ATLAS_INTEGRATION_TEST") != "1" {
		t.Skip("Docker integration tests disabled")
	}

	manager, err := NewManager()
	if err != nil {
		t.Fatalf("create Docker manager: %v", err)
	}
	defer manager.Close()

	const imageName = "nginx:stable-alpine"

	// Require the image to be cached to avoid downloading.
	_, err = manager.client.ImageInspect(
		context.Background(),
		imageName,
	)
	if err != nil {
		t.Fatalf("required local image unavailable: %v", err)
	}

	name := fmt.Sprintf(
		"atlas-cancel-%d",
		time.Now().UnixNano(),
	)

	// Safety cleanup in case the test fails.
	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(
			context.Background(),
			10*time.Second,
		)
		defer cancel()

		_, _ = manager.client.ContainerRemove(
			cleanupCtx,
			name,
			client.ContainerRemoveOptions{
				Force: true,
			},
		)
	})

	spec := DeploySpec{
		Name:          name,
		Image:         imageName,
		HostPort:      8107,
		ContainerPort: 80,
		MemoryMB:      256,
		CPUs:          0.5,
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	createdEventSeen := false

	// Cancel immediately after Docker confirms creation.
	reporter := func(event DeployEvent) {
		if event.Stage == "container" &&
			event.Message == "Container created: "+name {

			createdEventSeen = true
			cancel()
		}
	}

	_, err = manager.DeployFromSpecWithProgress(
		ctx,
		spec,
		reporter,
	)

	if !createdEventSeen {
		t.Fatalf(
			"container-created event was not emitted; deployment error: %v",
			err,
		)
	}

	// The deployment must return a cancellation error.
	if !errors.Is(err, context.Canceled) {
		t.Fatalf(
			"expected context.Canceled, got %v",
			err,
		)
	}

	// Inspect using a fresh context, not the canceled one.
	checkCtx, checkCancel := context.WithTimeout(
		context.Background(),
		10*time.Second,
	)
	defer checkCancel()

	_, err = manager.client.ContainerInspect(
		checkCtx,
		name,
		client.ContainerInspectOptions{},
	)

	if err == nil {
		t.Fatal("container still exists after cancellation")
	}

	if !errdefs.IsNotFound(err) {
		t.Fatalf("unexpected inspect error: %v", err)
	}

	t.Log("PASS: canceled deployment cleaned up its container")
}

func TestDeployEnvironmentVariables(t *testing.T) {
	// Run only when integration testing is enabled.
	if os.Getenv("ATLAS_INTEGRATION_TEST") != "1" {
		t.Skip("Docker integration tests disabled")
	}

	manager, err := NewManager()
	if err != nil {
		t.Fatalf("create Docker manager: %v", err)
	}

	// Close the manager after container cleanup.
	t.Cleanup(func() {
		manager.Close()
	})

	ctx, cancel := context.WithTimeout(
		context.Background(),
		90*time.Second,
	)
	defer cancel()

	const imageName = "nginx:stable-alpine"

	// Require a cached image for predictable testing.
	_, err = manager.client.ImageInspect(ctx, imageName)
	if err != nil {
		t.Fatalf("required local image unavailable: %v", err)
	}

	name := fmt.Sprintf(
		"atlas-env-it-%d",
		time.Now().UnixNano(),
	)

	// Always remove the test container.
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(
			context.Background(),
			10*time.Second,
		)
		defer cleanupCancel()

		_, err := manager.client.ContainerRemove(
			cleanupCtx,
			name,
			client.ContainerRemoveOptions{
				Force: true,
			},
		)

		if err != nil && !errdefs.IsNotFound(err) {
			t.Errorf("cleanup test container: %v", err)
		}
	})

	spec := DeploySpec{
		Name:          name,
		Image:         imageName,
		HostPort:      8111,
		ContainerPort: 80,
		MemoryMB:      256,
		CPUs:          0.5,
		Env: map[string]string{
			"APP_ENV":    "production",
			"LOG_LEVEL":  "debug",
			"ATLAS_TEST": "hello-from-atlas",
		},
	}

	// Deploy using the real Docker Manager.
	_, err = manager.DeployFromSpec(ctx, spec)
	if err != nil {
		t.Fatalf("deploy application: %v", err)
	}

	// Inspect the created container.
	result, err := manager.client.ContainerInspect(
		ctx,
		name,
		client.ContainerInspectOptions{},
	)
	if err != nil {
		t.Fatalf("inspect container: %v", err)
	}

	if result.Container.Config == nil {
		t.Fatal("container configuration unavailable")
	}

	// Verify every requested environment variable.
	envVars := result.Container.Config.Env

	for key, value := range spec.Env {
		expected := key + "=" + value

		if !slices.Contains(envVars, expected) {
			t.Errorf(
				"environment variable %s was not configured correctly",
				key,
			)
		}
	}

	t.Log("PASS: Docker received all environment variables")
}
