package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/rizkyagungnurbaskoro/atlas/internal/appaddr"
	atlasdocker "github.com/rizkyagungnurbaskoro/atlas/internal/docker"
)

const initializationTimeout = 120 * time.Second

// initAtlas is the CLI entry point for infrastructure initialization.
func initAtlas() error {
	// Fail fast, before Docker is contacted, on an invalid proxy address.
	proxyAddr, _, err := appaddr.LoadProxyAddr(os.LookupEnv)
	if err != nil {
		return fmt.Errorf("configuration error: %w", err)
	}

	ctx, cancel := context.WithTimeout(
		context.Background(),
		initializationTimeout,
	)
	defer cancel()

	fmt.Println("Initializing Atlas...")
	writeAtlasHomeNotice(os.Stderr)

	manager, err := atlasdocker.NewManagerWithConfig(atlasdocker.Config{ProxyAddr: proxyAddr})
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
		func(ctx context.Context) error {
			return waitForProxyReadyAt(ctx, proxyReadinessURL(proxyAddr))
		},
	)
}

// writeAtlasHomeNotice tells the user, on w (stderr in initAtlas), that
// ATLAS_HOME is unset and the current directory holds the proxy
// configuration, so a later atlas init from another directory would use a
// different one. It writes nothing when ATLAS_HOME is set, or when the
// directory cannot be resolved (ensureNginxConfig reports that error).
func writeAtlasHomeNotice(w io.Writer) {
	if strings.TrimSpace(os.Getenv("ATLAS_HOME")) != "" {
		return
	}

	home, err := atlasHome()
	if err != nil {
		return
	}

	fmt.Fprintf(w, "Note: ATLAS_HOME is not set or empty; using the current directory %s. "+
		"Set ATLAS_HOME to a fixed directory so later runs of atlas init use the same proxy configuration.\n", home)
}

// writeProxyWarnings prints each proxy upgrade warning on its own line.
func writeProxyWarnings(w io.Writer, warnings []string) {
	for _, warning := range warnings {
		fmt.Fprintf(w, "Warning: %s\n", warning)
	}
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

	// Upgrade notices for a proxy created by an older Atlas (legacy
	// image, no runtime hardening). They never fail init: the proxy is
	// valid and is never recreated automatically.
	writeProxyWarnings(os.Stderr, status.Warnings)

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
