package docker

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"
)

// TestDeployExistenceCheckNeedsExactName: Docker answers an inspect by
// name, ID or ID prefix, so only a container named exactly as the app is
// a conflict (security-audit S-20, R-21).
func TestDeployExistenceCheckNeedsExactName(t *testing.T) {
	tests := []struct {
		name         string
		app          string
		found        string // name of the container the inspect returns; "" means 404
		wantConflict bool
	}{
		{name: "no container", app: "abc123"},
		{name: "short hex ID prefix of another app", app: "abc123", found: "/web"},
		{name: "one character ID prefix", app: "a", found: "/web"},
		{name: "long hex ID prefix of another app", app: "abcdef012345", found: "/web"},
		{name: "name that only starts like the app", app: "abc123", found: "/abc123-web"},
		{name: "short hex exact name", app: "abc123", found: "/abc123", wantConflict: true},
		{name: "long hex exact name", app: "abcdef012345", found: "/abcdef012345", wantConflict: true},
		{name: "ordinary exact name", app: "web", found: "/web", wantConflict: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			engine := &fakeEngine{
				handle: func(w http.ResponseWriter, r *http.Request, path string, _ []byte) bool {
					if tt.found == "" || r.Method != http.MethodGet || path != "/containers/"+tt.app+"/json" {
						return false
					}
					writeEngineJSON(w, http.StatusOK, map[string]any{"Id": tt.app + "0000", "Name": tt.found})
					return true
				},
			}
			m := newFakeEngineManager(t, engine)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()

			spec := cleanupTestSpec()
			spec.Name = tt.app
			_, err := m.DeployFromSpec(ctx, spec)

			if got := errors.Is(err, ErrConflict); got != tt.wantConflict {
				t.Fatalf("conflict = %t (error %v), want %t", got, err, tt.wantConflict)
			}
			if !tt.wantConflict && err != nil {
				t.Fatalf("deploy: %v", err)
			}

			created := false
			for _, req := range engine.log() {
				if req.Method == http.MethodPost && req.Path == "/containers/create" {
					created = true
				}
			}
			if created == tt.wantConflict {
				t.Errorf("container create requested = %t, want %t", created, !tt.wantConflict)
			}
		})
	}
}
