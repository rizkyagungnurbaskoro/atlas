package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/rizkyagungnurbaskoro/atlas/internal/appaddr"
	"github.com/rizkyagungnurbaskoro/atlas/internal/buildinfo"
	"github.com/rizkyagungnurbaskoro/atlas/internal/controladdr"
	atlasdocker "github.com/rizkyagungnurbaskoro/atlas/internal/docker"
)

type AppManager interface {
	ListApps(ctx context.Context) ([]atlasdocker.App, error)

	//Get App logs and inspect
	GetAppLogs(ctx context.Context, containerID string) (string, error)
	InspectApp(ctx context.Context, containerID string) (*atlasdocker.AppDetail, error)
	// Dynamic deployment method
	DeployFromSpec(
		ctx context.Context,
		spec atlasdocker.DeploySpec,
	) (string, error)

	// Application lifecycle methods
	StopApp(ctx context.Context, containerID string) error
	StartApp(ctx context.Context, containerID string) error
	RestartApp(ctx context.Context, containerID string) error
	DeleteApp(ctx context.Context, containerID string) error
}

var _ ProgressAppManager = (*atlasdocker.Manager)(nil)

// ProgressAppManager supports deployment progress callbacks.
type ProgressAppManager interface {
	DeployFromSpecWithProgress(
		ctx context.Context,
		spec atlasdocker.DeploySpec,
		reporter atlasdocker.ProgressReporter,
	) (string, error)
}

var _ AppManager = (*atlasdocker.Manager)(nil)

// newRouter builds the router with its own proxy syncer, which is never
// run in the background. Tests use it; main shares one syncer through
// newRouterWithSyncer.
func newRouter(manager AppManager) http.Handler {
	return newRouterWithSyncer(manager, newProxySyncer(context.Background(), manager))
}

// newRouterWithSyncer builds the router reserving the default listen and
// proxy ports. Its redeploys are never canceled by a shutdown signal.
func newRouterWithSyncer(manager AppManager, syncer *proxySyncer) http.Handler {
	return newRouterReserving(manager, syncer, reservedHostPortsFor(defaultListenAddr(), 0), context.Background())
}

// newRouterReserving builds the router. Every successful application
// change triggers syncer, which is the only proxy update path. Deploy and
// redeploy specs may not publish the reserved host ports. stopping is
// canceled when the server starts shutting down; it cancels redeploys
// that have not committed (see registerRedeployRoutes).
func newRouterReserving(manager AppManager, syncer *proxySyncer, reserved reservedHostPorts, stopping context.Context) http.Handler {
	if syncer == nil {
		panic("controller: newRouterWithSyncer requires a proxy syncer")
	}

	mux := http.NewServeMux()

	// One lock per application for deploy, redeploy, rollback and
	// name-addressed lifecycle calls (ADR-0009, Concurrency).
	locker := newAppLocker()
	registerRedeployRoutes(mux, manager, syncer, locker, reserved, stopping)

	// Health endpoint
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{
			"status":  "ok",
			"service": "atlas-controller",
		})
	})

	// Report proxy reconciliation status. It is in-memory only and
	// never calls Docker.
	mux.HandleFunc("GET /proxy/status", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, syncer.Status())
	})

	// List applications
	mux.HandleFunc("GET /apps", func(w http.ResponseWriter, r *http.Request) {
		if manager == nil {
			writeJSON(w, http.StatusServiceUnavailable,
				map[string]string{"error": "Docker manager unavailable"})
			return
		}

		// Allow sufficient time for image pulling and deployment.
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
		defer cancel()

		apps, err := manager.ListApps(ctx)
		if err != nil {
			log.Printf("failed to list apps: %v", err)
			writeJSON(w, http.StatusInternalServerError,
				map[string]string{"error": "failed to list applications"})
			return
		}

		writeJSON(w, http.StatusOK, apps)
	})

	// Deploy Nginx

	// Deploy application from JSON.
	mux.HandleFunc("POST /deploy", func(w http.ResponseWriter, r *http.Request) {
		if manager == nil {
			writeJSON(w, http.StatusServiceUnavailable,
				map[string]string{"error": "Docker manager unavailable"})
			return
		}

		// Limit request body to 1 MiB.
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)

		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()

		var spec atlasdocker.DeploySpec

		if err := decoder.Decode(&spec); err != nil {
			writeJSON(w, http.StatusBadRequest,
				map[string]string{"error": "invalid JSON request"})
			return
		}

		// Ensure only one JSON value is provided.
		var extra any
		if err := decoder.Decode(&extra); err != io.EOF {
			writeJSON(w, http.StatusBadRequest,
				map[string]string{"error": "request must contain one JSON object"})
			return
		}

		// Validate deployment configuration.
		if err := spec.Validate(); err != nil {
			writeJSON(w, http.StatusBadRequest,
				map[string]string{"error": err.Error()})
			return
		}

		if !reserved.allow(w, spec) {
			return
		}

		if !locker.TryLock(spec.Name) {
			writeAppBusy(w)
			return
		}
		defer locker.Unlock(spec.Name)

		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
		defer cancel()

		// Use the new dynamic deployment method.
		containerID, err := manager.DeployFromSpec(ctx, spec)
		if err != nil {
			log.Printf("deployment failed: %v", err)
			writeDeployError(w, ctx, err)
			return
		}

		// The application was deployed successfully. Report readiness
		// (read-only; a not-ready app is still deployed), then
		// reconcile reverse proxy routes.
		checker, _ := readinessCheckerFor(manager)
		readiness := checkReadiness(ctx, checker, containerID, deployReadinessOptions(spec))

		proxySync := syncer.Trigger(r.Context(), "deploy")

		writeJSON(w, http.StatusCreated, map[string]string{
			"status":           "deployed",
			"app":              spec.Name,
			"container_id":     containerID,
			"proxy_sync":       string(proxySync),
			"readiness":        string(readiness.Status),
			"readiness_reason": readiness.Reason,
		})
	})

	// Deploy an application with live progress events.
	mux.HandleFunc("POST /deploy/stream", func(w http.ResponseWriter, r *http.Request) {
		if manager == nil {
			writeJSON(w, http.StatusServiceUnavailable,
				map[string]string{"error": "Docker manager unavailable"})
			return
		}

		// Check whether the manager supports progress reporting.
		progressManager, ok := manager.(ProgressAppManager)
		if !ok {
			writeJSON(w, http.StatusNotImplemented,
				map[string]string{"error": "deployment streaming unavailable"})
			return
		}

		// Apply the same input restrictions as POST /deploy.
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)

		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()

		var spec atlasdocker.DeploySpec

		if err := decoder.Decode(&spec); err != nil {
			writeJSON(w, http.StatusBadRequest,
				map[string]string{"error": "invalid JSON request"})
			return
		}

		var extra any
		if err := decoder.Decode(&extra); err != io.EOF {
			writeJSON(w, http.StatusBadRequest,
				map[string]string{"error": "request must contain one JSON object"})
			return
		}

		if err := spec.Validate(); err != nil {
			writeJSON(w, http.StatusBadRequest,
				map[string]string{"error": err.Error()})
			return
		}

		if !reserved.allow(w, spec) {
			return
		}

		// Verify that the HTTP response supports streaming.
		flusher, ok := w.(http.Flusher)
		if !ok {
			writeJSON(w, http.StatusInternalServerError,
				map[string]string{"error": "HTTP streaming unsupported"})
			return
		}

		if !locker.TryLock(spec.Name) {
			writeAppBusy(w)
			return
		}
		defer locker.Unlock(spec.Name)

		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
		defer cancel()

		// Configure the NDJSON response.
		w.Header().Set("Content-Type", "application/x-ndjson")
		w.Header().Set("Cache-Control", "no-cache")
		w.WriteHeader(http.StatusOK)

		encoder := json.NewEncoder(w)
		streamFailed := false

		// Send an event and flush it to the HTTP client.
		emit := func(event atlasdocker.DeployEvent) {
			if streamFailed {
				return
			}

			if err := encoder.Encode(event); err != nil {
				log.Printf("failed to stream deployment event: %v", err)
				streamFailed = true
				cancel()
				return
			}

			flusher.Flush()
		}

		emit(atlasdocker.DeployEvent{
			Type:    "progress",
			Stage:   "deployment",
			Message: "Deployment accepted",
		})

		if streamFailed {
			return
		}

		// Execute deployment with progress reporting.
		containerID, err := progressManager.DeployFromSpecWithProgress(
			ctx,
			spec,
			emit,
		)

		if err != nil {
			log.Printf("streaming deployment failed: %v", err)

			message := "Deployment failed"

			switch {
			case errors.Is(err, atlasdocker.ErrImageNotFound):
				message = "Docker image not found in registry"
			case errors.Is(err, atlasdocker.ErrImagePullFailed):
				message = "Failed to pull Docker image"
			case errors.Is(err, atlasdocker.ErrPreviousExists):
				message = msgPreviousExists
			case errors.Is(err, atlasdocker.ErrConflict):
				message = "Application state conflict"
			case errors.Is(err, atlasdocker.ErrVolumeNotOwned):
				message = "Volume is not owned by this application"
			case errors.Is(err, context.DeadlineExceeded):
				message = "Deployment timed out"
			case errors.Is(err, context.Canceled):
				message = "Deployment canceled"
			}

			emit(atlasdocker.DeployEvent{
				Type:    "error",
				Stage:   "deployment",
				Message: message,
			})

			return
		}

		// Check readiness before the proxy sync. It is read-only and
		// bounded; a not-ready application is still a successful
		// deployment, so the outcome is progress, never an error.
		checker, hasChecker := readinessCheckerFor(manager)
		readinessOpts := deployReadinessOptions(spec)
		if hasChecker {
			emit(atlasdocker.DeployEvent{
				Type:    "progress",
				Stage:   "readiness",
				Message: readinessStartMessage(readinessOpts.Timeout),
			})
			readinessOpts.Report = func(message string) {
				emit(atlasdocker.DeployEvent{
					Type:    "progress",
					Stage:   "readiness",
					Message: message,
				})
			}
		}

		readiness := checkReadiness(ctx, checker, containerID, readinessOpts)

		emit(atlasdocker.DeployEvent{
			Type:    "progress",
			Stage:   "readiness",
			Message: readinessMessage(readiness),
		})

		// Reconcile routes only after the Docker deployment succeeds.
		// A proxy failure must not change the completed deployment
		// result, so it is reported as progress, never as an error.
		emit(atlasdocker.DeployEvent{
			Type:    "progress",
			Stage:   "proxy",
			Message: proxySyncMessage(syncer.Trigger(r.Context(), "deploy")),
		})

		// Report successful deployment.
		emit(atlasdocker.DeployEvent{
			Type:            "success",
			Stage:           "deployment",
			Message:         "Application deployed successfully",
			ContainerID:     containerID,
			Readiness:       string(readiness.Status),
			ReadinessReason: readiness.Reason,
		})
	})

	// Stop application
	mux.HandleFunc("POST /apps/{id}/stop", func(w http.ResponseWriter, r *http.Request) {
		if manager == nil {
			writeJSON(w, http.StatusServiceUnavailable,
				map[string]string{"error": "Docker manager unavailable"})
			return
		}

		containerID, ok := pathReference(w, r)
		if !ok {
			return
		}

		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()

		locked, ok := locker.lockReference(ctx, w, manager, containerID)
		if !ok {
			return
		}
		defer locked.unlock()

		if err := manager.StopApp(ctx, locked.target); err != nil {
			log.Printf("failed to stop application %q: %v", truncateForLog(containerID), err)
			writeAppError(w, err)
			return
		}

		// Reconcile proxy routes only after the change succeeded.
		proxySync := syncer.Trigger(r.Context(), "stop")

		writeJSON(w, http.StatusOK, map[string]string{
			"status":       "stopped",
			"container_id": containerID,
			"proxy_sync":   string(proxySync),
		})
	})

	// Start application
	mux.HandleFunc("POST /apps/{id}/start", func(w http.ResponseWriter, r *http.Request) {
		if manager == nil {
			writeJSON(w, http.StatusServiceUnavailable,
				map[string]string{"error": "Docker manager unavailable"})
			return
		}

		containerID, ok := pathReference(w, r)
		if !ok {
			return
		}

		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()

		locked, ok := locker.lockReference(ctx, w, manager, containerID)
		if !ok {
			return
		}
		defer locked.unlock()

		if err := manager.StartApp(ctx, locked.target); err != nil {
			log.Printf("failed to start application %q: %v", truncateForLog(containerID), err)
			writeLifecycleError(w, locked.app, err)
			return
		}

		// Report readiness (read-only, bounded), then reconcile proxy
		// routes only after the change succeeded.
		checker, _ := readinessCheckerFor(manager)
		readiness := checkReadiness(r.Context(), checker, locked.target, lifecycleReadinessOptions())

		proxySync := syncer.Trigger(r.Context(), "start")

		writeJSON(w, http.StatusOK, map[string]string{
			"status":           "running",
			"container_id":     containerID,
			"proxy_sync":       string(proxySync),
			"readiness":        string(readiness.Status),
			"readiness_reason": readiness.Reason,
		})
	})

	// Restart application
	mux.HandleFunc("POST /apps/{id}/restart", func(w http.ResponseWriter, r *http.Request) {
		if manager == nil {
			writeJSON(w, http.StatusServiceUnavailable,
				map[string]string{"error": "Docker manager unavailable"})
			return
		}

		containerID, ok := pathReference(w, r)
		if !ok {
			return
		}

		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()

		locked, ok := locker.lockReference(ctx, w, manager, containerID)
		if !ok {
			return
		}
		defer locked.unlock()

		if err := manager.RestartApp(ctx, locked.target); err != nil {
			log.Printf("failed to restart application %q: %v", truncateForLog(containerID), err)
			writeLifecycleError(w, locked.app, err)
			return
		}

		// Report readiness (read-only, bounded), then reconcile proxy
		// routes only after the change succeeded.
		checker, _ := readinessCheckerFor(manager)
		readiness := checkReadiness(r.Context(), checker, locked.target, lifecycleReadinessOptions())

		proxySync := syncer.Trigger(r.Context(), "restart")

		writeJSON(w, http.StatusOK, map[string]string{
			"status":           "restarted",
			"container_id":     containerID,
			"proxy_sync":       string(proxySync),
			"readiness":        string(readiness.Status),
			"readiness_reason": readiness.Reason,
		})
	})

	// Delete application
	mux.HandleFunc("DELETE /apps/{id}", func(w http.ResponseWriter, r *http.Request) {
		if manager == nil {
			writeJSON(w, http.StatusServiceUnavailable,
				map[string]string{"error": "Docker manager unavailable"})
			return
		}

		containerID, ok := pathReference(w, r)
		if !ok {
			return
		}

		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()

		locked, ok := locker.lockReference(ctx, w, manager, containerID)
		if !ok {
			return
		}
		defer locked.unlock()

		if err := manager.DeleteApp(ctx, locked.target); err != nil {
			log.Printf("failed to delete application %q: %v", truncateForLog(containerID), err)
			writeAppError(w, err)
			return
		}

		// Reconcile proxy routes only after the change succeeded.
		proxySync := syncer.Trigger(r.Context(), "delete")

		writeJSON(w, http.StatusOK, map[string]string{
			"status":       "deleted",
			"container_id": containerID,
			"proxy_sync":   string(proxySync),
		})
	})

	// Retrieve application logs
	mux.HandleFunc("GET /apps/{id}/logs", func(w http.ResponseWriter, r *http.Request) {
		if manager == nil {
			writeJSON(w, http.StatusServiceUnavailable,
				map[string]string{"error": "Docker manager unavailable"})
			return
		}

		containerID, ok := pathReference(w, r)
		if !ok {
			return
		}

		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()

		// A short hex app name is resolved first, so Docker's ID-prefix
		// fallback never returns another application's logs.
		target := containerID
		if isShortHexAppName(containerID) {
			detail, err := manager.InspectApp(ctx, containerID)
			if err == nil && (detail == nil || detail.ID == "") {
				err = errors.New("inspect returned no container ID")
			}
			if err == nil && !resolvedAsNamed(containerID, detail.Name) {
				err = fmt.Errorf("%w: application %q", atlasdocker.ErrNotFound, containerID)
			}
			if err != nil {
				log.Printf("failed to retrieve logs for %q: %v", truncateForLog(containerID), err)
				writeAppError(w, err)
				return
			}
			target = detail.ID
		}

		logs, err := manager.GetAppLogs(ctx, target)
		if err != nil {
			log.Printf("failed to retrieve logs for %q: %v", truncateForLog(containerID), err)
			writeAppError(w, err)
			return
		}

		writeJSON(w, http.StatusOK, map[string]string{
			"app":  containerID,
			"logs": logs,
		})
	})

	// Inspect an Atlas-managed application.
	mux.HandleFunc("GET /apps/{id}", func(w http.ResponseWriter, r *http.Request) {
		if manager == nil {
			writeJSON(w, http.StatusServiceUnavailable,
				map[string]string{"error": "Docker manager unavailable"})
			return
		}

		containerID, ok := pathReference(w, r)
		if !ok {
			return
		}

		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()

		app, err := manager.InspectApp(ctx, containerID)
		if err == nil && app != nil && !resolvedAsNamed(containerID, app.Name) {
			err = fmt.Errorf("%w: application %q", atlasdocker.ErrNotFound, containerID)
		}
		if err != nil {
			log.Printf("failed to inspect application %q: %v", truncateForLog(containerID), err)
			writeAppError(w, err)
			return
		}

		writeJSON(w, http.StatusOK, app)
	})

	return mux
}

// proxySyncMessage is the deploy stream's proxy progress message.
func proxySyncMessage(outcome proxySyncOutcome) string {
	switch outcome {
	case proxySyncSynced:
		return "Proxy routes synchronized"
	case proxySyncUnchanged:
		return "Proxy routes already up to date"
	case proxySyncDeferred:
		return "Proxy sync deferred; it will be retried automatically"
	case proxySyncFailed:
		return "Proxy sync failed; it will be retried automatically"
	default:
		return "Proxy sync unavailable"
	}
}

// pathReference returns the {id} path value of an application route. A
// valid app name or container ID is never empty and never contains "/",
// so both are refused with 400: an escaped %2F reference could otherwise
// bypass the per-app lock or address a path Docker resolves differently.
func pathReference(w http.ResponseWriter, r *http.Request) (string, bool) {
	ref := r.PathValue("id")

	if ref == "" {
		writeJSON(w, http.StatusBadRequest,
			map[string]string{"error": "container ID is required"})
		return "", false
	}

	if strings.Contains(ref, "/") {
		writeJSON(w, http.StatusBadRequest,
			map[string]string{"error": "invalid container reference"})
		return "", false
	}

	return ref, true
}

// writeDeployError maps POST /deploy errors. It is writeAppError with a
// 504 Gateway Timeout for deadlines only on this endpoint: the deadline
// check runs before writeAppError so a context.DeadlineExceeded wrapped
// in another sentinel (such as ErrImagePullFailed) answers 504 rather
// than 502, and a deploy ctx that expired also answers 504. Every other
// endpoint keeps writeAppError's existing mapping (timeouts stay 500).
func writeDeployError(w http.ResponseWriter, ctx context.Context, err error) {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		writeJSON(w, http.StatusGatewayTimeout, map[string]string{
			"error": http.StatusText(http.StatusGatewayTimeout),
		})
		return
	}
	writeAppError(w, err)
}

func writeAppError(w http.ResponseWriter, err error) {
	var status int
	var message string

	switch {
	case errors.Is(err, atlasdocker.ErrNotFound):
		status = http.StatusNotFound

	case errors.Is(err, atlasdocker.ErrUnmanaged):
		status = http.StatusForbidden

	case errors.Is(err, atlasdocker.ErrNoPreviousVersion):
		status = http.StatusNotFound
		message = msgNoPrevious

	case errors.Is(err, atlasdocker.ErrPreviousExists):
		status = http.StatusConflict
		message = msgPreviousExists

	case errors.Is(err, atlasdocker.ErrPreviousUnmanaged):
		status = http.StatusConflict
		message = msgPreviousUnmanagedGeneric

	case errors.Is(err, atlasdocker.ErrPreviousByNameOnly):
		status = http.StatusConflict
		message = msgPreviousByName

	case errors.Is(err, atlasdocker.ErrAnonymousVolume):
		status = http.StatusConflict
		message = msgAnonymousVol

	case errors.Is(err, atlasdocker.ErrTwoVersions):
		status = http.StatusConflict
		message = msgTwoVersionsGeneric

	case errors.Is(err, atlasdocker.ErrConflict):
		status = http.StatusConflict

	case errors.Is(err, atlasdocker.ErrVolumeNotOwned):
		status = http.StatusConflict
		message = "Volume is not owned by this application"

	case errors.Is(err, atlasdocker.ErrImageNotFound):
		status = http.StatusUnprocessableEntity
		message = "Docker image not found in registry"

	case errors.Is(err, atlasdocker.ErrImagePullFailed):
		status = http.StatusBadGateway
		message = "Failed to pull Docker image"

	default:
		status = http.StatusInternalServerError
	}

	// Preserve existing messages for other error types.
	if message == "" {
		message = http.StatusText(status)
	}

	writeJSON(w, status, map[string]string{
		"error": message,
	})
}

// writeJSON sends a JSON response.
func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)

	if err := json.NewEncoder(w).Encode(data); err != nil {
		log.Printf("failed to encode JSON response: %v", err)
	}
}

func main() {
	// Before any configuration or Docker access.
	if handled, err := handleVersionFlag(os.Args[1:], os.Stdout); handled {
		if err != nil {
			fmt.Fprintln(os.Stderr, "Atlas Controller: write version:", err)
			os.Exit(1)
		}
		return
	}

	if err := run(); err != nil {
		log.Printf("Atlas Controller: %v", err)
		os.Exit(1)
	}
}

// controllerConfig is the Controller's startup configuration, loaded from
// the environment before Docker is touched.
type controllerConfig struct {
	auth        authConfig
	addr        listenAddr
	addrFromEnv bool
	baseDomain  string
	baseFromEnv bool
	proxyPort   uint16
}

// loadControllerConfig reads the API authentication settings, then the
// listen address, the application base domain, and ATLAS_PROXY_ADDR
// (whose port is reserved for the proxy) through lookup (normally
// os.LookupEnv), so a missing or bad token is reported first. Errors
// never contain the token, the configured address or the base domain.
func loadControllerConfig(lookup func(string) (string, bool)) (controllerConfig, error) {
	auth, err := loadAuthConfig(lookup)
	if err != nil {
		return controllerConfig{}, err
	}

	addr, fromEnv, err := loadListenAddr(lookup)
	if err != nil {
		return controllerConfig{}, err
	}

	base, baseFromEnv, err := appaddr.LoadBaseDomain(lookup)
	if err != nil {
		return controllerConfig{}, err
	}

	proxyAddr, _, err := appaddr.LoadProxyAddr(lookup)
	if err != nil {
		return controllerConfig{}, err
	}

	return controllerConfig{
		auth:        auth,
		addr:        addr,
		addrFromEnv: fromEnv,
		baseDomain:  base,
		baseFromEnv: baseFromEnv,
		proxyPort:   proxyAddr.Port(),
	}, nil
}

// logControllerConfig logs the effective configuration once at startup.
// It never logs the token or its length.
func logControllerConfig(cfg controllerConfig) {
	source := "default"
	if cfg.addrFromEnv {
		source = controladdr.EnvAddr
	}

	authState := "disabled"
	if cfg.auth.enabled {
		authState = "enabled"
	}

	log.Printf("configuration: listen=%s (source=%s) auth=%s", cfg.addr, source, authState)

	baseSource := "default"
	if cfg.baseFromEnv {
		baseSource = appaddr.EnvBaseDomain
	}
	log.Printf("configuration: base_domain=%s (source=%s)", cfg.baseDomain, baseSource)

	if cfg.auth.enabled {
		log.Printf("API authentication enabled")
	} else {
		log.Printf("WARNING: API authentication disabled by %s=%s; any local process can use the controller", envAuthMode, authModeDisabled)
	}
}

// run starts the Controller and blocks until it has shut down. It returns
// errors instead of exiting so deferred cleanup always runs.
func run() error {
	log.Printf("version: %s", buildinfo.String())

	// Load the configuration before touching Docker so a bad token,
	// listen address, base domain or proxy address fails fast. The error
	// and log text never include the token or its length.
	cfg, err := loadControllerConfig(os.LookupEnv)
	if err != nil {
		return fmt.Errorf("configuration error: %w", err)
	}
	logControllerConfig(cfg)

	// Refuse to start if another controller holds the lock, before any
	// Docker contact. Deferred first so the lock is released last, after
	// every other cleanup.
	target, err := instanceLockPath(os.LookupEnv, os.Lstat, os.Geteuid(), os.TempDir())
	if err != nil {
		return err
	}
	lock, err := acquireInstanceLock(target)
	if err != nil {
		return err
	}
	defer lock.Release()
	if lock.f != nil {
		log.Printf("controller lock: holding %s", lock.path)
	}

	manager, err := atlasdocker.NewManagerWithConfig(atlasdocker.Config{BaseDomain: cfg.baseDomain})
	if err != nil {
		return fmt.Errorf("create Docker manager: %w", err)
	}
	defer func() {
		if err := manager.Close(); err != nil {
			log.Printf("close Docker manager: %v", err)
		}
	}()

	// The first SIGINT or SIGTERM starts a graceful shutdown. stop then
	// restores the default handling, so a second signal terminates the
	// process at once, without cleanup.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	context.AfterFunc(ctx, stop)

	// syncCtx bounds background and triggered proxy reconciliation.
	// runServer cancels it once the HTTP server has stopped.
	syncCtx, stopSync := context.WithCancel(context.Background())
	defer stopSync()

	syncer := newProxySyncer(syncCtx, manager)
	server := newServer(cfg.addr, cfg.proxyPort, manager, cfg.auth, syncer)

	// Report incomplete redeploys once, without changing anything. The
	// scan is bounded and is waited for before the manager is closed.
	scanDone := make(chan struct{})
	go func() {
		defer close(scanDone)
		logIncompleteRedeploys(ctx, manager)
	}()
	defer func() { <-scanDone }()

	ln, err := net.Listen("tcp", server.Addr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", server.Addr, err)
	}

	log.Printf("Atlas Controller listening on %s", ln.Addr())

	return runServer(ctx, ln, server, syncer, stopSync, defaultShutdownTimeouts())
}
