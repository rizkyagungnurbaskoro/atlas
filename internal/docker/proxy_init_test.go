package docker

import (
	"context"
	"testing"
	"time"
)

func TestInspectAtlasProxyIntegration(t *testing.T) {
	manager, err := NewManager()
	if err != nil {
		t.Skipf("Docker client unavailable: %v", err)
	}
	defer manager.Close()

	ctx, cancel := context.WithTimeout(
		context.Background(),
		10*time.Second,
	)
	defer cancel()

	status, err := manager.InspectAtlasProxy(ctx)
	if err != nil {
		t.Fatalf("inspect Atlas proxy: %v", err)
	}

	if !status.Exists {
		t.Skip("atlas-proxy does not exist")
	}

	if status.Image == "" {
		t.Fatal("existing proxy has an empty image name")
	}

	t.Logf(
		"Proxy exists=%t, running=%t, image=%s",
		status.Exists,
		status.Running,
		status.Image,
	)
}
