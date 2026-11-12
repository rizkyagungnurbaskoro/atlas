package docker

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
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

func TestVolumePersistsAcrossRecreation(t *testing.T) {
	if os.Getenv("ATLAS_INTEGRATION_TEST") != "1" {
		t.Skip("Docker integration tests disabled")
	}

	manager, err := NewManager()
	if err != nil {
		t.Fatalf("create Docker manager: %v", err)
	}
	defer manager.Close()

	ctx, cancel := context.WithTimeout(
		context.Background(),
		90*time.Second,
	)
	defer cancel()

	// Use unique resource names.
	id := time.Now().UnixNano()
	volumeName := fmt.Sprintf("atlas-persist-it-%d", id)
	nameA := fmt.Sprintf("atlas-persist-a-%d", id)
	nameB := fmt.Sprintf("atlas-persist-b-%d", id)

	// Clean up only resources belonging to this test.
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(
			context.Background(),
			15*time.Second,
		)
		defer cleanupCancel()

		for _, name := range []string{nameA, nameB} {
			_, err := manager.client.ContainerRemove(
				cleanupCtx,
				name,
				client.ContainerRemoveOptions{Force: true},
			)
			if err != nil && !errdefs.IsNotFound(err) {
				t.Errorf("cleanup container %s: %v", name, err)
			}
		}

		_, err := manager.client.VolumeRemove(
			cleanupCtx,
			volumeName,
			client.VolumeRemoveOptions{},
		)
		if err != nil && !errdefs.IsNotFound(err) {
			t.Errorf("cleanup volume %s: %v", volumeName, err)
		}
	})

	// Require an image already available locally.
	_, err = manager.client.ImageInspect(
		ctx,
		"nginx:stable-alpine",
	)
	if err != nil {
		t.Fatalf("test image unavailable: %v", err)
	}

	spec := DeploySpec{
		Name:          nameA,
		Image:         "nginx:stable-alpine",
		HostPort:      8122,
		ContainerPort: 80,
		MemoryMB:      256,
		CPUs:          0.5,
		Volumes: []VolumeSpec{
			{
				Name:          volumeName,
				ContainerPath: "/data",
			},
		},
	}

	// Deploy Container A.
	if _, err := manager.DeployFromSpec(ctx, spec); err != nil {
		t.Fatalf("deploy Container A: %v", err)
	}

	// Write persistent data.
	output, err := exec.CommandContext(
		ctx,
		"docker", "exec", nameA,
		"sh", "-c",
		"printf atlas-persistence-ok > /data/checkpoint.txt",
	).CombinedOutput()

	if err != nil {
		t.Fatalf("write data: %v: %s", err, output)
	}

	// Stop and delete Container A through Atlas.
	if err := manager.StopApp(ctx, nameA); err != nil {
		t.Fatalf("stop Container A: %v", err)
	}

	if err := manager.DeleteApp(ctx, nameA); err != nil {
		t.Fatalf("delete Container A: %v", err)
	}

	// Verify the named volume survives deletion.
	_, err = manager.client.VolumeInspect(
		ctx,
		volumeName,
		client.VolumeInspectOptions{},
	)
	if err != nil {
		t.Fatalf("volume disappeared: %v", err)
	}

	// Deploy Container B with the same volume.
	spec.Name = nameB

	if _, err := manager.DeployFromSpec(ctx, spec); err != nil {
		t.Fatalf("deploy Container B: %v", err)
	}

	// Read the data written by Container A.
	output, err = exec.CommandContext(
		ctx,
		"docker", "exec", nameB,
		"cat", "/data/checkpoint.txt",
	).CombinedOutput()

	if err != nil {
		t.Fatalf("read persistent data: %v: %s", err, output)
	}

	if strings.TrimSpace(string(output)) != "atlas-persistence-ok" {
		t.Fatalf("unexpected persisted data: %q", output)
	}

	t.Log("PASS: data survived container deletion and recreation")
}
