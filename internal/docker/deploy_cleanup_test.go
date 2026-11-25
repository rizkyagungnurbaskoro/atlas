package docker

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/moby/moby/client"
)

// Regression tests for deploy cleanup: the Atlas network must be prepared
// before ContainerCreate so a network failure (or a cancellation after
// "Container created") can never leave an orphaned managed container.
// These run against a fake Engine API and never touch a real daemon.

const fakeContainerID = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

var apiVersionPrefix = regexp.MustCompile(`^/v[0-9]+\.[0-9]+`)

type engineRequest struct {
	Method string
	Path   string
	Query  url.Values
	Body   []byte
}

// String renders a request as "METHOD /path" for ordering assertions.
func (r engineRequest) String() string {
	return r.Method + " " + r.Path
}

// engineScript selects fake Engine responses. Zero status values select
// the default (successful) response for each endpoint.
type engineScript struct {
	networkStatus       int    // GET /networks/atlas-network
	networkDriver       string // driver returned on 200
	networkCreateStatus int    // POST /networks/create
	createStatus        int    // POST /containers/create
	startStatus         int    // POST /containers/{id}/start
	removeStatus        int    // DELETE /containers/{id}
}

// fakeEngine is a scriptable Docker Engine API that records every request.
type fakeEngine struct {
	t      *testing.T
	script engineScript
	// volumes, when set, serves every /volumes request; when nil any
	// volume request is reported as unexpected.
	volumes func(w http.ResponseWriter, r *http.Request, path string, body []byte)
	// handle, when set, is offered every request first (after it is
	// recorded); returning true means it wrote the response.
	handle func(w http.ResponseWriter, r *http.Request, path string, body []byte) bool

	mu       sync.Mutex
	requests []engineRequest
}

func (f *fakeEngine) log() []engineRequest {
	f.mu.Lock()
	defer f.mu.Unlock()

	return append([]engineRequest(nil), f.requests...)
}

func statusOr(status, fallback int) int {
	if status == 0 {
		return fallback
	}
	return status
}

func writeEngineJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func writeEngineError(w http.ResponseWriter, status int) {
	writeEngineJSON(w, status, map[string]string{
		"message": "fake engine: " + http.StatusText(status),
	})
}

func (f *fakeEngine) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := apiVersionPrefix.ReplaceAllString(r.URL.Path, "")
	body, _ := io.ReadAll(r.Body)

	f.mu.Lock()
	f.requests = append(f.requests, engineRequest{
		Method: r.Method,
		Path:   path,
		Query:  r.URL.Query(),
		Body:   body,
	})
	f.mu.Unlock()

	if f.handle != nil && f.handle(w, r, path, body) {
		return
	}

	switch {
	case f.volumes != nil && strings.HasPrefix(path, "/volumes"):
		f.volumes(w, r, path, body)

	case r.Method == http.MethodGet &&
		strings.HasPrefix(path, "/containers/") &&
		strings.HasSuffix(path, "/json"):
		writeEngineError(w, http.StatusNotFound)

	case r.Method == http.MethodGet &&
		strings.HasPrefix(path, "/images/") &&
		strings.HasSuffix(path, "/json"):
		writeEngineJSON(w, http.StatusOK, map[string]any{})

	case r.Method == http.MethodGet && path == "/networks/"+atlasNetworkName:
		status := statusOr(f.script.networkStatus, http.StatusOK)
		if status != http.StatusOK {
			writeEngineError(w, status)
			return
		}
		driver := f.script.networkDriver
		if driver == "" {
			driver = "bridge"
		}
		writeEngineJSON(w, status, map[string]string{
			"Name":   atlasNetworkName,
			"Driver": driver,
		})

	case r.Method == http.MethodPost && path == "/networks/create":
		status := statusOr(f.script.networkCreateStatus, http.StatusCreated)
		if status != http.StatusCreated {
			writeEngineError(w, status)
			return
		}
		writeEngineJSON(w, status, map[string]string{"Id": "net1"})

	case r.Method == http.MethodPost && path == "/containers/create":
		status := statusOr(f.script.createStatus, http.StatusCreated)
		if status != http.StatusCreated {
			writeEngineError(w, status)
			return
		}
		writeEngineJSON(w, status, map[string]any{
			"Id":       fakeContainerID,
			"Warnings": []string{},
		})

	case r.Method == http.MethodPost &&
		path == "/containers/"+fakeContainerID+"/start":
		status := statusOr(f.script.startStatus, http.StatusNoContent)
		if status != http.StatusNoContent {
			writeEngineError(w, status)
			return
		}
		w.WriteHeader(status)

	case r.Method == http.MethodDelete && strings.HasPrefix(path, "/containers/"):
		status := statusOr(f.script.removeStatus, http.StatusNoContent)
		if status != http.StatusNoContent {
			writeEngineError(w, status)
			return
		}
		w.WriteHeader(status)

	default:
		f.t.Errorf("fake engine: unexpected request %s %s", r.Method, path)
		writeEngineError(w, http.StatusNotImplemented)
	}
}

// newFakeEngineManager starts the fake Engine and returns a Manager whose
// client talks only to it, with a pinned API version (no /_ping).
func newFakeEngineManager(t *testing.T, engine *fakeEngine) *Manager {
	t.Helper()

	engine.t = t
	srv := httptest.NewServer(engine)
	t.Cleanup(srv.Close)

	cli, err := client.New(
		client.WithHost("tcp://"+srv.Listener.Addr().String()),
		client.WithAPIVersion(client.MaxAPIVersion),
	)
	if err != nil {
		t.Fatalf("create fake engine client: %v", err)
	}
	t.Cleanup(func() { _ = cli.Close() })

	return &Manager{client: cli}
}

func cleanupTestSpec() DeploySpec {
	return DeploySpec{
		Name:          "cleanup-demo",
		Image:         "nginx:stable-alpine",
		HostPort:      18080,
		ContainerPort: 80,
		MemoryMB:      128,
		CPUs:          0.5,
	}
}

const (
	reqContainerInspect = "GET /containers/cleanup-demo/json"
	reqImageInspect     = "GET /images/nginx:stable-alpine/json"
	reqNetworkInspect   = "GET /networks/atlas-network"
	reqNetworkCreate    = "POST /networks/create"
	reqContainerCreate  = "POST /containers/create"
	reqContainerStart   = "POST /containers/" + fakeContainerID + "/start"
	reqContainerRemove  = "DELETE /containers/" + fakeContainerID

	// M9: deploy refuses while a managed <name>_previous exists.
	reqPreviousInspect = "GET /containers/cleanup-demo_previous/json"
)

var (
	eventsBeforeCreate = []string{
		"Checking image: nginx:stable-alpine",
		"Using cached image: nginx:stable-alpine",
	}
	eventsThroughCreated = append(append([]string(nil), eventsBeforeCreate...),
		"Creating container: cleanup-demo",
		"Container created: cleanup-demo",
	)
	// The "Starting container" event is emitted before the start result
	// is checked, so failed starts and cancellations end here.
	eventsThroughStarting = append(append([]string(nil), eventsThroughCreated...),
		"Starting container: cleanup-demo",
	)
	eventsSuccess = append(append([]string(nil), eventsThroughStarting...),
		"Container started: cleanup-demo",
	)
)

func TestDeployFromSpecFakeEngine(t *testing.T) {
	tests := []struct {
		name   string
		engine engineScript
		// cancelOn cancels the deploy ctx when the reporter sees this message,
		// mirroring the NDJSON stream's emit() on a write failure.
		cancelOn string

		wantErr     string // substring; "" means success
		wantErrIs   error
		wantID      string
		wantOrder   []string
		wantEvents  []string
		wantDeletes int
	}{
		{
			name:       "network inspect fails before container create",
			engine:     engineScript{networkStatus: http.StatusInternalServerError},
			wantErr:    "prepare Atlas network: inspect Atlas network",
			wantOrder:  []string{reqContainerInspect, reqPreviousInspect, reqImageInspect, reqNetworkInspect},
			wantEvents: eventsBeforeCreate,
		},
		{
			name: "network create fails before container create",
			engine: engineScript{
				networkStatus:       http.StatusNotFound,
				networkCreateStatus: http.StatusInternalServerError,
			},
			wantErr:    "prepare Atlas network: create Atlas network",
			wantOrder:  []string{reqContainerInspect, reqPreviousInspect, reqImageInspect, reqNetworkInspect, reqNetworkCreate},
			wantEvents: eventsBeforeCreate,
		},
		{
			name:   "missing network is created before container",
			engine: engineScript{networkStatus: http.StatusNotFound},
			wantID: fakeContainerID,
			wantOrder: []string{
				reqContainerInspect, reqPreviousInspect, reqImageInspect, reqNetworkInspect,
				reqNetworkCreate, reqContainerCreate, reqContainerStart,
			},
			wantEvents: eventsSuccess,
		},
		{
			name:       "non-bridge network rejected before container create",
			engine:     engineScript{networkDriver: "overlay"},
			wantErr:    "prepare Atlas network: network atlas-network must use the bridge driver",
			wantOrder:  []string{reqContainerInspect, reqPreviousInspect, reqImageInspect, reqNetworkInspect},
			wantEvents: eventsBeforeCreate,
		},
		{
			name:      "cancel after container created removes container",
			cancelOn:  "Container created: cleanup-demo",
			wantErr:   "(created container removed)",
			wantErrIs: context.Canceled,
			wantOrder: []string{
				reqContainerInspect, reqPreviousInspect, reqImageInspect, reqNetworkInspect,
				reqContainerCreate, reqContainerRemove,
			},
			wantEvents:  eventsThroughStarting,
			wantDeletes: 1,
		},
		{
			name:    "start failure removes created container",
			engine:  engineScript{startStatus: http.StatusInternalServerError},
			wantErr: "(created container removed)",
			wantOrder: []string{
				reqContainerInspect, reqPreviousInspect, reqImageInspect, reqNetworkInspect,
				reqContainerCreate, reqContainerStart, reqContainerRemove,
			},
			wantEvents:  eventsThroughStarting,
			wantDeletes: 1,
		},
		{
			name: "start failure with cleanup failure is reported without retry",
			engine: engineScript{
				startStatus:  http.StatusInternalServerError,
				removeStatus: http.StatusInternalServerError,
			},
			wantErr: "cleanup failed",
			wantOrder: []string{
				reqContainerInspect, reqPreviousInspect, reqImageInspect, reqNetworkInspect,
				reqContainerCreate, reqContainerStart, reqContainerRemove,
			},
			wantEvents:  eventsThroughStarting,
			wantDeletes: 1,
		},
		{
			name:      "create conflict does not remove anything",
			engine:    engineScript{createStatus: http.StatusConflict},
			wantErr:   "application cleanup-demo already exists",
			wantErrIs: ErrConflict,
			wantOrder: []string{
				reqContainerInspect, reqPreviousInspect, reqImageInspect, reqNetworkInspect, reqContainerCreate,
			},
			wantEvents: append(append([]string(nil), eventsBeforeCreate...),
				"Creating container: cleanup-demo",
			),
		},
		{
			// M7: a failed create is followed by one ownership check by
			// name; the fake reports no container, so nothing is removed.
			name:    "create failure does not remove anything",
			engine:  engineScript{createStatus: http.StatusInternalServerError},
			wantErr: "create container:",
			wantOrder: []string{
				reqContainerInspect, reqPreviousInspect, reqImageInspect, reqNetworkInspect, reqContainerCreate,
				reqContainerInspect,
			},
			// Existing behavior: a "Starting container" event is emitted
			// after a create failure.
			wantEvents: append(append([]string(nil), eventsBeforeCreate...),
				"Creating container: cleanup-demo",
				"Starting container: cleanup-demo",
			),
		},
		{
			name:   "success creates and starts after network check",
			wantID: fakeContainerID,
			wantOrder: []string{
				reqContainerInspect, reqPreviousInspect, reqImageInspect, reqNetworkInspect,
				reqContainerCreate, reqContainerStart,
			},
			wantEvents: eventsSuccess,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			engine := &fakeEngine{script: tt.engine}
			m := newFakeEngineManager(t, engine)

			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()

			// The reporter runs synchronously on the deploy goroutine.
			var events []string
			reporter := func(event DeployEvent) {
				events = append(events, event.Message)
				if tt.cancelOn != "" && event.Message == tt.cancelOn {
					cancel()
				}
			}

			id, err := m.DeployFromSpecWithProgress(ctx, cleanupTestSpec(), reporter)

			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("deploy error = %v, want nil", err)
				}
			} else {
				if err == nil {
					t.Fatalf("deploy error = nil, want error containing %q", tt.wantErr)
				}
				if !strings.Contains(err.Error(), tt.wantErr) {
					t.Errorf("deploy error = %q, want substring %q", err, tt.wantErr)
				}
			}
			if tt.wantErrIs != nil && !errors.Is(err, tt.wantErrIs) {
				t.Errorf("errors.Is(%v, %v) = false, want true", err, tt.wantErrIs)
			}
			if id != tt.wantID {
				t.Errorf("deploy ID = %q, want %q", id, tt.wantID)
			}

			requests := engine.log()

			gotOrder := make([]string, 0, len(requests))
			for _, req := range requests {
				gotOrder = append(gotOrder, req.String())
			}
			if !reflect.DeepEqual(gotOrder, tt.wantOrder) {
				t.Errorf("request order:\n got %q\nwant %q", gotOrder, tt.wantOrder)
			}

			if !reflect.DeepEqual(events, tt.wantEvents) {
				t.Errorf("progress events:\n got %q\nwant %q", events, tt.wantEvents)
			}

			// Every DELETE must be a forced removal of the created
			// container ID, never the spec name or anything else.
			deletes := 0
			for _, req := range requests {
				if req.Method != http.MethodDelete {
					continue
				}
				deletes++
				if req.Path != "/containers/"+fakeContainerID {
					t.Errorf("DELETE targeted %q, want /containers/%s", req.Path, fakeContainerID)
				}
				force, perr := strconv.ParseBool(req.Query.Get("force"))
				if perr != nil || !force {
					t.Errorf("DELETE %s force = %q, want true", req.Path, req.Query.Get("force"))
				}
			}
			if deletes != tt.wantDeletes {
				t.Errorf("DELETE count = %d, want %d", deletes, tt.wantDeletes)
			}

			for _, req := range requests {
				if req.Path == "/containers/create" {
					if got := req.Query.Get("name"); got != "cleanup-demo" {
						t.Errorf("container create name = %q, want %q", got, "cleanup-demo")
					}
				}
			}
		})
	}
}
