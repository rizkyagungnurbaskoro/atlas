package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/rizkyagungnurbaskoro/atlas/internal/apiauth"
	atlasdocker "github.com/rizkyagungnurbaskoro/atlas/internal/docker"
)

type AppManager interface {
	ListApps(ctx context.Context) ([]atlasdocker.App, error)

	// Original deployment method
	DeployApp(ctx context.Context) (string, error)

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

// ProxySyncManager supports automatic reverse proxy synchronization.
type ProxySyncManager interface {
	SyncProxyConfig(ctx context.Context) (string, error)
}

// Verify that the real Docker Manager supports proxy sync.
var _ ProxySyncManager = (*atlasdocker.Manager)(nil)

// Serialize proxy configuration updates within this Controller.
var proxySyncMu sync.Mutex

// syncProxyAfterChange updates Nginx after a successful
// application lifecycle operation.
func syncProxyAfterChange(manager AppManager) error {
	proxyManager, ok := manager.(ProxySyncManager)
	if !ok {
		return fmt.Errorf("application manager does not support proxy sync")
	}

	// Prevent concurrent Controller requests from overwriting
	// each other's generated proxy configurations.
	proxySyncMu.Lock()
	defer proxySyncMu.Unlock()

	// Use an independent timeout because the container has
	// already been created, even if the client disconnects.
	ctx, cancel := context.WithTimeout(
		context.Background(),
		60*time.Second,
	)
	defer cancel()

	_, err := proxyManager.SyncProxyConfig(ctx)
	if err != nil {
		return fmt.Errorf("proxy synchronization failed: %w", err)
	}

	return nil
}

func newRouter(manager AppManager) http.Handler {
	mux := http.NewServeMux()

	// Health endpoint
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{
			"status":  "ok",
			"service": "atlas-controller",
		})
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

		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
		defer cancel()

		// Use the new dynamic deployment method.
		containerID, err := manager.DeployFromSpec(ctx, spec)
		if err != nil {
			log.Printf("deployment failed: %v", err)
			writeAppError(w, err)
			return
		}

		// The application was deployed successfully.
		// Synchronize reverse proxy routes.
		if err := syncProxyAfterChange(manager); err != nil {
			log.Printf(
				"WARNING: application %s deployed, but proxy sync failed: %v",
				spec.Name,
				err,
			)
		}

		writeJSON(w, http.StatusCreated, map[string]string{
			"status":       "deployed",
			"app":          spec.Name,
			"container_id": containerID,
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

		// Verify that the HTTP response supports streaming.
		flusher, ok := w.(http.Flusher)
		if !ok {
			writeJSON(w, http.StatusInternalServerError,
				map[string]string{"error": "HTTP streaming unsupported"})
			return
		}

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

		// Synchronize routes only after the Docker deployment succeeds.
		// A proxy failure must not change the completed deployment result.
		if err := syncProxyAfterChange(manager); err != nil {
			log.Printf(
				"WARNING: application %s deployed, but proxy sync failed: %v",
				spec.Name,
				err,
			)
		}

		// Report successful deployment.
		emit(atlasdocker.DeployEvent{
			Type:        "success",
			Stage:       "deployment",
			Message:     "Application deployed successfully",
			ContainerID: containerID,
		})
	})

	// Stop application
	mux.HandleFunc("POST /apps/{id}/stop", func(w http.ResponseWriter, r *http.Request) {
		if manager == nil {
			writeJSON(w, http.StatusServiceUnavailable,
				map[string]string{"error": "Docker manager unavailable"})
			return
		}

		containerID := r.PathValue("id")

		if containerID == "" {
			writeJSON(w, http.StatusBadRequest,
				map[string]string{"error": "container ID is required"})
			return
		}

		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()

		if err := manager.StopApp(ctx, containerID); err != nil {
			log.Printf("failed to stop application %s: %v", containerID, err)
			writeAppError(w, err)
			return
		}

		// Correct: synchronization happens AFTER successful StopApp.
		if err := syncProxyAfterChange(manager); err != nil {
			log.Printf(
				"WARNING: application %s stopped, but proxy sync failed: %v",
				containerID,
				err,
			)
		}

		writeJSON(w, http.StatusOK, map[string]string{
			"status":       "stopped",
			"container_id": containerID,
		})
	})

	// Start application
	mux.HandleFunc("POST /apps/{id}/start", func(w http.ResponseWriter, r *http.Request) {
		if manager == nil {
			writeJSON(w, http.StatusServiceUnavailable,
				map[string]string{"error": "Docker manager unavailable"})
			return
		}

		containerID := r.PathValue("id")

		if containerID == "" {
			writeJSON(w, http.StatusBadRequest,
				map[string]string{"error": "container ID is required"})
			return
		}

		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()

		if err := manager.StartApp(ctx, containerID); err != nil {
			log.Printf("failed to start application %s: %v", containerID, err)
			writeAppError(w, err)
			return
		}

		// Restore the application's proxy route after starting.
		if err := syncProxyAfterChange(manager); err != nil {
			log.Printf(
				"WARNING: application %s started, but proxy sync failed: %v",
				containerID,
				err,
			)
		}

		writeJSON(w, http.StatusOK, map[string]string{
			"status":       "running",
			"container_id": containerID,
		})
	})

	// Restart application
	mux.HandleFunc("POST /apps/{id}/restart", func(w http.ResponseWriter, r *http.Request) {
		if manager == nil {
			writeJSON(w, http.StatusServiceUnavailable,
				map[string]string{"error": "Docker manager unavailable"})
			return
		}

		containerID := r.PathValue("id")

		if containerID == "" {
			writeJSON(w, http.StatusBadRequest,
				map[string]string{"error": "container ID is required"})
			return
		}

		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()

		if err := manager.RestartApp(ctx, containerID); err != nil {
			log.Printf("failed to restart application %s: %v", containerID, err)
			writeAppError(w, err)
			return
		}

		// Refresh proxy routes after restarting the application.
		if err := syncProxyAfterChange(manager); err != nil {
			log.Printf(
				"WARNING: application %s restarted, but proxy sync failed: %v",
				containerID,
				err,
			)
		}

		writeJSON(w, http.StatusOK, map[string]string{
			"status":       "restarted",
			"container_id": containerID,
		})
	})

	// Delete application
	mux.HandleFunc("DELETE /apps/{id}", func(w http.ResponseWriter, r *http.Request) {
		if manager == nil {
			writeJSON(w, http.StatusServiceUnavailable,
				map[string]string{"error": "Docker manager unavailable"})
			return
		}

		containerID := r.PathValue("id")

		if containerID == "" {
			writeJSON(w, http.StatusBadRequest,
				map[string]string{"error": "container ID is required"})
			return
		}

		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()

		if err := manager.DeleteApp(ctx, containerID); err != nil {
			log.Printf("failed to delete application %s: %v", containerID, err)
			writeAppError(w, err)
			return
		}

		// Remove the deleted application's proxy route.
		if err := syncProxyAfterChange(manager); err != nil {
			log.Printf(
				"WARNING: application %s deleted, but proxy sync failed: %v",
				containerID,
				err,
			)
		}

		writeJSON(w, http.StatusOK, map[string]string{
			"status":       "deleted",
			"container_id": containerID,
		})
	})

	// Retrieve application logs
	mux.HandleFunc("GET /apps/{id}/logs", func(w http.ResponseWriter, r *http.Request) {
		if manager == nil {
			writeJSON(w, http.StatusServiceUnavailable,
				map[string]string{"error": "Docker manager unavailable"})
			return
		}

		containerID := r.PathValue("id")

		if containerID == "" {
			writeJSON(w, http.StatusBadRequest,
				map[string]string{"error": "container ID is required"})
			return
		}

		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()

		logs, err := manager.GetAppLogs(ctx, containerID)
		if err != nil {
			log.Printf("failed to retrieve logs for %s: %v", containerID, err)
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

		containerID := r.PathValue("id")

		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()

		app, err := manager.InspectApp(ctx, containerID)
		if err != nil {
			log.Printf("failed to inspect application %s: %v", containerID, err)
			writeAppError(w, err)
			return
		}

		writeJSON(w, http.StatusOK, app)
	})

	return mux
}

func writeAppError(w http.ResponseWriter, err error) {
	var status int
	var message string

	switch {
	case errors.Is(err, atlasdocker.ErrNotFound):
		status = http.StatusNotFound

	case errors.Is(err, atlasdocker.ErrUnmanaged):
		status = http.StatusForbidden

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
	// Load the API token before touching Docker so a bad token fails fast.
	// The error and log text never include the token or its length.
	auth, err := loadAuthConfig(os.LookupEnv)
	if err != nil {
		log.Fatalf("Atlas Controller configuration error: %v", err)
	}
	if auth.enabled {
		log.Printf("API authentication enabled")
	} else {
		log.Printf("WARNING: API authentication disabled: %s is not set; any local process can use the controller", apiauth.EnvToken)
	}

	manager, err := atlasdocker.NewManager()
	if err != nil {
		log.Fatal(err)
	}
	defer manager.Close()

	server := newServer(manager, auth)

	log.Printf("Atlas Controller listening on %s", server.Addr)

	if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatal(err)
	}
}
