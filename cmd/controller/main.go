package main

import (
	"encoding/json"
	"log"
	"net/http"
	"time"
)

func newRouter() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")

		response := map[string]string{
			"status":  "ok",
			"service": "atlas-controller",
		}

		if err := json.NewEncoder(w).Encode(response); err != nil {
			log.Printf("failed to encode response: %v", err)
		}
	})

	return mux
}

func main() {
	server := &http.Server{
		Addr:              "127.0.0.1:9000",
		Handler:           newRouter(),
		ReadHeaderTimeout: 5 * time.Second,
	}

	log.Println("Atlas Controller listening on 127.0.0.1:9000")

	if err := server.ListenAndServe(); err != nil {
		log.Fatal(err)
	}
}
