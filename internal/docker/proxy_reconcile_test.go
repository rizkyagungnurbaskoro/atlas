package docker

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
	"github.com/rizkyagungnurbaskoro/atlas/internal/appaddr"
)

// Hermetic tests for proxy reconciliation. A fake Engine serves
// atlas-proxy inspect, the container list, the copy API, and exec
// (create, hijacked start, inspect); nothing touches a real daemon.

// secretLabelValue marks label values that must never leak into
// Skipped entries or errors.
const secretLabelValue = "leak-canary-9f3b"

const (
	execRead     = "read"
	execValidate = "validate"
	execActivate = "activate"
	execOther    = "other"
)

// execResult scripts one exec kind.
type execResult struct {
	createStatus int // non-zero: ExecCreate fails with this status
	exitCode     int
	stdout       string
	stderr       string
	// hang makes exec start complete the upgrade and then neither
	// write nor close the stream, like a stuck nginx -t or reload.
	hang bool
}

type reconcileEngine struct {
	proxyStatus  int // GET /containers/atlas-proxy/json; 0 = 200
	proxyLabels  map[string]string
	proxyStopped bool
	listStatus   int // GET /containers/json; 0 = 200
	containers   []container.Summary
	execs        map[string]execResult // by exec kind
	copyStatus   int                   // PUT archive; 0 = 200

	mu     sync.Mutex
	nextID int
	byID   map[string]execRecord
	kinds  []string // exec kinds in creation order
	staged [][]byte // staged candidate contents

	// release unblocks hung exec streams; closed at test cleanup.
	release     chan struct{}
	releaseOnce sync.Once
}

type execRecord struct {
	kind string
	tty  bool
	cmd  []string
}

func newReconcileEngine() *reconcileEngine {
	return &reconcileEngine{
		proxyLabels: map[string]string{"atlas.proxy": "true"},
		execs:       map[string]execResult{},
		byID:        map[string]execRecord{},
		release:     make(chan struct{}),
	}
}

func classifyExec(cmd []string) string {
	script := strings.Join(cmd, " ")
	switch {
	case strings.Contains(script, readActiveRoutesCommand):
		return execRead
	case strings.Contains(script, "nginx -t -c /tmp/atlas-candidate-test.conf"):
		return execValidate
	case strings.Contains(script, "candidate=/tmp/atlas-routes.conf.candidate"):
		return execActivate
	default:
		return execOther
	}
}

func (e *reconcileEngine) execKinds() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.kinds...)
}

func (e *reconcileEngine) stagedContents() [][]byte {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([][]byte(nil), e.staged...)
}

func (e *reconcileEngine) records() []execRecord {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []execRecord
	for i := 1; i <= e.nextID; i++ {
		out = append(out, e.byID[fmt.Sprintf("exec%d", i)])
	}
	return out
}

func (e *reconcileEngine) handle(w http.ResponseWriter, r *http.Request, path string, body []byte) bool {
	switch {
	case r.Method == http.MethodGet && path == "/containers/"+atlasProxyContainer+"/json":
		if e.proxyStatus != 0 && e.proxyStatus != http.StatusOK {
			writeEngineError(w, e.proxyStatus)
			return true
		}
		writeEngineJSON(w, http.StatusOK, map[string]any{
			"Id":     "proxyid",
			"Name":   "/" + atlasProxyContainer,
			"Config": map[string]any{"Labels": e.proxyLabels},
			"State":  map[string]any{"Running": !e.proxyStopped},
		})

	case r.Method == http.MethodGet && path == "/containers/json":
		if e.listStatus != 0 {
			writeEngineError(w, e.listStatus)
			return true
		}
		items := e.containers
		if items == nil {
			items = []container.Summary{}
		}
		writeEngineJSON(w, http.StatusOK, items)

	case r.Method == http.MethodPut && path == "/containers/"+atlasProxyContainer+"/archive":
		if e.copyStatus != 0 {
			writeEngineError(w, e.copyStatus)
			return true
		}
		content, err := untarCandidate(body)
		if err != nil {
			writeEngineError(w, http.StatusBadRequest)
			return true
		}
		e.mu.Lock()
		e.staged = append(e.staged, content)
		e.mu.Unlock()
		w.WriteHeader(http.StatusOK)

	case r.Method == http.MethodPost && path == "/containers/"+atlasProxyContainer+"/exec":
		var req struct {
			Cmd []string
			Tty bool
		}
		_ = json.Unmarshal(body, &req)
		kind := classifyExec(req.Cmd)
		result := e.execs[kind]

		e.mu.Lock()
		e.kinds = append(e.kinds, kind)
		if result.createStatus != 0 {
			e.mu.Unlock()
			writeEngineError(w, result.createStatus)
			return true
		}
		e.nextID++
		id := fmt.Sprintf("exec%d", e.nextID)
		e.byID[id] = execRecord{kind: kind, tty: req.Tty, cmd: req.Cmd}
		e.mu.Unlock()
		writeEngineJSON(w, http.StatusCreated, map[string]string{"Id": id})

	case r.Method == http.MethodPost && strings.HasPrefix(path, "/exec/") && strings.HasSuffix(path, "/start"):
		id := strings.TrimSuffix(strings.TrimPrefix(path, "/exec/"), "/start")
		e.mu.Lock()
		rec := e.byID[id]
		e.mu.Unlock()
		e.serveExecStart(w, rec, e.execs[rec.kind])

	case r.Method == http.MethodGet && strings.HasPrefix(path, "/exec/") && strings.HasSuffix(path, "/json"):
		id := strings.TrimSuffix(strings.TrimPrefix(path, "/exec/"), "/json")
		e.mu.Lock()
		rec := e.byID[id]
		e.mu.Unlock()
		writeEngineJSON(w, http.StatusOK, map[string]any{
			"ID":       id,
			"Running":  false,
			"ExitCode": e.execs[rec.kind].exitCode,
		})

	default:
		return false
	}
	return true
}

// serveExecStart hijacks the connection like the Engine does and writes
// the exec output: raw for a TTY, multiplexed otherwise.
func (e *reconcileEngine) serveExecStart(w http.ResponseWriter, rec execRecord, result execResult) {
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

	mediaType := "application/vnd.docker.multiplexed-stream"
	if rec.tty {
		mediaType = "application/vnd.docker.raw-stream"
	}
	fmt.Fprintf(buf, "HTTP/1.1 101 UPGRADED\r\nContent-Type: %s\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n", mediaType)

	if result.hang {
		_ = buf.Flush()
		<-e.release
		return
	}

	if rec.tty {
		buf.WriteString(result.stdout + result.stderr)
	} else {
		writeFrame(buf, 1, result.stdout)
		writeFrame(buf, 2, result.stderr)
	}
	_ = buf.Flush()
}

func writeFrame(w io.Writer, stream byte, payload string) {
	if payload == "" {
		return
	}
	header := [8]byte{stream}
	binary.BigEndian.PutUint32(header[4:], uint32(len(payload)))
	_, _ = w.Write(header[:])
	_, _ = io.WriteString(w, payload)
}

func untarCandidate(body []byte) ([]byte, error) {
	reader := tar.NewReader(bytes.NewReader(body))
	header, err := reader.Next()
	if err != nil {
		return nil, err
	}
	if header.Name != proxyCandidateName {
		return nil, fmt.Errorf("unexpected archive entry %q", header.Name)
	}
	return io.ReadAll(reader)
}

func newReconcileManager(t *testing.T, e *reconcileEngine) (*Manager, *fakeEngine) {
	t.Helper()
	engine := &fakeEngine{handle: e.handle}
	manager := newFakeEngineManager(t, engine)
	// Registered after the server's cleanup, so it runs first and no
	// hung handler outlives the test.
	t.Cleanup(func() { e.releaseOnce.Do(func() { close(e.release) }) })
	return manager, engine
}

// appSummary returns a running managed container on atlas-network with
// valid route labels.
func appSummary(id, name string, port string) container.Summary {
	return container.Summary{
		ID:    id,
		Names: []string{"/" + name},
		Labels: map[string]string{
			labelManaged:       "true",
			labelRouteHostname: name + ".localhost",
			labelRoutePort:     port,
		},
		NetworkSettings: &container.NetworkSettingsSummary{
			Networks: map[string]*network.EndpointSettings{
				atlasNetworkName: {},
			},
		},
	}
}

func testID(n int) string {
	return fmt.Sprintf("%012d%052d", n, 0)
}

func mustGenerate(t *testing.T, routes []ProxyRoute) string {
	t.Helper()
	config, err := GenerateNginxAppServers(routes)
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	return config
}

func assertNoLeak(t *testing.T, skipped []SkippedRoute, err error) {
	t.Helper()
	for _, s := range skipped {
		if strings.Contains(s.Container, secretLabelValue) || strings.Contains(s.Reason, secretLabelValue) {
			t.Errorf("skipped entry %+v leaks a label value", s)
		}
	}
	if err != nil && strings.Contains(err.Error(), secretLabelValue) {
		t.Errorf("error leaks a label value: %v", err)
	}
}

func TestSelectProxyRoutes(t *testing.T) {
	valid := appSummary(testID(1), "alpha", "8080")

	tests := []struct {
		name        string
		modify      func(*container.Summary)
		wantRoutes  int
		wantReason  string // "" means no skipped entry
		wantIgnored bool   // neither routed nor skipped
	}{
		{name: "valid route", wantRoutes: 1},
		{
			name:       "only hostname label",
			modify:     func(c *container.Summary) { delete(c.Labels, labelRoutePort) },
			wantReason: skipIncompleteLabels,
		},
		{
			name:       "only port label",
			modify:     func(c *container.Summary) { delete(c.Labels, labelRouteHostname) },
			wantReason: skipIncompleteLabels,
		},
		{
			name:       "non-numeric port",
			modify:     func(c *container.Summary) { c.Labels[labelRoutePort] = secretLabelValue },
			wantReason: skipInvalidPort,
		},
		{
			name:       "zero port",
			modify:     func(c *container.Summary) { c.Labels[labelRoutePort] = "0" },
			wantReason: skipInvalidPort,
		},
		{
			name:       "port out of range",
			modify:     func(c *container.Summary) { c.Labels[labelRoutePort] = "70000" },
			wantReason: skipInvalidPort,
		},
		{
			name: "uppercase name",
			modify: func(c *container.Summary) {
				c.Names = []string{"/Alpha"}
				c.Labels[labelRouteHostname] = "Alpha.localhost"
			},
			wantReason: skipInvalidName,
		},
		{
			name: "injection in name",
			modify: func(c *container.Summary) {
				c.Names = []string{"/a;" + secretLabelValue}
				c.Labels[labelRouteHostname] = "a;" + secretLabelValue + ".localhost"
			},
			wantReason: skipInvalidName,
		},
		{
			name:       "no name",
			modify:     func(c *container.Summary) { c.Names = nil },
			wantReason: skipInvalidName,
		},
		{
			name:       "hostname mismatch",
			modify:     func(c *container.Summary) { c.Labels[labelRouteHostname] = secretLabelValue + ".example.com" },
			wantReason: skipHostnameMismatch,
		},
		{
			name: "legacy container without route labels",
			modify: func(c *container.Summary) {
				delete(c.Labels, labelRouteHostname)
				delete(c.Labels, labelRoutePort)
			},
			wantIgnored: true,
		},
		{
			name:        "unmanaged container",
			modify:      func(c *container.Summary) { c.Labels[labelManaged] = "false" },
			wantIgnored: true,
		},
		{
			name: "not on atlas-network",
			modify: func(c *container.Summary) {
				c.NetworkSettings.Networks = map[string]*network.EndpointSettings{"bridge": {}}
			},
			wantIgnored: true,
		},
		{
			name:        "no network settings",
			modify:      func(c *container.Summary) { c.NetworkSettings = nil },
			wantIgnored: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			item := valid
			item.Labels = map[string]string{}
			for k, v := range valid.Labels {
				item.Labels[k] = v
			}
			item.NetworkSettings = &container.NetworkSettingsSummary{
				Networks: map[string]*network.EndpointSettings{atlasNetworkName: {}},
			}
			if tt.modify != nil {
				tt.modify(&item)
			}

			routes, skipped := selectProxyRoutes([]container.Summary{item}, appaddr.DefaultBaseDomain)

			if len(routes) != tt.wantRoutes {
				t.Fatalf("routes = %+v, want %d", routes, tt.wantRoutes)
			}
			switch {
			case tt.wantReason != "":
				want := []SkippedRoute{{Container: testID(1)[:12], Reason: tt.wantReason}}
				if !reflect.DeepEqual(skipped, want) {
					t.Fatalf("skipped = %+v, want %+v", skipped, want)
				}
			case len(skipped) != 0:
				t.Fatalf("skipped = %+v, want none", skipped)
			}
			assertNoLeak(t, skipped, nil)
		})
	}
}

func TestSelectProxyRoutesSkipsAllDuplicateHostnames(t *testing.T) {
	// Docker names are unique, so collisions cannot come from a real
	// list, but the selector must still never let one container win.
	items := []container.Summary{
		appSummary(testID(3), "dup", "80"),
		appSummary(testID(2), "beta", "3000"),
		appSummary(testID(1), "dup", "81"),
	}

	routes, skipped := selectProxyRoutes(items, appaddr.DefaultBaseDomain)

	wantRoutes := []ProxyRoute{{Name: "beta", Hostname: "beta.localhost", ContainerPort: 3000}}
	if !reflect.DeepEqual(routes, wantRoutes) {
		t.Fatalf("routes = %+v, want %+v", routes, wantRoutes)
	}
	wantSkipped := []SkippedRoute{
		{Container: testID(1)[:12], Reason: skipDuplicateHost},
		{Container: testID(3)[:12], Reason: skipDuplicateHost},
	}
	if !reflect.DeepEqual(skipped, wantSkipped) {
		t.Fatalf("skipped = %+v, want %+v", skipped, wantSkipped)
	}
}

func TestSelectProxyRoutesDeterministicOrder(t *testing.T) {
	bad := appSummary(testID(9), "zeta", "x")
	worse := appSummary(testID(4), "eta", "0")
	items := []container.Summary{
		appSummary(testID(5), "gamma", "80"),
		bad,
		appSummary(testID(6), "alpha", "80"),
		worse,
	}

	routes, skipped := selectProxyRoutes(items, appaddr.DefaultBaseDomain)
	reversed := []container.Summary{items[3], items[2], items[1], items[0]}
	routes2, skipped2 := selectProxyRoutes(reversed, appaddr.DefaultBaseDomain)

	if !reflect.DeepEqual(routes, routes2) || !reflect.DeepEqual(skipped, skipped2) {
		t.Fatal("selection depends on list order")
	}
	if len(routes) != 2 || routes[0].Name != "alpha" || routes[1].Name != "gamma" {
		t.Fatalf("routes not sorted by hostname: %+v", routes)
	}
	if len(skipped) != 2 || skipped[0].Container != testID(4)[:12] || skipped[1].Container != testID(9)[:12] {
		t.Fatalf("skipped not sorted by container ID: %+v", skipped)
	}
}

func TestDiscoverProxyRoutesLenient(t *testing.T) {
	e := newReconcileEngine()
	incomplete := appSummary(testID(2), "broken", "80")
	incomplete.Labels[labelRouteHostname] = secretLabelValue
	delete(incomplete.Labels, labelRoutePort)
	e.containers = []container.Summary{incomplete, appSummary(testID(1), "good", "80")}
	manager, _ := newReconcileManager(t, e)

	routes, skipped, err := manager.discoverProxyRoutes(context.Background())
	if err != nil {
		t.Fatalf("discover: %v", err)
	}
	want := []ProxyRoute{{Name: "good", Hostname: "good.localhost", ContainerPort: 80}}
	if !reflect.DeepEqual(routes, want) {
		t.Fatalf("routes = %+v, want %+v", routes, want)
	}
	if len(skipped) != 1 || skipped[0] != (SkippedRoute{Container: testID(2)[:12], Reason: skipIncompleteLabels}) {
		t.Fatalf("skipped = %+v", skipped)
	}
	assertNoLeak(t, skipped, err)

	// The exported API is lenient too.
	exported, err := manager.DiscoverProxyRoutes(context.Background())
	if err != nil || !reflect.DeepEqual(exported, want) {
		t.Fatalf("DiscoverProxyRoutes = %+v, %v", exported, err)
	}
}

func TestProxyRoutesConverged(t *testing.T) {
	desired := []byte("server {}\n")
	tests := []struct {
		name     string
		observed observedRoutes
		desired  []byte
		want     bool
	}{
		{"equal", observedRoutes{present: true, content: desired}, desired, true},
		{"different", observedRoutes{present: true, content: []byte("old")}, desired, false},
		{"crlf differs", observedRoutes{present: true, content: []byte("server {}\r\n")}, desired, false},
		{"absent with routes", observedRoutes{}, desired, false},
		{"absent with no routes", observedRoutes{}, nil, true},
		{"empty file with no routes", observedRoutes{present: true}, nil, true},
		{"empty file with routes", observedRoutes{present: true}, desired, false},
		{"oversized", observedRoutes{present: true, oversized: true}, nil, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := proxyRoutesConverged(tt.observed, tt.desired); got != tt.want {
				t.Fatalf("converged = %t, want %t", got, tt.want)
			}
		})
	}
}

func TestCappedBuffer(t *testing.T) {
	c := &cappedBuffer{limit: 5}
	for _, chunk := range []string{"abc", "def", "ghi"} {
		n, err := c.Write([]byte(chunk))
		if n != len(chunk) || err != nil {
			t.Fatalf("Write(%q) = %d, %v; must report full write", chunk, n, err)
		}
	}
	if got := c.buf.String(); got != "abcde" || !c.overflow {
		t.Fatalf("buffer = %q overflow=%t, want \"abcde\" true", got, c.overflow)
	}
}

// reconcileFixture returns an engine with one valid app and its desired
// generated configuration.
func reconcileFixture(t *testing.T) (*reconcileEngine, string) {
	t.Helper()
	e := newReconcileEngine()
	e.containers = []container.Summary{appSummary(testID(1), "alpha", "80")}
	desired := mustGenerate(t, []ProxyRoute{{Name: "alpha", Hostname: "alpha.localhost", ContainerPort: 80}})
	return e, desired
}

func TestReconcileProxyConfigConvergedDoesNotReload(t *testing.T) {
	e, desired := reconcileFixture(t)
	e.execs[execRead] = execResult{stdout: desired}
	manager, engine := newReconcileManager(t, e)

	result, err := manager.ReconcileProxyConfig(context.Background())
	if err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if result.Changed || result.Routes != 1 || len(result.Skipped) != 0 {
		t.Fatalf("result = %+v, want unchanged with 1 route", result)
	}
	if kinds := e.execKinds(); !reflect.DeepEqual(kinds, []string{execRead}) {
		t.Fatalf("exec kinds = %v, want only the read", kinds)
	}
	if staged := e.stagedContents(); len(staged) != 0 {
		t.Fatalf("staged %d candidates, want none", len(staged))
	}

	wantOrder := []string{
		"GET /containers/atlas-proxy/json",
		"GET /containers/json",
		"POST /containers/atlas-proxy/exec",
		"POST /exec/exec1/start",
		"GET /exec/exec1/json",
	}
	if got := requestOrder(engine.log()); !reflect.DeepEqual(got, wantOrder) {
		t.Fatalf("requests = %v\nwant %v", got, wantOrder)
	}

	// The read must not use a TTY: a TTY rewrites LF to CRLF and would
	// make every comparison report drift.
	rec := e.records()[0]
	if rec.tty {
		t.Fatal("read exec uses a TTY")
	}
	if !reflect.DeepEqual(rec.cmd, []string{"sh", "-c", readActiveRoutesCommand}) {
		t.Fatalf("read exec cmd = %q", rec.cmd)
	}
}

func TestReconcileProxyConfigActivatesOnDrift(t *testing.T) {
	tests := []struct {
		name string
		read execResult
	}{
		{name: "observed differs", read: execResult{stdout: "stale routes\n"}},
		{name: "observed missing", read: execResult{exitCode: routesAbsentExitCode}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e, desired := reconcileFixture(t)
			e.execs[execRead] = tt.read
			manager, engine := newReconcileManager(t, e)

			result, err := manager.ReconcileProxyConfig(context.Background())
			if err != nil {
				t.Fatalf("reconcile: %v", err)
			}
			if !result.Changed || result.Routes != 1 {
				t.Fatalf("result = %+v, want changed with 1 route", result)
			}

			// ActivateStagedProxyConfig validates before activating.
			want := []string{execRead, execValidate, execActivate}
			if kinds := e.execKinds(); !reflect.DeepEqual(kinds, want) {
				t.Fatalf("exec kinds = %v, want %v", kinds, want)
			}
			staged := e.stagedContents()
			if len(staged) != 1 || string(staged[0]) != desired {
				t.Fatalf("staged = %q, want the desired config", staged)
			}

			// Staging happens after the read and before validation.
			order := requestOrder(engine.log())
			put := indexOf(order, "PUT /containers/atlas-proxy/archive")
			if put < 0 || put < indexOf(order, "GET /exec/exec1/json") {
				t.Fatalf("stage not after read: %v", order)
			}

			for _, rec := range e.records() {
				if rec.kind == execActivate && strings.Contains(strings.Join(rec.cmd, " "), "atlas-dev-fail") {
					t.Fatal("activation script still contains the test hook")
				}
			}
		})
	}
}

func indexOf(values []string, want string) int {
	for i, v := range values {
		if v == want {
			return i
		}
	}
	return -1
}

func TestReconcileProxyConfigNoRoutesAndNoFileIsConverged(t *testing.T) {
	e := newReconcileEngine()
	e.execs[execRead] = execResult{exitCode: routesAbsentExitCode}
	manager, _ := newReconcileManager(t, e)

	result, err := manager.ReconcileProxyConfig(context.Background())
	if err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if result.Changed || result.Routes != 0 {
		t.Fatalf("result = %+v, want unchanged", result)
	}
	if kinds := e.execKinds(); !reflect.DeepEqual(kinds, []string{execRead}) {
		t.Fatalf("exec kinds = %v", kinds)
	}
}

func TestReconcileProxyConfigReportsSkipped(t *testing.T) {
	e, desired := reconcileFixture(t)
	bad := appSummary(testID(7), "bad", "80")
	delete(bad.Labels, labelRoutePort)
	bad.Labels[labelRouteHostname] = secretLabelValue
	e.containers = append(e.containers, bad)
	e.execs[execRead] = execResult{stdout: desired}
	manager, _ := newReconcileManager(t, e)

	result, err := manager.ReconcileProxyConfig(context.Background())
	if err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	want := []SkippedRoute{{Container: testID(7)[:12], Reason: skipIncompleteLabels}}
	if result.Changed || result.Routes != 1 || !reflect.DeepEqual(result.Skipped, want) {
		t.Fatalf("result = %+v, want unchanged, 1 route, skipped %+v", result, want)
	}
	assertNoLeak(t, result.Skipped, err)
}

func TestReconcileProxyConfigFailures(t *testing.T) {
	tests := []struct {
		name      string
		setup     func(*reconcileEngine)
		wantErr   string
		wantIs    error
		wantKinds []string // exec kinds that must have been requested
		noList    bool     // the container list must not be requested
	}{
		{
			name:    "proxy missing",
			setup:   func(e *reconcileEngine) { e.proxyStatus = http.StatusNotFound },
			wantErr: "does not exist",
			noList:  true,
		},
		{
			name:    "proxy inspect fails",
			setup:   func(e *reconcileEngine) { e.proxyStatus = http.StatusInternalServerError },
			wantErr: "inspect proxy",
			noList:  true,
		},
		{
			name:    "proxy not labeled",
			setup:   func(e *reconcileEngine) { e.proxyLabels = map[string]string{"other": "x"} },
			wantErr: "atlas.proxy=true",
			wantIs:  ErrUnmanaged,
			noList:  true,
		},
		{
			name:    "proxy not running",
			setup:   func(e *reconcileEngine) { e.proxyStopped = true },
			wantErr: "not running",
			wantIs:  ErrProxyNotRunning,
			noList:  true,
		},
		{
			name:    "container list fails",
			setup:   func(e *reconcileEngine) { e.listStatus = http.StatusInternalServerError },
			wantErr: "list containers for proxy",
		},
		{
			name: "read exec cannot be created",
			setup: func(e *reconcileEngine) {
				e.execs[execRead] = execResult{createStatus: http.StatusConflict}
			},
			wantErr:   "read active proxy routes",
			wantKinds: []string{execRead},
		},
		{
			name: "read exits non-zero",
			setup: func(e *reconcileEngine) {
				e.execs[execRead] = execResult{exitCode: 1, stderr: "cat: read error: I/O error\n"}
			},
			wantErr:   "exit 1",
			wantKinds: []string{execRead},
		},
		{
			name: "staging fails",
			setup: func(e *reconcileEngine) {
				e.execs[execRead] = execResult{exitCode: routesAbsentExitCode}
				e.copyStatus = http.StatusInternalServerError
			},
			wantErr:   "stage proxy configuration",
			wantKinds: []string{execRead},
		},
		{
			name: "validation fails",
			setup: func(e *reconcileEngine) {
				e.execs[execRead] = execResult{stdout: "old"}
				e.execs[execValidate] = execResult{exitCode: 1, stdout: "nginx: [emerg] bad"}
			},
			wantErr:   "preflight validation",
			wantKinds: []string{execRead, execValidate},
		},
		{
			name: "activation fails",
			setup: func(e *reconcileEngine) {
				e.execs[execRead] = execResult{stdout: "old"}
				e.execs[execActivate] = execResult{exitCode: 1, stdout: "Activation failed. Restoring previous routes."}
			},
			wantErr:   "reconcile proxy configuration",
			wantKinds: []string{execRead, execValidate, execActivate},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e, _ := reconcileFixture(t)
			tt.setup(e)
			manager, engine := newReconcileManager(t, e)

			result, err := manager.ReconcileProxyConfig(context.Background())
			if err == nil {
				t.Fatal("expected an error")
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("error = %q, want substring %q", err, tt.wantErr)
			}
			if tt.wantIs != nil && !errors.Is(err, tt.wantIs) {
				t.Fatalf("error = %v, want errors.Is %v", err, tt.wantIs)
			}
			if result.Changed {
				t.Fatal("Changed = true on error")
			}
			if kinds := e.execKinds(); !reflect.DeepEqual(kinds, tt.wantKinds) {
				t.Fatalf("exec kinds = %v, want %v", kinds, tt.wantKinds)
			}
			order := requestOrder(engine.log())
			if tt.noList && indexOf(order, "GET /containers/json") >= 0 {
				t.Fatalf("container list requested after proxy check failed: %v", order)
			}
			assertNoLeak(t, result.Skipped, err)
		})
	}
}

func TestSyncProxyConfigAlwaysActivates(t *testing.T) {
	e, desired := reconcileFixture(t)
	manager, _ := newReconcileManager(t, e)

	if _, err := manager.SyncProxyConfig(context.Background()); err != nil {
		t.Fatalf("sync: %v", err)
	}
	if kinds := e.execKinds(); !reflect.DeepEqual(kinds, []string{execValidate, execActivate}) {
		t.Fatalf("exec kinds = %v, want validate+activate without a read", kinds)
	}
	if staged := e.stagedContents(); len(staged) != 1 || string(staged[0]) != desired {
		t.Fatalf("staged = %q", staged)
	}
}

// TestReconcileProxyConfigHungExecHonorsDeadline is the P2-1
// regression test: the Docker client does not bind a hijacked exec
// stream to ctx, so a stuck nginx -t or reload used to block the
// caller (and the controller's single sync slot) forever.
func TestReconcileProxyConfigHungExecHonorsDeadline(t *testing.T) {
	for _, kind := range []string{execRead, execValidate, execActivate} {
		t.Run(kind, func(t *testing.T) {
			e, _ := reconcileFixture(t)
			e.execs[execRead] = execResult{stdout: "stale routes\n"}
			e.execs[kind] = execResult{hang: true}
			manager, _ := newReconcileManager(t, e)

			ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
			defer cancel()

			type outcome struct {
				result ProxyReconcileResult
				err    error
			}
			done := make(chan outcome, 1)
			go func() {
				result, err := manager.ReconcileProxyConfig(ctx)
				done <- outcome{result, err}
			}()

			select {
			case got := <-done:
				if !errors.Is(got.err, context.DeadlineExceeded) {
					t.Fatalf("error = %v, want errors.Is context.DeadlineExceeded", got.err)
				}
				if got.result.Changed {
					t.Fatal("Changed = true after a timed-out exec")
				}
			case <-time.After(5 * time.Second):
				t.Fatalf("ReconcileProxyConfig still blocked 5s after a 200ms deadline (hung %s exec)", kind)
			}
		})
	}
}

func TestExecProxyReadStdoutOverflow(t *testing.T) {
	e := newReconcileEngine()
	e.execs[execRead] = execResult{stdout: "0123456789", stderr: "warn"}
	manager, _ := newReconcileManager(t, e)

	out, err := manager.execProxyRead(context.Background(), readActiveRoutesCommand, 4)
	if err != nil {
		t.Fatalf("execProxyRead: %v", err)
	}
	if string(out.stdout) != "0123" || !out.stdoutOverflow {
		t.Fatalf("stdout = %q overflow=%t, want \"0123\" true", out.stdout, out.stdoutOverflow)
	}
	if out.stderr != "warn" || out.exitCode != 0 {
		t.Fatalf("stderr = %q exit=%d, want \"warn\" 0", out.stderr, out.exitCode)
	}
}
