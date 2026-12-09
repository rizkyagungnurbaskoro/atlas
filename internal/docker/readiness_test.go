package docker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
)

// Hermetic tests for WaitForReady. A fake Engine serves the app and
// atlas-proxy inspections and the probe exec (create, hijacked start
// with stdin, inspect); a fake clock makes the loop instantaneous and
// deterministic. Nothing touches a real daemon.

const (
	readyAppID   = "a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2"
	readyAppName = "demo"
	readyProxyID = "proxyid"
	readyAppIP   = "172.18.0.5"
)

// fakeReadinessClock advances only when the loop sleeps.
type fakeReadinessClock struct {
	mu     sync.Mutex
	t      time.Time
	sleeps int
	// onSleep, when set, runs before each sleep (with the sleep count).
	onSleep func(n int)
}

func (c *fakeReadinessClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeReadinessClock) sleep(ctx context.Context, d time.Duration) error {
	c.mu.Lock()
	c.sleeps++
	n := c.sleeps
	hook := c.onSleep
	c.mu.Unlock()
	if hook != nil {
		hook(n)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
	return nil
}

// probeReply scripts one probe exec.
type probeReply struct {
	stdout   string
	exitCode int
	// hang keeps the stream open after stdout (if any) until the
	// client closes it or the test ends, like a streaming body.
	hang bool
	// dropOnHalfClose makes the server discard its reply if the client
	// closes its write side shortly after the request, as uvicorn does.
	dropOnHalfClose bool
}

// readinessEngine is the fake Engine behind the readiness tests.
type readinessEngine struct {
	t *testing.T

	// app returns the app inspection for the n-th inspect (0-based);
	// a nil result answers 404.
	app       func(n int) *container.InspectResponse
	appStatus int // non-zero: every app inspect fails with this status

	proxyLabels   map[string]string
	proxyStopped  bool
	proxyStatus   int
	proxyNetworks map[string]any // NetworkSettings.Networks of atlas-proxy

	// probe returns the reply for the n-th probe exec (0-based).
	probe func(n int) probeReply
	// onAppInspect, when set, runs on every app inspect (with count).
	onAppInspect func(n int)

	release     chan struct{}
	releaseOnce sync.Once

	mu          sync.Mutex
	appInspects int
	execs       []readinessExec
	byID        map[string]int
}

type readinessExec struct {
	container string
	cmd       []string
	stdin     bool
	stdout    bool
	stderr    bool
	tty       bool
	input     []byte
}

func newReadinessEngine(t *testing.T) *readinessEngine {
	return &readinessEngine{
		t:           t,
		app:         func(int) *container.InspectResponse { return readyInspect() },
		proxyLabels: map[string]string{"atlas.proxy": "true"},
		proxyNetworks: map[string]any{
			atlasNetworkName: map[string]any{"IPAddress": "172.18.0.2"},
		},
		probe:   func(int) probeReply { return probeReply{stdout: "HTTP/1.1 200 OK\r\n\r\n"} },
		byID:    map[string]int{},
		release: make(chan struct{}),
	}
}

func (e *readinessEngine) execLog() []readinessExec {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]readinessExec(nil), e.execs...)
}

func (e *readinessEngine) handle(w http.ResponseWriter, r *http.Request, path string, body []byte) bool {
	switch {
	case r.Method == http.MethodGet &&
		(path == "/containers/"+readyAppID+"/json" || path == "/containers/"+readyAppName+"/json"):
		e.mu.Lock()
		n := e.appInspects
		e.appInspects++
		hook := e.onAppInspect
		e.mu.Unlock()
		if hook != nil {
			hook(n)
		}
		if e.appStatus != 0 {
			writeEngineError(w, e.appStatus)
			return true
		}
		c := e.app(n)
		if c == nil {
			writeEngineError(w, http.StatusNotFound)
			return true
		}
		writeEngineJSON(w, http.StatusOK, c)

	case r.Method == http.MethodGet && path == "/containers/"+atlasProxyContainer+"/json":
		if e.proxyStatus != 0 {
			writeEngineError(w, e.proxyStatus)
			return true
		}
		writeEngineJSON(w, http.StatusOK, map[string]any{
			"Id":              readyProxyID,
			"Name":            "/" + atlasProxyContainer,
			"Config":          map[string]any{"Labels": e.proxyLabels},
			"State":           map[string]any{"Running": !e.proxyStopped},
			"NetworkSettings": map[string]any{"Networks": e.proxyNetworks},
		})

	case r.Method == http.MethodPost && strings.HasPrefix(path, "/containers/") && strings.HasSuffix(path, "/exec"):
		var req struct {
			Cmd          []string
			AttachStdin  bool
			AttachStdout bool
			AttachStderr bool
			Tty          bool
		}
		_ = json.Unmarshal(body, &req)
		e.mu.Lock()
		e.execs = append(e.execs, readinessExec{
			container: strings.TrimSuffix(strings.TrimPrefix(path, "/containers/"), "/exec"),
			cmd:       req.Cmd,
			stdin:     req.AttachStdin,
			stdout:    req.AttachStdout,
			stderr:    req.AttachStderr,
			tty:       req.Tty,
		})
		n := len(e.execs) - 1
		id := fmt.Sprintf("probe%d", n)
		e.byID[id] = n
		e.mu.Unlock()
		writeEngineJSON(w, http.StatusCreated, map[string]string{"Id": id})

	case r.Method == http.MethodPost && strings.HasPrefix(path, "/exec/") && strings.HasSuffix(path, "/start"):
		id := strings.TrimSuffix(strings.TrimPrefix(path, "/exec/"), "/start")
		e.mu.Lock()
		n := e.byID[id]
		e.mu.Unlock()
		e.serveProbe(w, n)

	case r.Method == http.MethodGet && strings.HasPrefix(path, "/exec/") && strings.HasSuffix(path, "/json"):
		id := strings.TrimSuffix(strings.TrimPrefix(path, "/exec/"), "/json")
		e.mu.Lock()
		n := e.byID[id]
		e.mu.Unlock()
		writeEngineJSON(w, http.StatusOK, map[string]any{
			"ID":       id,
			"Running":  false,
			"ExitCode": e.probe(n).exitCode,
		})

	default:
		return false
	}
	return true
}

// serveProbe hijacks like the Engine, reads stdin until the request is
// complete (the blank line), then writes the scripted multiplexed
// output. The client is not expected to close its write side; see
// probeReply.dropOnHalfClose.
func (e *readinessEngine) serveProbe(w http.ResponseWriter, n int) {
	hijacker, ok := w.(http.Hijacker)
	if !ok {
		writeEngineError(w, http.StatusInternalServerError)
		return
	}
	conn, buf, err := hijacker.Hijack()
	if err != nil {
		return
	}
	defer conn.Close()

	fmt.Fprint(buf, "HTTP/1.1 101 UPGRADED\r\nContent-Type: application/vnd.docker.multiplexed-stream\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n")
	_ = buf.Flush()

	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	var input []byte
	chunk := make([]byte, 512)
	for !bytes.HasSuffix(input, []byte("\r\n\r\n")) {
		k, err := buf.Reader.Read(chunk)
		input = append(input, chunk[:k]...)
		if err != nil {
			break
		}
	}
	e.mu.Lock()
	e.execs[n].input = input
	e.mu.Unlock()

	reply := e.probe(n)
	if reply.dropOnHalfClose {
		// Like uvicorn: the app needs a moment to answer, and an EOF
		// from the client in that moment is a disconnect that voids
		// the response.
		_ = conn.SetReadDeadline(time.Now().Add(150 * time.Millisecond))
		if _, err := buf.Reader.Read(chunk); err == io.EOF {
			return
		}
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	}
	writeFrame(buf, 1, reply.stdout)
	_ = buf.Flush()
	if reply.hang {
		<-e.release
	}
}

// readyInspect returns a running, healthy-metadata app container.
func readyInspect() *container.InspectResponse {
	return &container.InspectResponse{
		ID:           readyAppID,
		Name:         "/" + readyAppName,
		RestartCount: 0,
		Config: &container.Config{
			Labels: map[string]string{
				labelManaged:       "true",
				labelApp:           readyAppName,
				labelRouteHostname: readyAppName + ".localhost",
				labelRoutePort:     "80",
			},
			ExposedPorts: network.PortSet{network.MustParsePort("80/tcp"): {}},
		},
		State: &container.State{
			Status:    container.StateRunning,
			Running:   true,
			StartedAt: "2026-11-20T01:00:00.000000000Z",
		},
		NetworkSettings: &container.NetworkSettings{
			Networks: map[string]*network.EndpointSettings{
				atlasNetworkName: {IPAddress: netip.MustParseAddr(readyAppIP)},
			},
		},
	}
}

// inspectWith returns an app script that serves the base inspection
// first and modified ones from call `from` on.
func inspectWith(from int, modify func(*container.InspectResponse)) func(int) *container.InspectResponse {
	return func(n int) *container.InspectResponse {
		c := readyInspect()
		if n >= from {
			modify(c)
		}
		return c
	}
}

func newReadinessManager(t *testing.T, e *readinessEngine) (*Manager, *fakeReadinessClock, *fakeEngine) {
	t.Helper()
	engine := &fakeEngine{handle: e.handle}
	manager := newFakeEngineManager(t, engine)
	clock := &fakeReadinessClock{t: time.Date(2026, 11, 20, 1, 0, 0, 0, time.UTC)}
	manager.readinessTiming = &readinessTiming{
		poll:      time.Second,
		stability: 3 * time.Second,
		heartbeat: 10 * time.Second,
		probe:     readinessProbeTimeout,
		now:       clock.now,
		sleep:     clock.sleep,
	}
	// Registered after the server's cleanup, so it runs first and no
	// hung probe handler outlives the test.
	t.Cleanup(func() { e.releaseOnce.Do(func() { close(e.release) }) })
	return manager, clock, engine
}

// assertReadOnly fails if any request could change a container: only
// inspections and the probe exec are allowed.
func assertReadOnly(t *testing.T, engine *fakeEngine) {
	t.Helper()
	for _, req := range engine.log() {
		switch {
		case req.Method == http.MethodGet && strings.HasPrefix(req.Path, "/containers/") && strings.HasSuffix(req.Path, "/json"):
		case req.Method == http.MethodPost && req.Path == "/containers/"+readyProxyID+"/exec":
		case req.Method == http.MethodPost && strings.HasPrefix(req.Path, "/exec/") && strings.HasSuffix(req.Path, "/start"):
		case req.Method == http.MethodGet && strings.HasPrefix(req.Path, "/exec/") && strings.HasSuffix(req.Path, "/json"):
		default:
			t.Errorf("readiness made a non-read-only request: %s", req)
		}
	}
}

func TestWaitForReady(t *testing.T) {

	tests := []struct {
		name   string
		setup  func(e *readinessEngine)
		opts   ReadinessOptions
		want   ReadinessResult // Status, Reason, ExitCode, HTTPStatus compared
		execs  int             // -1: do not check
		minDur time.Duration   // minimum fake Elapsed
	}{
		{
			name:   "ready after the stability window",
			want:   ReadinessResult{Status: ReadinessReady},
			execs:  1,
			minDur: 3 * time.Second,
		},
		{
			name: "any HTTP status without a path is ready",
			setup: func(e *readinessEngine) {
				e.probe = func(int) probeReply { return probeReply{stdout: "HTTP/1.1 404 Not Found\r\n\r\n", exitCode: 0} }
			},
			want:  ReadinessResult{Status: ReadinessReady},
			execs: 1,
		},
		{
			name: "redirect on a path is ready and not followed",
			setup: func(e *readinessEngine) {
				e.probe = func(int) probeReply {
					return probeReply{stdout: "HTTP/1.0 301 Moved\r\nLocation: http://evil.example/\r\n\r\n"}
				}
			},
			opts:  ReadinessOptions{Path: "/healthz"},
			want:  ReadinessResult{Status: ReadinessReady},
			execs: 1,
		},
		{
			name: "status line without reason phrase",
			setup: func(e *readinessEngine) {
				e.probe = func(int) probeReply { return probeReply{stdout: "HTTP/1.1 204\r\n\r\n"} }
			},
			want:  ReadinessResult{Status: ReadinessReady},
			execs: 1,
		},
		{
			name: "container exited",
			setup: func(e *readinessEngine) {
				e.probe = func(int) probeReply { return probeReply{exitCode: 1} }
				e.app = inspectWith(1, func(c *container.InspectResponse) {
					c.State.Status = container.StateExited
					c.State.Running = false
					c.State.ExitCode = 3
				})
			},
			want:  ReadinessResult{Status: ReadinessNotReady, Reason: ReadinessReasonExited, ExitCode: 3},
			execs: 1,
		},
		{
			name: "exited at the first inspection",
			setup: func(e *readinessEngine) {
				e.app = inspectWith(0, func(c *container.InspectResponse) {
					c.State.Status = container.StateExited
					c.State.Running = false
					c.State.ExitCode = 1
				})
			},
			want:  ReadinessResult{Status: ReadinessNotReady, Reason: ReadinessReasonExited, ExitCode: 1},
			execs: 0,
		},
		{
			name: "restart count increased",
			setup: func(e *readinessEngine) {
				e.app = inspectWith(1, func(c *container.InspectResponse) { c.RestartCount = 1 })
			},
			want:  ReadinessResult{Status: ReadinessNotReady, Reason: ReadinessReasonRestarting},
			execs: 1,
		},
		{
			name: "started at changed",
			setup: func(e *readinessEngine) {
				e.app = inspectWith(2, func(c *container.InspectResponse) { c.State.StartedAt = "2026-11-20T01:00:02Z" })
			},
			want:  ReadinessResult{Status: ReadinessNotReady, Reason: ReadinessReasonRestarting},
			execs: 1,
		},
		{
			name: "restarting",
			setup: func(e *readinessEngine) {
				e.app = inspectWith(0, func(c *container.InspectResponse) {
					c.State.Restarting = true
					c.State.Status = container.StateRestarting
				})
			},
			want:  ReadinessResult{Status: ReadinessNotReady, Reason: ReadinessReasonRestarting},
			execs: 0,
		},
		{
			name: "out of memory",
			setup: func(e *readinessEngine) {
				e.app = inspectWith(1, func(c *container.InspectResponse) {
					c.State.OOMKilled = true
					c.State.Running = false
					c.State.ExitCode = 137
				})
			},
			want:  ReadinessResult{Status: ReadinessNotReady, Reason: ReadinessReasonOOMKilled, ExitCode: 137},
			execs: 1,
		},
		{
			name: "OOM kill of a child while running is not terminal",
			setup: func(e *readinessEngine) {
				e.app = inspectWith(1, func(c *container.InspectResponse) { c.State.OOMKilled = true })
			},
			want:  ReadinessResult{Status: ReadinessReady},
			execs: 1,
		},
		{
			name: "out of memory while restarting",
			setup: func(e *readinessEngine) {
				e.app = inspectWith(1, func(c *container.InspectResponse) {
					c.State.OOMKilled = true
					c.State.Restarting = true
				})
			},
			want:  ReadinessResult{Status: ReadinessNotReady, Reason: ReadinessReasonOOMKilled},
			execs: 1,
		},
		{
			name: "unhealthy vetoes a successful probe",
			setup: func(e *readinessEngine) {
				e.app = inspectWith(1, func(c *container.InspectResponse) {
					c.State.Health = &container.Health{Status: container.Unhealthy}
				})
			},
			want:  ReadinessResult{Status: ReadinessNotReady, Reason: ReadinessReasonUnhealthy},
			execs: 1,
		},
		{
			name: "healthy replaces the probe",
			setup: func(e *readinessEngine) {
				e.app = inspectWith(0, func(c *container.InspectResponse) {
					c.State.Health = &container.Health{Status: container.Healthy}
				})
			},
			want:   ReadinessResult{Status: ReadinessReady},
			execs:  0,
			minDur: 3 * time.Second,
		},
		{
			name: "health starting with a successful probe",
			setup: func(e *readinessEngine) {
				e.app = inspectWith(0, func(c *container.InspectResponse) {
					c.State.Health = &container.Health{Status: container.Starting}
				})
			},
			want:  ReadinessResult{Status: ReadinessReady},
			execs: 1,
		},
		{
			name:  "unlabeled proxy is never exec'd",
			setup: func(e *readinessEngine) { e.proxyLabels = map[string]string{} },
			opts:  ReadinessOptions{Timeout: 5 * time.Second},
			want:  ReadinessResult{Status: ReadinessUnknown, Reason: ReadinessReasonProxyUnavailable},
			execs: 0,
		},
		{
			name:  "stopped proxy",
			setup: func(e *readinessEngine) { e.proxyStopped = true },
			opts:  ReadinessOptions{Timeout: 5 * time.Second},
			want:  ReadinessResult{Status: ReadinessUnknown, Reason: ReadinessReasonProxyUnavailable},
			execs: 0,
		},
		{
			name:  "missing proxy",
			setup: func(e *readinessEngine) { e.proxyStatus = http.StatusNotFound },
			opts:  ReadinessOptions{Timeout: 5 * time.Second},
			want:  ReadinessResult{Status: ReadinessUnknown, Reason: ReadinessReasonProxyUnavailable},
			execs: 0,
		},
		{
			name: "proxy missing but the app crashes",
			setup: func(e *readinessEngine) {
				e.proxyStatus = http.StatusNotFound
				e.app = inspectWith(2, func(c *container.InspectResponse) {
					c.State.Running = false
					c.State.ExitCode = 2
				})
			},
			want:  ReadinessResult{Status: ReadinessNotReady, Reason: ReadinessReasonExited, ExitCode: 2},
			execs: 0,
		},
		{
			name: "proxy not attached to atlas-network",
			setup: func(e *readinessEngine) {
				e.proxyNetworks = map[string]any{"bridge": map[string]any{"IPAddress": "172.17.0.2"}}
			},
			opts:  ReadinessOptions{Timeout: 5 * time.Second},
			want:  ReadinessResult{Status: ReadinessUnknown, Reason: ReadinessReasonProxyUnavailable},
			execs: 0,
		},
		{
			name:  "proxy without network settings",
			setup: func(e *readinessEngine) { e.proxyNetworks = nil },
			opts:  ReadinessOptions{Timeout: 5 * time.Second},
			want:  ReadinessResult{Status: ReadinessUnknown, Reason: ReadinessReasonProxyUnavailable},
			execs: 0,
		},
		{
			name: "paused and healthy is never ready",
			setup: func(e *readinessEngine) {
				e.app = inspectWith(0, func(c *container.InspectResponse) {
					c.State.Paused = true
					c.State.Status = container.StatePaused
					c.State.Health = &container.Health{Status: container.Healthy}
				})
			},
			opts:  ReadinessOptions{Timeout: 6 * time.Second},
			want:  ReadinessResult{Status: ReadinessUnknown, Reason: ReadinessReasonProbeUnavailable},
			execs: 0,
		},
		{
			name: "paused after a successful probe waits until unpaused",
			setup: func(e *readinessEngine) {
				e.app = func(n int) *container.InspectResponse {
					c := readyInspect()
					if n >= 1 && n <= 5 {
						c.State.Paused = true
						c.State.Status = container.StatePaused
					}
					return c
				}
			},
			opts:   ReadinessOptions{Timeout: 10 * time.Second},
			want:   ReadinessResult{Status: ReadinessReady},
			execs:  1,
			minDur: 6 * time.Second,
		},
		{
			name: "status line wins over the exit code",
			setup: func(e *readinessEngine) {
				e.probe = func(int) probeReply { return probeReply{stdout: "HTTP/1.1 200 OK\r\n\r\n", exitCode: 127} }
			},
			want:  ReadinessResult{Status: ReadinessReady},
			execs: 1,
		},
		{
			name: "nc missing in the proxy",
			setup: func(e *readinessEngine) {
				e.probe = func(int) probeReply { return probeReply{exitCode: 127} }
			},
			opts:  ReadinessOptions{Timeout: 5 * time.Second},
			want:  ReadinessResult{Status: ReadinessUnknown, Reason: ReadinessReasonProbeUnavailable},
			execs: -1,
		},
		{
			name: "nc not executable in the proxy",
			setup: func(e *readinessEngine) {
				e.probe = func(int) probeReply { return probeReply{exitCode: 126} }
			},
			opts:  ReadinessOptions{Timeout: 5 * time.Second},
			want:  ReadinessResult{Status: ReadinessUnknown, Reason: ReadinessReasonProbeUnavailable},
			execs: -1,
		},
		{
			name: "connection refused until the deadline",
			setup: func(e *readinessEngine) {
				e.probe = func(int) probeReply { return probeReply{exitCode: 1} }
			},
			opts:   ReadinessOptions{Timeout: 8 * time.Second},
			want:   ReadinessResult{Status: ReadinessNotReady, Reason: ReadinessReasonTimeout},
			execs:  8,
			minDur: 8 * time.Second,
		},
		{
			name: "non-HTTP response is not ready",
			setup: func(e *readinessEngine) {
				e.probe = func(int) probeReply { return probeReply{stdout: "SSH-2.0-OpenSSH_9.6\r\n"} }
			},
			opts:  ReadinessOptions{Timeout: 5 * time.Second},
			want:  ReadinessResult{Status: ReadinessNotReady, Reason: ReadinessReasonTimeout},
			execs: -1,
		},
		{
			name: "path answers 404 until the deadline",
			setup: func(e *readinessEngine) {
				e.probe = func(int) probeReply { return probeReply{stdout: "HTTP/1.1 404 Not Found\r\n\r\n"} }
			},
			opts:  ReadinessOptions{Path: "/healthz", Timeout: 5 * time.Second},
			want:  ReadinessResult{Status: ReadinessNotReady, Reason: ReadinessReasonHTTPStatus, HTTPStatus: 404},
			execs: -1,
		},
		{
			name: "path answers 503 then 200",
			setup: func(e *readinessEngine) {
				e.probe = func(n int) probeReply {
					if n < 2 {
						return probeReply{stdout: "HTTP/1.1 503 Service Unavailable\r\n\r\n"}
					}
					return probeReply{stdout: "HTTP/1.1 200 OK\r\n\r\n"}
				}
			},
			opts:  ReadinessOptions{Path: "/healthz"},
			want:  ReadinessResult{Status: ReadinessReady},
			execs: 3,
		},
		{
			name: "invalid route port label",
			setup: func(e *readinessEngine) {
				e.app = inspectWith(0, func(c *container.InspectResponse) { c.Config.Labels[labelRoutePort] = "99999" })
			},
			opts:  ReadinessOptions{Timeout: 5 * time.Second},
			want:  ReadinessResult{Status: ReadinessUnknown, Reason: ReadinessReasonInvalidRouteMetadata},
			execs: 0,
		},
		{
			name: "invalid container name",
			setup: func(e *readinessEngine) {
				e.app = inspectWith(0, func(c *container.InspectResponse) { c.Name = "/Demo;x" })
			},
			opts:  ReadinessOptions{Timeout: 5 * time.Second},
			want:  ReadinessResult{Status: ReadinessUnknown, Reason: ReadinessReasonInvalidRouteMetadata},
			execs: 0,
		},
		{
			name: "hostname label mismatch",
			setup: func(e *readinessEngine) {
				e.app = inspectWith(0, func(c *container.InspectResponse) {
					c.Config.Labels[labelRouteHostname] = "demo.evil.example"
				})
			},
			opts:  ReadinessOptions{Timeout: 5 * time.Second},
			want:  ReadinessResult{Status: ReadinessUnknown, Reason: ReadinessReasonInvalidRouteMetadata},
			execs: 0,
		},
		{
			name: "route port not exposed",
			setup: func(e *readinessEngine) {
				e.app = inspectWith(0, func(c *container.InspectResponse) {
					c.Config.ExposedPorts = network.PortSet{network.MustParsePort("8080/tcp"): {}}
				})
			},
			opts:  ReadinessOptions{Timeout: 5 * time.Second},
			want:  ReadinessResult{Status: ReadinessUnknown, Reason: ReadinessReasonInvalidRouteMetadata},
			execs: 0,
		},
		{
			name:  "requested port disagrees with the label",
			opts:  ReadinessOptions{Port: 8080, Timeout: 5 * time.Second},
			want:  ReadinessResult{Status: ReadinessUnknown, Reason: ReadinessReasonInvalidRouteMetadata},
			execs: 0,
		},
		{
			name: "requested port without route labels",
			setup: func(e *readinessEngine) {
				e.app = inspectWith(0, func(c *container.InspectResponse) {
					delete(c.Config.Labels, labelRoutePort)
					delete(c.Config.Labels, labelRouteHostname)
				})
			},
			opts:  ReadinessOptions{Port: 80},
			want:  ReadinessResult{Status: ReadinessReady},
			execs: 1,
		},
		{
			name:  "invalid path is never sent",
			opts:  ReadinessOptions{Path: "/x HTTP/1.1\r\nHost: evil", Timeout: 5 * time.Second},
			want:  ReadinessResult{Status: ReadinessUnknown, Reason: ReadinessReasonInvalidRouteMetadata},
			execs: 0,
		},
		{
			name: "not on atlas-network",
			setup: func(e *readinessEngine) {
				e.app = inspectWith(0, func(c *container.InspectResponse) {
					c.NetworkSettings.Networks = map[string]*network.EndpointSettings{
						"bridge": {IPAddress: netip.MustParseAddr("172.17.0.2")},
					}
				})
			},
			opts:  ReadinessOptions{Timeout: 5 * time.Second},
			want:  ReadinessResult{Status: ReadinessUnknown, Reason: ReadinessReasonNotOnNetwork},
			execs: 0,
		},
		{
			name: "loopback address",
			setup: func(e *readinessEngine) {
				e.app = inspectWith(0, func(c *container.InspectResponse) {
					c.NetworkSettings.Networks[atlasNetworkName].IPAddress = netip.MustParseAddr("127.0.0.1")
				})
			},
			opts:  ReadinessOptions{Timeout: 5 * time.Second},
			want:  ReadinessResult{Status: ReadinessUnknown, Reason: ReadinessReasonNotOnNetwork},
			execs: 0,
		},
		{
			name: "no address yet",
			setup: func(e *readinessEngine) {
				e.app = inspectWith(0, func(c *container.InspectResponse) {
					c.NetworkSettings.Networks[atlasNetworkName].IPAddress = netip.Addr{}
				})
			},
			opts:  ReadinessOptions{Timeout: 5 * time.Second},
			want:  ReadinessResult{Status: ReadinessUnknown, Reason: ReadinessReasonNotOnNetwork},
			execs: 0,
		},
		{
			name: "address assigned on a later poll",
			setup: func(e *readinessEngine) {
				e.app = func(n int) *container.InspectResponse {
					c := readyInspect()
					if n < 2 {
						c.NetworkSettings.Networks[atlasNetworkName].IPAddress = netip.MustParseAddr("169.254.1.1")
					}
					return c
				}
			},
			want:  ReadinessResult{Status: ReadinessReady},
			execs: 1,
		},
		{
			name: "unmanaged container",
			setup: func(e *readinessEngine) {
				e.app = inspectWith(0, func(c *container.InspectResponse) { c.Config.Labels[labelManaged] = "false" })
			},
			want:  ReadinessResult{Status: ReadinessUnknown, Reason: ReadinessReasonInvalidRouteMetadata},
			execs: 0,
		},
		{
			name:  "container removed before the check",
			setup: func(e *readinessEngine) { e.app = func(int) *container.InspectResponse { return nil } },
			want:  ReadinessResult{Status: ReadinessUnknown, Reason: ReadinessReasonCanceled},
			execs: 0,
		},
		{
			name: "container removed during the check",
			setup: func(e *readinessEngine) {
				e.probe = func(int) probeReply { return probeReply{exitCode: 1} }
				e.app = func(n int) *container.InspectResponse {
					if n >= 2 {
						return nil
					}
					return readyInspect()
				}
			},
			want:  ReadinessResult{Status: ReadinessUnknown, Reason: ReadinessReasonCanceled},
			execs: -1,
		},
		{
			name:  "Docker unavailable",
			setup: func(e *readinessEngine) { e.appStatus = http.StatusInternalServerError },
			want:  ReadinessResult{Status: ReadinessUnknown, Reason: ReadinessReasonDockerUnavailable},
			execs: 0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newReadinessEngine(t)
			if tt.setup != nil {
				tt.setup(e)
			}
			manager, _, engine := newReadinessManager(t, e)

			got := manager.WaitForReady(context.Background(), readyAppID, tt.opts)

			if got.Status != tt.want.Status || got.Reason != tt.want.Reason ||
				got.ExitCode != tt.want.ExitCode || got.HTTPStatus != tt.want.HTTPStatus {
				t.Fatalf("WaitForReady = %+v, want status=%s reason=%q exit=%d http=%d",
					got, tt.want.Status, tt.want.Reason, tt.want.ExitCode, tt.want.HTTPStatus)
			}
			if got.Ready() != (tt.want.Status == ReadinessReady) {
				t.Errorf("Ready() = %t for %s", got.Ready(), got.Status)
			}
			if tt.execs >= 0 {
				if n := len(e.execLog()); n != tt.execs {
					t.Errorf("probe execs = %d, want %d", n, tt.execs)
				}
			}
			if got.Elapsed < tt.minDur {
				t.Errorf("Elapsed = %s, want at least %s", got.Elapsed, tt.minDur)
			}
			assertReadOnly(t, engine)
		})
	}
}

// TestWaitForReadyProbeRequest pins the exec command and the exact
// request bytes written to nc's stdin.
func TestWaitForReadyProbeRequest(t *testing.T) {
	tests := []struct {
		name     string
		cfg      Config
		opts     ReadinessOptions
		labels   func(map[string]string)
		wantPort string
		wantReq  string
	}{
		{
			name:     "default path and route port",
			wantPort: "80",
			wantReq:  "GET / HTTP/1.0\r\nHost: demo.localhost\r\nUser-Agent: atlas-readiness\r\nConnection: close\r\n\r\n",
		},
		{
			name:     "configured path",
			opts:     ReadinessOptions{Path: "/healthz?probe=1", Port: 80},
			wantPort: "80",
			wantReq:  "GET /healthz?probe=1 HTTP/1.0\r\nHost: demo.localhost\r\nUser-Agent: atlas-readiness\r\nConnection: close\r\n\r\n",
		},
		{
			name: "custom base domain",
			cfg:  Config{BaseDomain: "apps.test"},
			labels: func(l map[string]string) {
				l[labelRouteHostname] = "demo.apps.test"
			},
			wantPort: "80",
			wantReq:  "GET / HTTP/1.0\r\nHost: demo.apps.test\r\nUser-Agent: atlas-readiness\r\nConnection: close\r\n\r\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newReadinessEngine(t)
			e.app = func(int) *container.InspectResponse {
				c := readyInspect()
				if tt.labels != nil {
					tt.labels(c.Config.Labels)
				}
				return c
			}
			manager, _, _ := newReadinessManager(t, e)
			manager.cfg = tt.cfg

			if got := manager.WaitForReady(context.Background(), readyAppName, tt.opts); !got.Ready() {
				t.Fatalf("WaitForReady = %+v, want ready", got)
			}

			execs := e.execLog()
			if len(execs) != 1 {
				t.Fatalf("execs = %d, want 1", len(execs))
			}
			x := execs[0]
			if x.container != readyProxyID {
				t.Errorf("exec target = %q, want the inspected proxy ID %q", x.container, readyProxyID)
			}
			wantCmd := []string{"nc", "-w", "2", readyAppIP, tt.wantPort}
			if !slices.Equal(x.cmd, wantCmd) {
				t.Errorf("cmd = %q, want %q", x.cmd, wantCmd)
			}
			if !x.stdin || !x.stdout || !x.stderr || x.tty {
				t.Errorf("exec attach = stdin %t stdout %t stderr %t tty %t, want stdin/stdout/stderr without TTY",
					x.stdin, x.stdout, x.stderr, x.tty)
			}
			if string(x.input) != tt.wantReq {
				t.Errorf("request = %q, want %q", x.input, tt.wantReq)
			}
		})
	}
}

// TestWaitForReadyServerDropsHalfClosedConnection is a regression test
// for servers (uvicorn) that treat the client's FIN as a disconnect and
// never answer. The probe must not half-close before the status line
// arrives, and the status semantics must be unchanged.
func TestWaitForReadyServerDropsHalfClosedConnection(t *testing.T) {
	tests := []struct {
		name       string
		stdout     string
		hang       bool
		opts       ReadinessOptions
		wantStatus ReadinessStatus
		wantReason string
		wantHTTP   int
	}{
		{name: "200 is ready", stdout: "HTTP/1.1 200 OK\r\n\r\n", wantStatus: ReadinessReady},
		{name: "streaming body is ready", stdout: "HTTP/1.1 200 OK\r\n\r\n", hang: true, wantStatus: ReadinessReady},
		{
			name: "404 on a configured path", stdout: "HTTP/1.1 404 Not Found\r\n\r\n",
			opts:       ReadinessOptions{Path: "/healthz", Timeout: 5 * time.Second},
			wantStatus: ReadinessNotReady, wantReason: ReadinessReasonHTTPStatus, wantHTTP: 404,
		},
		{
			name: "503 on a configured path", stdout: "HTTP/1.1 503 Service Unavailable\r\n\r\n",
			opts:       ReadinessOptions{Path: "/healthz", Timeout: 5 * time.Second},
			wantStatus: ReadinessNotReady, wantReason: ReadinessReasonHTTPStatus, wantHTTP: 503,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newReadinessEngine(t)
			e.probe = func(int) probeReply {
				return probeReply{stdout: tt.stdout, hang: tt.hang, dropOnHalfClose: true}
			}
			manager, _, _ := newReadinessManager(t, e)
			manager.readinessTiming.probe = 2 * time.Second

			got := manager.WaitForReady(context.Background(), readyAppID, tt.opts)
			if got.Status != tt.wantStatus || got.Reason != tt.wantReason || got.HTTPStatus != tt.wantHTTP {
				t.Fatalf("WaitForReady = %+v (err %v), want %s/%s/%d",
					got, got.Err, tt.wantStatus, tt.wantReason, tt.wantHTTP)
			}
		})
	}
}

// TestWaitForReadyLargeResponseIsCapped checks that an oversized
// response is drained and only the status line is used.
func TestWaitForReadyLargeResponseIsCapped(t *testing.T) {
	e := newReadinessEngine(t)
	big := "HTTP/1.1 200 OK\r\n\r\n" + strings.Repeat("x", 1<<20)
	e.probe = func(int) probeReply { return probeReply{stdout: big} }
	manager, _, _ := newReadinessManager(t, e)

	if got := manager.WaitForReady(context.Background(), readyAppID, ReadinessOptions{}); !got.Ready() {
		t.Fatalf("WaitForReady = %+v, want ready", got)
	}
}

func TestWaitForReadyHeartbeat(t *testing.T) {
	e := newReadinessEngine(t)
	e.probe = func(int) probeReply { return probeReply{exitCode: 1} }
	manager, clock, _ := newReadinessManager(t, e)

	var reports []time.Time
	var messages []string
	got := manager.WaitForReady(context.Background(), readyAppID, ReadinessOptions{
		Timeout: 30 * time.Second,
		Report: func(message string) {
			reports = append(reports, clock.now())
			messages = append(messages, message)
		},
	})
	if got.Status != ReadinessNotReady || got.Reason != ReadinessReasonTimeout {
		t.Fatalf("WaitForReady = %+v, want not_ready timeout", got)
	}
	if len(reports) != 2 {
		t.Fatalf("reports = %q, want 2 heartbeats in 30s", messages)
	}
	if gap := reports[1].Sub(reports[0]); gap < 10*time.Second {
		t.Errorf("heartbeats %s apart, want at least 10s", gap)
	}
	if messages[0] != "Still waiting for application readiness (10s elapsed)" {
		t.Errorf("heartbeat = %q", messages[0])
	}
}

func TestWaitForReadyTimeoutDefaultsAndMinimum(t *testing.T) {
	tests := []struct {
		name    string
		timeout time.Duration
		want    time.Duration
	}{
		{name: "default", timeout: 0, want: DefaultReadinessTimeout},
		{name: "raised to window plus a poll", timeout: time.Second, want: 4 * time.Second},
		{name: "explicit", timeout: 7 * time.Second, want: 7 * time.Second},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newReadinessEngine(t)
			e.probe = func(int) probeReply { return probeReply{exitCode: 1} }
			manager, _, _ := newReadinessManager(t, e)

			got := manager.WaitForReady(context.Background(), readyAppID, ReadinessOptions{Timeout: tt.timeout})
			if got.Reason != ReadinessReasonTimeout || got.Elapsed != tt.want {
				t.Fatalf("WaitForReady = %+v, want timeout after %s", got, tt.want)
			}
		})
	}
}

// TestWaitForReadyCanceledWithinOnePoll cancels during a real (long)
// poll sleep; the wait must end promptly with unknown/canceled.
func TestWaitForReadyCanceledWithinOnePoll(t *testing.T) {
	e := newReadinessEngine(t)
	e.probe = func(int) probeReply { return probeReply{exitCode: 1} }
	manager, _, _ := newReadinessManager(t, e)
	manager.readinessTiming.poll = time.Hour
	manager.readinessTiming.sleep = sleepContext
	manager.readinessTiming.now = time.Now

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	probed := make(chan struct{})
	var once sync.Once
	e.onAppInspect = func(n int) { once.Do(func() { close(probed) }) }

	done := make(chan ReadinessResult, 1)
	go func() {
		done <- manager.WaitForReady(ctx, readyAppID, ReadinessOptions{Timeout: 2 * time.Hour})
	}()

	<-probed
	cancel()

	select {
	case got := <-done:
		if got.Status != ReadinessUnknown || got.Reason != ReadinessReasonCanceled {
			t.Fatalf("WaitForReady = %+v, want unknown canceled", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("WaitForReady did not return after cancellation")
	}
}

// TestWaitForReadyCanceledBeforeProbe cancels between polls with the
// fake clock: no further probe runs.
func TestWaitForReadyCanceledBeforeProbe(t *testing.T) {
	e := newReadinessEngine(t)
	e.probe = func(int) probeReply { return probeReply{exitCode: 1} }
	manager, clock, _ := newReadinessManager(t, e)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	clock.onSleep = func(n int) {
		if n == 2 {
			cancel()
		}
	}

	got := manager.WaitForReady(ctx, readyAppID, ReadinessOptions{})
	if got.Status != ReadinessUnknown || got.Reason != ReadinessReasonCanceled {
		t.Fatalf("WaitForReady = %+v, want unknown canceled", got)
	}
	if n := len(e.execLog()); n != 2 {
		t.Errorf("probe execs = %d, want 2 (none after cancel)", n)
	}
}

func TestParseProbeStatus(t *testing.T) {
	tests := []struct {
		out    string
		want   int
		wantOK bool
	}{
		{"HTTP/1.1 200 OK\r\n", 200, true},
		{"HTTP/1.0 503 Service Unavailable\r\n", 503, true},
		{"HTTP/1.1 101 Switching\r\n", 101, true},
		{"HTTP/1.1 204\r\n", 204, true},
		{"HTTP/1.1 600 Weird\r\n", 0, false},
		{"HTTP/1.1 099 Low\r\n", 0, false},
		{"HTTP/2 200 OK\r\n", 0, false},
		{"HTTP/1.1 20 OK\r\n", 0, false},
		{"HTTP/1.1 2000 OK\r\n", 0, false},
		{" HTTP/1.1 200 OK\r\n", 0, false},
		{"garbage\r\nHTTP/1.1 200 OK\r\n", 0, false},
		{"", 0, false},
	}
	for _, tt := range tests {
		got, ok := parseProbeStatus([]byte(tt.out))
		if got != tt.want || ok != tt.wantOK {
			t.Errorf("parseProbeStatus(%q) = (%d, %t), want (%d, %t)", tt.out, got, ok, tt.want, tt.wantOK)
		}
	}
}

func TestReadinessAddr(t *testing.T) {
	tests := []struct {
		ip   string
		want bool
	}{
		{"172.18.0.5", true},
		{"10.0.0.2", true},
		{"fd00::5", true},
		{"::ffff:172.18.0.5", true},
		{"127.0.0.1", false},
		{"::1", false},
		{"0.0.0.0", false},
		{"::", false},
		{"224.0.0.1", false},
		{"169.254.10.1", false},
		{"fe80::1", false},
		{"ff02::1", false},
	}
	for _, tt := range tests {
		c := readyInspect()
		c.NetworkSettings.Networks[atlasNetworkName].IPAddress = netip.MustParseAddr(tt.ip)
		if _, ok := readinessAddr(*c); ok != tt.want {
			t.Errorf("readinessAddr(%s) = %t, want %t", tt.ip, ok, tt.want)
		}
	}
	c := readyInspect()
	c.NetworkSettings = nil
	if _, ok := readinessAddr(*c); ok {
		t.Error("readinessAddr accepted a container without network settings")
	}
}

// TestWaitForReadyProbeHangs checks that a probe that never answers is
// cut off by the per-probe bound and counts as no response.
func TestWaitForReadyProbeHangs(t *testing.T) {
	e := newReadinessEngine(t)
	e.probe = func(int) probeReply { return probeReply{hang: true} }
	manager, _, _ := newReadinessManager(t, e)
	manager.readinessTiming.probe = 50 * time.Millisecond

	got := manager.WaitForReady(context.Background(), readyAppID, ReadinessOptions{Timeout: 5 * time.Second})
	if got.Status != ReadinessNotReady || got.Reason != ReadinessReasonTimeout {
		t.Fatalf("WaitForReady = %+v, want not_ready timeout", got)
	}
	if n := len(e.execLog()); n != 5 {
		t.Errorf("probe execs = %d, want one per poll (5)", n)
	}
}

// TestWaitForReadyStreamingBody is a regression test: an app that sends
// a valid status line and then keeps the body open (SSE, chunked, slow
// body) is ready; the captured status line is used even though the
// probe stream is cut off by the per-probe bound.
func TestWaitForReadyStreamingBody(t *testing.T) {
	e := newReadinessEngine(t)
	e.probe = func(int) probeReply { return probeReply{stdout: "HTTP/1.1 200 OK\r\n\r\n", hang: true} }
	manager, _, _ := newReadinessManager(t, e)
	manager.readinessTiming.probe = 50 * time.Millisecond

	got := manager.WaitForReady(context.Background(), readyAppID, ReadinessOptions{Timeout: 5 * time.Second})
	if !got.Ready() {
		t.Fatalf("WaitForReady = %+v, want ready", got)
	}
	if n := len(e.execLog()); n != 1 {
		t.Errorf("probe execs = %d, want 1", n)
	}
}

// TestWaitForReadyStopsReadingAfterStatusLine checks that the probe
// stops reading once the first line is captured: a large, endless body
// does not hold the probe until its bound.
func TestWaitForReadyStopsReadingAfterStatusLine(t *testing.T) {
	e := newReadinessEngine(t)
	body := "HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\n\r\n" + strings.Repeat("data: x\n\n", 1<<16)
	e.probe = func(int) probeReply { return probeReply{stdout: body, hang: true} }
	manager, _, _ := newReadinessManager(t, e)
	manager.readinessTiming.probe = time.Minute

	started := time.Now()
	got := manager.WaitForReady(context.Background(), readyAppID, ReadinessOptions{})
	if !got.Ready() {
		t.Fatalf("WaitForReady = %+v, want ready", got)
	}
	if wall := time.Since(started); wall > 10*time.Second {
		t.Errorf("probe took %s of wall time, want it to stop after the status line", wall)
	}
}

func TestStatusLineWriter(t *testing.T) {
	w := &statusLineWriter{limit: 16}
	if _, err := w.Write([]byte("HTTP/1.1 2")); err != nil {
		t.Fatalf("partial line: %v", err)
	}
	if _, err := w.Write([]byte("00 OK\r\nrest")); !errors.Is(err, errStatusLineCaptured) {
		t.Fatalf("complete line: err = %v, want errStatusLineCaptured", err)
	}

	w = &statusLineWriter{limit: 4}
	if n, err := w.Write([]byte("abcdefgh")); n != 8 || !errors.Is(err, errStatusLineCaptured) || w.buf.String() != "abcd" {
		t.Fatalf("over limit: n=%d err=%v buf=%q", n, err, w.buf.String())
	}
}
