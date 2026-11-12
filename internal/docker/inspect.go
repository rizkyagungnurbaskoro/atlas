package docker

import (
	"context"
	"fmt"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/client"
)

// AppDetail contains information about an Atlas application.
type AppDetail struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Image   string `json:"image"`
	State   string `json:"state"`
	Running bool   `json:"running"`
}

// InspectApp retrieves information about an Atlas-managed container.
func (m *Manager) InspectApp(
	ctx context.Context,
	containerID string,
) (*AppDetail, error) {
	if containerID == "" {
		return nil, fmt.Errorf("container ID cannot be empty")
	}

	result, err := m.client.ContainerInspect(
		ctx,
		containerID,
		client.ContainerInspectOptions{},
	)
	if err != nil {
		if errdefs.IsNotFound(err) {
			return nil, fmt.Errorf("%w: %s", ErrNotFound, containerID)
		}
		return nil, fmt.Errorf("inspect container: %w", err)
	}

	c := result.Container

	// Verify Atlas ownership.
	if c.Config == nil ||
		c.Config.Labels["atlas.managed"] != "true" {
		return nil, ErrUnmanaged
	}

	if c.State == nil {
		return nil, fmt.Errorf("container state unavailable")
	}

	return &AppDetail{
		ID:      c.ID,
		Name:    c.Name,
		Image:   c.Config.Image,
		State:   string(c.State.Status),
		Running: c.State.Running,
	}, nil
}
