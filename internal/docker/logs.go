package docker

import (
	"bytes"
	"context"
	"fmt"
	"io"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/client"
)

// GetAppLogs retrieves logs from an Atlas-managed container.
func (m *Manager) GetAppLogs(
	ctx context.Context,
	containerID string,
) (string, error) {
	if containerID == "" {
		return "", fmt.Errorf("container ID cannot be empty")
	}

	// Inspect container and verify ownership.
	result, err := m.client.ContainerInspect(
		ctx,
		containerID,
		client.ContainerInspectOptions{},
	)
	if err != nil {
		if errdefs.IsNotFound(err) {
			return "", fmt.Errorf("%w: %s", ErrNotFound, containerID)
		}
		return "", fmt.Errorf("inspect container: %w", err)
	}

	if result.Container.Config == nil ||
		result.Container.Config.Labels["atlas.managed"] != "true" {
		return "", ErrUnmanaged
	}

	// Request the last 100 log lines of the inspected container, never
	// the caller's reference: Docker resolves a reference by ID, then
	// name, then ID prefix, so it could select a different container than
	// the one whose ownership was checked.
	logStream, err := m.client.ContainerLogs(
		ctx,
		result.Container.ID,
		client.ContainerLogsOptions{
			ShowStdout: true,
			ShowStderr: true,
			Tail:       "100",
			Timestamps: true,
		},
	)
	if err != nil {
		return "", fmt.Errorf("retrieve container logs: %w", err)
	}
	defer logStream.Close()

	var buf bytes.Buffer

	// Restrict the amount of raw data read.
	reader := io.LimitReader(logStream, 1<<20)

	// TTY containers have an unframed log stream.
	if result.Container.Config.Tty {
		_, err = io.Copy(&buf, reader)
	} else {
		// Decode Docker's stdout/stderr framing.
		_, err = stdcopy.StdCopy(&buf, &buf, reader)
	}

	if err != nil {
		return "", fmt.Errorf("decode container logs: %w", err)
	}

	return buf.String(), nil
}
