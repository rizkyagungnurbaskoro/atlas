package main

import (
	"context"

	atlasdocker "github.com/rizkyagungnurbaskoro/atlas/internal/docker"
)

// initializationManager defines the Docker operations
// required to initialize Atlas infrastructure.
//
// It allows the initialization workflow to be tested
// independently of a running Docker Engine.
type initializationManager interface {
	EnsureAtlasNetwork(ctx context.Context) error

	InspectAtlasProxy(
		ctx context.Context,
	) (atlasdocker.ProxyStatus, error)

	CreateAtlasProxy(
		ctx context.Context,
		configPath string,
	) (string, error)

	StartAtlasProxy(
		ctx context.Context,
		configPath string,
	) error

	EnsureAtlasProxyRestartPolicy(ctx context.Context) error

	ValidateRunningProxy(ctx context.Context) error
}

// Compile-time verification that the real Docker manager
// implements the initialization interface.
var _ initializationManager = (*atlasdocker.Manager)(nil)
