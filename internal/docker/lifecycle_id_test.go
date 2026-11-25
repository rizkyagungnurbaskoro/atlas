package docker

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
)

// Lifecycle mutations must act on the container ID returned by the
// ownership inspect, never on the caller's reference: Docker resolves a
// reference by exact ID, then exact name, then ID prefix, so mutating by
// the raw reference could hit a different container than the one checked.
// These run against the fake Engine API and never touch a real daemon.

const lifecycleAppID = "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"

type lifecycleOp struct {
	name string
	call func(*Manager, context.Context, string) error
	// request is the mutation made for containerID, as "METHOD /path".
	request func(containerID string) string
	// startsContainer marks start and restart, which first check that
	// no other version of the app is running (ADR-0009, I1).
	startsContainer bool
}

var lifecycleOps = []lifecycleOp{
	{
		name:    "stop",
		call:    (*Manager).StopApp,
		request: func(id string) string { return "POST /containers/" + id + "/stop" },
	},
	{
		name:            "start",
		call:            (*Manager).StartApp,
		request:         func(id string) string { return "POST /containers/" + id + "/start" },
		startsContainer: true,
	},
	{
		name:            "restart",
		call:            (*Manager).RestartApp,
		request:         func(id string) string { return "POST /containers/" + id + "/restart" },
		startsContainer: true,
	},
	{
		name:    "delete",
		call:    (*Manager).DeleteApp,
		request: func(id string) string { return "DELETE /containers/" + id },
	},
}

// lifecycleInspect is a stopped Atlas-managed container (so delete is
// allowed) with the given ID.
func lifecycleInspect(id string) *container.InspectResponse {
	return &container.InspectResponse{
		ID:     id,
		Name:   "/web",
		Config: &container.Config{Labels: map[string]string{labelManaged: "true"}},
		State:  &container.State{Status: container.StateExited},
	}
}

func TestLifecycleMutatesInspectedID(t *testing.T) {
	scenarios := []struct {
		name string
		ref  string
		// inspect is the container served for ref; nil means 404.
		inspect   func() *container.InspectResponse
		wantErrIs error
		wantErr   string // substring; "" with nil wantErrIs means success
		// wantMutation is true when the mutation request is expected.
		wantMutation bool
		// owned is true when the ownership checks pass, so start and
		// restart look for a running web_previous before mutating.
		owned bool
	}{
		{
			name:         "name resolves to full ID",
			ref:          "web",
			inspect:      func() *container.InspectResponse { return lifecycleInspect(lifecycleAppID) },
			wantMutation: true,
			owned:        true,
		},
		{
			name:         "ID prefix resolves to full ID",
			ref:          lifecycleAppID[:12],
			inspect:      func() *container.InspectResponse { return lifecycleInspect(lifecycleAppID) },
			wantMutation: true,
			owned:        true,
		},
		{
			name: "unmanaged container is not mutated",
			ref:  "web",
			inspect: func() *container.InspectResponse {
				c := lifecycleInspect(lifecycleAppID)
				c.Config.Labels = map[string]string{"other": "label"}
				return c
			},
			wantErrIs: ErrUnmanaged,
		},
		{
			name: "missing config is not mutated",
			ref:  "web",
			inspect: func() *container.InspectResponse {
				c := lifecycleInspect(lifecycleAppID)
				c.Config = nil
				return c
			},
			wantErrIs: ErrUnmanaged,
		},
		{
			name:      "not found is not mutated",
			ref:       "web",
			wantErrIs: ErrNotFound,
			wantErr:   `Application not found: "web"`,
		},
		{
			// A daemon that omits the ID must not make the call fall back
			// to the caller's reference.
			name: "empty inspected ID is never replaced by the reference",
			ref:  "web",
			inspect: func() *container.InspectResponse {
				return lifecycleInspect("")
			},
			wantErr: "container",
			owned:   true,
		},
	}

	for _, op := range lifecycleOps {
		for _, sc := range scenarios {
			t.Run(op.name+"/"+sc.name, func(t *testing.T) {
				inspectPath := "/containers/" + sc.ref + "/json"
				previousPath := "/containers/web_previous/json"
				mutation := op.request(lifecycleAppID)

				engine := &fakeEngine{
					handle: func(w http.ResponseWriter, r *http.Request, path string, _ []byte) bool {
						switch r.Method + " " + path {
						case "GET " + inspectPath:
							if sc.inspect == nil {
								writeEngineError(w, http.StatusNotFound)
								return true
							}
							writeEngineJSON(w, http.StatusOK, sc.inspect())
						case "GET " + previousPath:
							writeEngineError(w, http.StatusNotFound)
						case mutation:
							w.WriteHeader(http.StatusNoContent)
						default:
							t.Errorf("fake engine: unexpected request %s %s", r.Method, path)
							writeEngineError(w, http.StatusNotImplemented)
						}
						return true
					},
				}
				m := newFakeEngineManager(t, engine)

				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()

				err := op.call(m, ctx, sc.ref)

				switch {
				case sc.wantErrIs == nil && sc.wantErr == "":
					if err != nil {
						t.Fatalf("%s error = %v, want nil", op.name, err)
					}
				case err == nil:
					t.Fatalf("%s error = nil, want error", op.name)
				}
				if sc.wantErrIs != nil && !errors.Is(err, sc.wantErrIs) {
					t.Errorf("errors.Is(%v, %v) = false, want true", err, sc.wantErrIs)
				}
				if sc.wantErr != "" && !strings.Contains(err.Error(), sc.wantErr) {
					t.Errorf("%s error = %q, want substring %q", op.name, err, sc.wantErr)
				}

				want := []string{"GET " + inspectPath}
				if op.startsContainer && sc.owned {
					want = append(want, "GET "+previousPath)
				}
				if sc.wantMutation {
					want = append(want, mutation)
				}

				var got []string
				for _, req := range engine.log() {
					got = append(got, req.String())
				}
				if !reflect.DeepEqual(got, want) {
					t.Errorf("requests:\n got %q\nwant %q", got, want)
				}
			})
		}
	}
}

// TestGetAppLogsReadsInspectedID checks that logs are read from the
// container whose ownership was checked, by its inspected ID, and never
// from the caller's reference.
func TestGetAppLogsReadsInspectedID(t *testing.T) {
	for _, tc := range []struct {
		name      string
		inspected string // ID returned by the inspect
		wantLogs  bool
	}{
		{name: "full ID", inspected: lifecycleAppID, wantLogs: true},
		{name: "empty inspected ID", inspected: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			engine := &fakeEngine{
				handle: func(w http.ResponseWriter, r *http.Request, path string, _ []byte) bool {
					switch r.Method + " " + path {
					case "GET /containers/web/json":
						c := lifecycleInspect(tc.inspected)
						c.Config.Tty = true
						writeEngineJSON(w, http.StatusOK, c)
					case "GET /containers/" + lifecycleAppID + "/logs":
						w.WriteHeader(http.StatusOK)
						_, _ = w.Write([]byte("hello\n"))
					default:
						t.Errorf("fake engine: unexpected request %s %s", r.Method, path)
						writeEngineError(w, http.StatusNotImplemented)
					}
					return true
				},
			}
			m := newFakeEngineManager(t, engine)

			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()

			logs, err := m.GetAppLogs(ctx, "web")
			want := []string{"GET /containers/web/json"}
			if tc.wantLogs {
				if err != nil || logs != "hello\n" {
					t.Fatalf("GetAppLogs = (%q, %v), want hello", logs, err)
				}
				want = append(want, "GET /containers/"+lifecycleAppID+"/logs")
			} else if err == nil {
				t.Fatalf("GetAppLogs with an empty inspected ID succeeded")
			}

			var got []string
			for _, req := range engine.log() {
				got = append(got, req.String())
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("requests:\n got %q\nwant %q", got, want)
			}
		})
	}
}

// TestDeleteRunningAppIsNotRemoved pins the running-container conflict:
// the inspect happens, nothing is removed.
func TestDeleteRunningAppIsNotRemoved(t *testing.T) {
	engine := &fakeEngine{
		handle: func(w http.ResponseWriter, r *http.Request, path string, _ []byte) bool {
			if r.Method == http.MethodGet && path == "/containers/web/json" {
				c := lifecycleInspect(lifecycleAppID)
				c.State.Status = container.StateRunning
				c.State.Running = true
				writeEngineJSON(w, http.StatusOK, c)
				return true
			}
			t.Errorf("fake engine: unexpected request %s %s", r.Method, path)
			writeEngineError(w, http.StatusNotImplemented)
			return true
		},
	}
	m := newFakeEngineManager(t, engine)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	err := m.DeleteApp(ctx, "web")
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("DeleteApp error = %v, want ErrConflict", err)
	}
	if got := len(engine.log()); got != 1 {
		t.Errorf("request count = %d, want 1 (inspect only)", got)
	}
}
