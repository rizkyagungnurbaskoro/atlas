package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"time"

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

var _ AppManager = (*atlasdocker.Manager)(nil)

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

		writeJSON(w, http.StatusCreated, map[string]string{
			"status":       "deployed",
			"app":          spec.Name,
			"container_id": containerID,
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
	manager, err := atlasdocker.NewManager()
	if err != nil {
		log.Fatal(err)
	}
	defer manager.Close()

	server := &http.Server{
		Addr:              "127.0.0.1:9000",
		Handler:           newRouter(manager),
		ReadHeaderTimeout: 5 * time.Second,
	}

	log.Println("Atlas Controller listening on 127.0.0.1:9000")

	if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatal(err)
	}
}
