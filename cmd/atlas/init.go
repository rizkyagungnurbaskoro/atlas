package main

import (
	"context"
	"fmt"
	"time"

	atlasdocker "github.com/rizkyagungnurbaskoro/atlas/internal/docker"
)

const initializationTimeout = 120 * time.Second

// initAtlas is the CLI entry point for infrastructure initialization.
func initAtlas() error {
	ctx, cancel := context.WithTimeout(
		context.Background(),
		initializationTimeout,
	)
	defer cancel()

	fmt.Println("Initializing Atlas...")

	manager, err := atlasdocker.NewManager()
	if err != nil {
		return fmt.Errorf("connect to Docker: %w", err)
	}
	defer manager.Close()

	configPath, err := ensureNginxConfig()
	if err != nil {
		return fmt.Errorf("initialize Nginx configuration: %w", err)
	}

	return initializeInfrastructure(
		ctx,
		manager,
		configPath,
		waitForProxyReady,
	)
}

// initializeInfrastructure orchestrates Atlas initialization.
// Dependencies are injected to allow isolated testing.
func initializeInfrastructure(
	ctx context.Context,
	manager initializationManager,
	configPath string,
	checkReady func(context.Context) error,
) error {
	if err := manager.EnsureAtlasNetwork(ctx); err != nil {
		return fmt.Errorf("initialize Atlas network: %w", err)
	}
	fmt.Println("✓ Docker network atlas-network is ready")
	fmt.Printf("✓ Nginx configuration ready: %s\n", configPath)

	status, err := manager.InspectAtlasProxy(ctx)
	if err != nil {
		return fmt.Errorf("inspect Atlas proxy: %w", err)
	}

	if !status.Exists {
		fmt.Println("Creating Atlas proxy...")

		id, err := manager.CreateAtlasProxy(ctx, configPath)
		if err != nil {
			return fmt.Errorf("create Atlas proxy: %w", err)
		}

		fmt.Printf("✓ Atlas proxy created: %s\n", id)
	} else {
		fmt.Println("✓ Existing Atlas proxy detected")
	}

	if err := manager.StartAtlasProxy(ctx, configPath); err != nil {
		return fmt.Errorf("initialize Atlas proxy: %w", err)
	}

	fmt.Println("✓ Atlas proxy configuration is valid")
	fmt.Println("✓ Atlas proxy is running")

	// Upgrade proxies created before restart policies were applied.
	// Runs after StartAtlasProxy validated the container, so only a
	// verified Atlas proxy is ever updated.
	if err := manager.EnsureAtlasProxyRestartPolicy(ctx); err != nil {
		return fmt.Errorf("ensure Atlas proxy restart-policy: %w", err)
	}

	fmt.Println("✓ Atlas proxy restart policy is unless-stopped")

	if err := manager.ValidateRunningProxy(ctx); err != nil {
		return fmt.Errorf("Atlas proxy health check failed: %w", err)
	}

	fmt.Println("✓ Active Nginx configuration is valid")

	if err := checkReady(ctx); err != nil {
		return fmt.Errorf("Atlas proxy HTTP readiness check failed: %w", err)
	}

	fmt.Println("✓ Atlas proxy HTTP readiness verified")
	fmt.Println("Atlas initialization completed successfully.")

	return nil
}
