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
)
