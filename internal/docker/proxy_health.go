package docker

import (
	"context"
	"fmt"
)

// ValidateRunningProxy checks the active Nginx configuration
// inside the running Atlas proxy.
//
// It does not reload or modify Nginx configuration.
func (m *Manager) ValidateRunningProxy(
	ctx context.Context,
) error {
	status, err := m.InspectAtlasProxy(ctx)
	if err != nil {
		return fmt.Errorf("inspect Atlas proxy: %w", err)
	}

	if !status.Exists {
		return fmt.Errorf("Atlas proxy does not exist")
	}

	if !status.Running {
		return fmt.Errorf("Atlas proxy is not running")
	}

	output, err := m.execProxyCommand(ctx, "nginx -t")
	if err != nil {
		return fmt.Errorf(
			"validate active Nginx configuration: %w; output: %s",
			err,
			output,
		)
	}

	return nil
}
