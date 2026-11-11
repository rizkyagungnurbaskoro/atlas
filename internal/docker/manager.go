package docker

import (
	"context"
	"fmt"
	"net/netip"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"
)

type App struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Image  string `json:"image"`
	State  string `json:"state"`
	Status string `json:"status"`
}

type Manager struct {
	client *client.Client
}

// NewManager initializes the Docker client.
func NewManager() (*Manager, error) {
	cli, err := client.New(client.FromEnv)
	if err != nil {
		return nil, fmt.Errorf("create Docker client: %w", err)
	}

	return &Manager{client: cli}, nil
}

// Close releases Docker client resources.
func (m *Manager) Close() error {
	return m.client.Close()
}

// DeployApp creates and starts an Atlas-managed Nginx container.
func (m *Manager) DeployApp(ctx context.Context) (string, error) {
	const (
		appName = "atlas-web"
		image   = "nginx:alpine"
	)

	// Define the container's exposed port.
	port := network.MustParsePort("80/tcp")

	// Configure the application container.
	config := &container.Config{
		Image: image,
		Labels: map[string]string{
			"atlas.managed": "true",
			"atlas.app":     appName,
		},
		ExposedPorts: network.PortSet{
			port: struct{}{},
		},
	}

	// Configure port mapping and resource limits.
	hostConfig := &container.HostConfig{
		PortBindings: network.PortMap{
			port: []network.PortBinding{
				{
					HostIP:   netip.MustParseAddr("127.0.0.1"),
					HostPort: "8081",
				},
			},
		},
		Resources: container.Resources{
			Memory:   256 * 1024 * 1024,
			NanoCPUs: 500_000_000,
		},
	}

	// Create the Docker container.
	result, err := m.client.ContainerCreate(
		ctx,
		client.ContainerCreateOptions{
			Name:       appName,
			Config:     config,
			HostConfig: hostConfig,
		},
	)
	if err != nil {
		return "", fmt.Errorf("create container: %w", err)
	}

	// Start the created container.
	_, err = m.client.ContainerStart(
		ctx,
		result.ID,
		client.ContainerStartOptions{},
	)
	if err != nil {
		return "", fmt.Errorf(
			"start container %s: %w",
			result.ID,
			err,
		)
	}

	return result.ID, nil
}

// ListApps returns only Atlas-managed Docker containers.
func (m *Manager) ListApps(ctx context.Context) ([]App, error) {
	result, err := m.client.ContainerList(
		ctx,
		client.ContainerListOptions{
			All: true,
		},
	)
	if err != nil {
		return nil, fmt.Errorf("list Docker containers: %w", err)
	}

	apps := make([]App, 0)

	for _, c := range result.Items {
		// Ignore containers not managed by Atlas.
		if c.Labels["atlas.managed"] != "true" {
			continue
		}

		name := ""
		if len(c.Names) > 0 {
			name = c.Names[0]
		}

		apps = append(apps, App{
			ID:     c.ID,
			Name:   name,
			Image:  c.Image,
			State:  string(c.State),
			Status: c.Status,
		})
	}

	return apps, nil
}
