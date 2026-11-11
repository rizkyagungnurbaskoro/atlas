package main

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"time"

	atlasdocker "github.com/rizkyagungnurbaskoro/atlas/internal/docker"
)

func newRouter(manager *atlasdocker.Manager) http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{
			"status":  "ok",
			"service": "atlas-controller",
		})
	})

	mux.HandleFunc("GET /apps", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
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

	mux.HandleFunc("POST /deploy", func(w http.ResponseWriter, r *http.Request) {
		if manager == nil {
			http.Error(w, "Docker manager unavailable", http.StatusServiceUnavailable)
			return
		}

		containerID, err := manager.DeployApp(r.Context())
		if err != nil {
			http.Error(
				w,
				"deployment failed: "+err.Error(),
				http.StatusInternalServerError,
			)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)

		json.NewEncoder(w).Encode(map[string]string{
			"status":       "deployed",
			"app":          "atlas-web",
			"container_id": containerID,
		})
	})

	return mux
}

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

	if err := server.ListenAndServe(); err != nil {
		log.Fatal(err)
	}
}
