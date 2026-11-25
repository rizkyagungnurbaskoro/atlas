package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/rizkyagungnurbaskoro/atlas/internal/docker"
)

// main is a development tool. It uses the default base domain
// (localhost) and ignores ATLAS_BASE_DOMAIN, so with a custom base it
// reports every app as skipped (hostname mismatch).
func main() {
	ctx, cancel := context.WithTimeout(
		context.Background(),
		60*time.Second,
	)
	defer cancel()

	manager, err := docker.NewManager()
	if err != nil {
		fmt.Fprintln(os.Stderr, "Docker connection:", err)
		os.Exit(1)
	}
	defer manager.Close()

	// Stage generated routes inside the proxy container.

	// Stage generated routes inside the proxy container.
	if len(os.Args) == 2 && os.Args[1] == "--stage" {
		if err := manager.StageProxyConfig(ctx); err != nil {
			fmt.Fprintln(os.Stderr, "Stage proxy config:", err)
			os.Exit(1)
		}

		fmt.Println("Proxy candidate staged")
		return
	}

	// Validate the staged configuration.
	if len(os.Args) == 2 && os.Args[1] == "--validate" {
		output, err := manager.ValidateStagedProxyConfig(ctx)
		if err != nil {
			fmt.Fprintln(os.Stderr, "Proxy validation:", err)
			os.Exit(1)
		}

		fmt.Print(output)
		fmt.Println("Proxy candidate validation PASSED")
		return
	}

	// Regenerate and activate routes in one operation.
	if len(os.Args) == 2 && os.Args[1] == "--sync" {
		output, err := manager.SyncProxyConfig(ctx)
		if err != nil {
			fmt.Fprintln(os.Stderr, "Proxy sync:", err)
			os.Exit(1)
		}

		fmt.Print(output)
		fmt.Println("Atlas proxy synchronization completed")
		return
	}

	// Activate the staged configuration with rollback protection.
	if len(os.Args) == 2 && os.Args[1] == "--activate" {
		output, err := manager.ActivateStagedProxyConfig(ctx)
		if err != nil {
			fmt.Fprintln(os.Stderr, "Proxy activation:", err)
			os.Exit(1)
		}

		fmt.Print(output)
		return
	}

	// Discover running Atlas applications and
	// generate their Nginx configuration.
	var config string

	if len(os.Args) == 2 && os.Args[1] == "--apps-only" {
		// Generate application routes without a default server.
		routes, err := manager.DiscoverProxyRoutes(ctx)
		if err != nil {
			fmt.Fprintln(os.Stderr, "Discover routes:", err)
			os.Exit(1)
		}

		config, err = docker.GenerateNginxAppServers(routes)
		if err != nil {
			fmt.Fprintln(os.Stderr, "Generate app routes:", err)
			os.Exit(1)
		}
	} else {
		// Preserve the existing full-configuration behavior.
		config, err = manager.BuildProxyConfig(ctx)
		if err != nil {
			fmt.Fprintln(os.Stderr, "Generate proxy config:", err)
			os.Exit(1)
		}
	}

	fmt.Print(config)
}
