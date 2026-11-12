package docker

import (
	"context"
	"errors"
	"fmt"
	"os"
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
