package docker

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/client"
)

// ensureImage checks whether an image exists locally.
// If the image is missing, it pulls it from the registry.
// ensureImage preserves the existing deployment behavior.
func (m *Manager) ensureImage(ctx context.Context, imageName string) error {
	return m.ensureImageWithProgress(ctx, imageName, nil)
}

// ensureImageWithProgress checks and pulls images while
// optionally reporting progress.
func (m *Manager) ensureImageWithProgress(
	ctx context.Context,
	imageName string,
	reporter ProgressReporter,
) error {
	reportProgress(reporter, "image", "Checking image: "+imageName)
	// Step 1: Inspect the local image.
	_, err := m.client.ImageInspect(ctx, imageName)

	if err == nil {
		log.Printf("image cache hit: %s", imageName)

		reportProgress(
			reporter,
			"image",
			"Using cached image: "+imageName,
		)

		return nil
	}

	// Only pull when the image is not found.
	// Other errors may indicate Docker connectivity problems.
	if !errdefs.IsNotFound(err) {
		return fmt.Errorf("inspect image %s: %w", imageName, err)
	}

	// Step 2: Pull the missing image.
	log.Printf("pulling missing image: %s", imageName)
	started := time.Now()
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

	// Step 3: Process Docker image-pull progress events.
	lastStatus := make(map[string]string)

	for event, streamErr := range response.JSONMessages(ctx) {
		if streamErr != nil {
			return classifyImagePullError(imageName, streamErr)
		}

		// Preserve image error classification.
		if event.Error != nil {
			if event.Error.Code == http.StatusNotFound {
				return fmt.Errorf(
					"%w: image %s: %w",
					ErrImageNotFound,
					imageName,
					event.Error,
				)
			}

			return classifyImagePullError(imageName, event.Error)
		}

		// Skip empty or unchanged status messages; report each new one.
		if event.Status == "" ||
			lastStatus[event.ID] == event.Status {
			continue
		}

		lastStatus[event.ID] = event.Status

		message := event.Status
		if event.ID != "" {
			message = fmt.Sprintf(
				"Layer %s: %s",
				event.ID,
				event.Status,
			)
		}
		reportProgress(reporter, "image", message)

		if event.ID != "" {
			log.Printf(
				"image pull [%s] layer %s: %s",
				imageName,
				event.ID,
				event.Status,
			)
		} else {
			log.Printf(
				"image pull [%s]: %s",
				imageName,
				event.Status,
			)
		}
	}

	// Ensure a canceled stream is not treated as success.
	if err := ctx.Err(); err != nil {
		return classifyImagePullError(imageName, err)
	}

	log.Printf(
		"image pull complete: %s (duration: %s)",
		imageName,
		time.Since(started).Round(time.Millisecond),
	)
	reportProgress(
		reporter,
		"image",
		"Image ready: "+imageName,
	)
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
