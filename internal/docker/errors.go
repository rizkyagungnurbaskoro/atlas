package docker

import "errors"

var (
	ErrNotFound  = errors.New("Application not found")
	ErrUnmanaged = errors.New("Container is not managed by Atlas")
	ErrConflict  = errors.New("Application state conflict")
	// Docker image errors.
	ErrImageNotFound   = errors.New("Docker image not found")
	ErrImagePullFailed = errors.New("Failed to pull Docker image")
	// ErrVolumeNotOwned reports that a named volume exists but is not an
	// Atlas-managed local volume owned by the deploying application.
	ErrVolumeNotOwned = errors.New("volume is not owned by this application")
	// ErrProxyNotRunning reports that atlas-proxy exists and is owned by
	// Atlas but is not running, so its routes cannot be read or updated.
	ErrProxyNotRunning = errors.New("atlas proxy is not running")
)
