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

	// Redeploy errors (docs/adr/0009-redeploy-rollback.md). Errors that
	// carry ErrPreviousExists, ErrPreviousUnmanaged, ErrAnonymousVolume
	// ErrPreviousByNameOnly or ErrTwoVersions also match ErrConflict.
	//
	// ErrPreviousExists reports that <name>_previous exists, so a
	// redeploy is incomplete or another one is running.
	ErrPreviousExists = errors.New("a previous version of this application exists")
	// ErrAnonymousVolume reports that the current container keeps data
	// in an anonymous volume, which a recreated container would not get.
	ErrAnonymousVolume = errors.New("current container stores data in an anonymous volume")
	// ErrNoPreviousVersion reports that there is no <name>_previous to
	// roll back to.
	ErrNoPreviousVersion = errors.New("no previous version to roll back to")
	// ErrPreviousUnmanaged reports that a container named
	// <name>_previous exists that is not an Atlas-managed version of the
	// application; it must be resolved manually.
	ErrPreviousUnmanaged = errors.New("a container named <name>_previous exists that Atlas does not manage")
	// ErrPreviousByNameOnly reports that a <name>_previous container was
	// addressed by ID or ID prefix; it may only be managed by its exact
	// name, which the controller locks for the application.
	ErrPreviousByNameOnly = errors.New("a previous version can only be managed by its <name>_previous name")
	// ErrTwoVersions reports that starting or restarting a container
	// would run both <name> and <name>_previous (ADR-0009, I1).
	ErrTwoVersions = errors.New("starting this container would run two versions of the application")
)
