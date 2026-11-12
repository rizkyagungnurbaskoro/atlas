package docker

import (
	"context"
	"fmt"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/client"
)

// ensureImage checks whether an image exists locally.
// If the image is missing, it pulls it from the registry.
func (m *Manager) ensureImage(ctx context.Context, imageName string) error {
	// Step 1: Inspect the local image.
	_, err := m.client.ImageInspect(ctx, imageName)

	if err == nil {
		// Image already exists locally.
		return nil
	}

	// Only pull when the image is not found.
	// Other errors may indicate Docker connectivity problems.
	if !errdefs.IsNotFound(err) {
		return fmt.Errorf("inspect image %s: %w", imageName, err)
	}

	// Step 2: Pull the missing image.
	response, err := m.client.ImagePull(
		ctx,
		imageName,
		client.ImagePullOptions{},
	)
	if err != nil {
		return classifyImagePullError(imageName, err)
	}
	defer response.Close()

	// Step 3: Wait until the pull completes.
	if err := response.Wait(ctx); err != nil {
		return classifyImagePullError(imageName, err)
	}

	return nil
}

// classifyImagePullError converts Docker pull errors
// into Atlas-specific errors.
func classifyImagePullError(imageName string, err error) error {
	if errdefs.IsNotFound(err) {
		return fmt.Errorf(
			"%w: image %s: %w",
			ErrImageNotFound,
			imageName,
			err,
		)
	}

	return fmt.Errorf(
		"%w: image %s: %w",
		ErrImagePullFailed,
		imageName,
		err,
	)
}
