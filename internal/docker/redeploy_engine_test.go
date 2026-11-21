package docker

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
)

// redeployEngine is a stateful fake of the Engine container endpoints
// used by redeploy (ADR-0009), plugged into fakeEngine.handle. Like
// Docker it resolves a reference by exact ID, then exact name, then
// unique ID prefix; enforces name uniqueness on create and rename (409);
// refuses to remove a running container without force (409); and
// refuses to start a container whose host port another running
// container holds (500). It records I1 violations (two running
// containers of one app). Safe for concurrent use.
type redeployEngine struct {
	t *testing.T

	mu         sync.Mutex
	containers map[string]*rdContainer // by ID
	nextID     int

	// fail injects a status: "op" fails every call of op, "op#n" only
	// the n-th (1-based). Ops: inspect, list, create, start, stop,
	// rename, remove.
	fail  map[string]int
	calls map[string]int

	// crashAfter > 0 simulates a controller crash (or lost daemon) after
	// that many successful mutations: every later request fails with
	// 500 until uncrash is called.
	crashAfter int
	mutations  int
	crashed    bool

	// afterStart, when set, is called (under mu) after a successful
	// start, for example to make the candidate exit.
	afterStart func(c *rdContainer)

	// lateStop makes every stop fail with 500 (as a canceled or timed
	// out request would) while the daemon keeps stopping: the container
	// stays running and exits on its lateStopAfter-th later inspect, or
	// when settleStops is called.
	lateStop      bool
	lateStopAfter int
	// onStop, when set, is called (under mu) before a stop is applied.
	onStop func()

	violations []string
}

type rdContainer struct {
	// stopping counts down the inspects until a late stop completes;
	// 0 means no stop is in flight.
	stopping int

	ID        string
	Name      string // without the leading slash
	Image     string
	Labels    map[string]string
	State     container.ContainerState
	HostPort  string
	Mounts    []string // HostConfig.Mounts targets (named volumes)
	Anonymous []string // image-declared volume destinations
}

var fullContainerID = regexp.MustCompile(`^[0-9a-f]{64}$`)

func newRedeployEngine(t *testing.T) *redeployEngine {
	return &redeployEngine{
		t:          t,
		containers: make(map[string]*rdContainer),
		fail:       make(map[string]int),
		calls:      make(map[string]int),
	}
}

func (e *redeployEngine) newID() string {
	e.nextID++
	// Every ID starts with "abc", so the reference "abc" resolves by
	// ID prefix when exactly one container exists.
	return fmt.Sprintf("abc%061x", e.nextID)
}

// add stores c (assigning an ID when empty) and returns its ID.
func (e *redeployEngine) add(c rdContainer) string {
	e.mu.Lock()
	defer e.mu.Unlock()
	if c.ID == "" {
		c.ID = e.newID()
	}
	stored := c
	e.containers[c.ID] = &stored
	return c.ID
}

// settleStops completes every late stop still in flight.
func (e *redeployEngine) settleStops() {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, c := range e.containers {
		if c.stopping > 0 {
			c.stopping = 0
			c.State = container.StateExited
		}
	}
}

func (e *redeployEngine) uncrash() {
	e.mu.Lock()
	e.crashed = false
	e.crashAfter = 0
	e.mu.Unlock()
}

// snapshot returns a copy of every container, sorted by name.
func (e *redeployEngine) snapshot() []rdContainer {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]rdContainer, 0, len(e.containers))
	for _, c := range e.containers {
		out = append(out, *c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (e *redeployEngine) byName(name string) (rdContainer, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, c := range e.containers {
		if c.Name == name {
			return *c, true
		}
	}
	return rdContainer{}, false
}

func (e *redeployEngine) violationLog() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.violations...)
}

// resolve finds ref like Docker: exact ID, exact name, unique ID prefix.
func (e *redeployEngine) resolve(ref string) *rdContainer {
	if c, ok := e.containers[ref]; ok {
		return c
	}
	for _, c := range e.containers {
		if c.Name == ref {
			return c
		}
	}
	var match *rdContainer
	for _, c := range e.containers {
		if strings.HasPrefix(c.ID, ref) {
			if match != nil {
				return nil
			}
			match = c
		}
	}
	return match
}

func (e *redeployEngine) nameTaken(name, exceptID string) bool {
	for _, c := range e.containers {
		if c.Name == name && c.ID != exceptID {
			return true
		}
	}
	return false
}

// injected counts a call of op and returns the injected status, if any.
func (e *redeployEngine) injected(op string) int {
	e.calls[op]++
	if status := e.fail[op+"#"+strconv.Itoa(e.calls[op])]; status != 0 {
		return status
	}
	return e.fail[op]
}

// mutated counts a successful mutation and arms the crash.
func (e *redeployEngine) mutated() {
	e.mutations++
	if e.crashAfter > 0 && e.mutations >= e.crashAfter {
		e.crashed = true
	}
}

func appOf(c *rdContainer) string {
	if app := c.Labels[labelApp]; app != "" {
		return app
	}
	return strings.TrimSuffix(c.Name, previousSuffix)
}

func (e *redeployEngine) checkSingleRunning(started *rdContainer) {
	app := appOf(started)
	running := 0
	for _, c := range e.containers {
		if c.State == container.StateRunning && appOf(c) == app {
			running++
		}
	}
	if running > 1 {
		e.violations = append(e.violations, fmt.Sprintf("I1: %d running containers of %s", running, app))
	}
}

func (e *redeployEngine) inspectBody(c *rdContainer) container.InspectResponse {
	mounts := make([]mount.Mount, 0, len(c.Mounts))
	points := make([]container.MountPoint, 0, len(c.Mounts)+len(c.Anonymous))
	for _, target := range c.Mounts {
		mounts = append(mounts, mount.Mount{Type: mount.TypeVolume, Source: "vol" + target, Target: target})
		points = append(points, container.MountPoint{Type: mount.TypeVolume, Name: "vol" + target, Destination: target})
	}
	for _, target := range c.Anonymous {
		points = append(points, container.MountPoint{Type: mount.TypeVolume, Name: strings.Repeat("e", 64), Destination: target})
	}
	return container.InspectResponse{
		ID:   c.ID,
		Name: "/" + c.Name,
		Config: &container.Config{
			Image:  c.Image,
			Labels: c.Labels,
		},
		State: &container.State{
			Status:     c.State,
			Running:    c.State == container.StateRunning || c.State == container.StateRestarting,
			Restarting: c.State == container.StateRestarting,
		},
		HostConfig: &container.HostConfig{Mounts: mounts},
		Mounts:     points,
	}
}

func (e *redeployEngine) handle(w http.ResponseWriter, r *http.Request, path string, body []byte) bool {
	e.mu.Lock()
	defer e.mu.Unlock()

	if e.crashed {
		writeEngineError(w, http.StatusInternalServerError)
		return true
	}

	if r.Method == http.MethodGet && path == "/containers/json" {
		if status := e.injected("list"); status != 0 {
			writeEngineError(w, status)
			return true
		}
		items := make([]container.Summary, 0, len(e.containers))
		for _, c := range e.containers {
			items = append(items, container.Summary{
				ID:     c.ID,
				Names:  []string{"/" + c.Name},
				Image:  c.Image,
				Labels: c.Labels,
				State:  c.State,
			})
		}
		writeEngineJSON(w, http.StatusOK, items)
		return true
	}

	if r.Method == http.MethodPost && path == "/containers/create" {
		e.serveCreate(w, r, body)
		return true
	}

	if !strings.HasPrefix(path, "/containers/") {
		return false
	}
	rest := strings.TrimPrefix(path, "/containers/")
	ref, op, _ := strings.Cut(rest, "/")

	switch {
	case r.Method == http.MethodGet && op == "json":
		if status := e.injected("inspect"); status != 0 {
			writeEngineError(w, status)
			return true
		}
		c := e.resolve(ref)
		if c == nil {
			writeEngineError(w, http.StatusNotFound)
			return true
		}
		if c.stopping > 0 {
			c.stopping--
			if c.stopping == 0 {
				c.State = container.StateExited
			}
		}
		writeEngineJSON(w, http.StatusOK, e.inspectBody(c))

	case r.Method == http.MethodPost && op == "start":
		e.serveStart(w, ref)

	case r.Method == http.MethodPost && op == "restart":
		if status := e.injected("restart"); status != 0 {
			writeEngineError(w, status)
			return true
		}
		c := e.resolve(ref)
		if c == nil {
			writeEngineError(w, http.StatusNotFound)
			return true
		}
		c.State = container.StateRunning
		e.checkSingleRunning(c)
		e.mutated()
		w.WriteHeader(http.StatusNoContent)

	case r.Method == http.MethodPost && op == "stop":
		if status := e.injected("stop"); status != 0 {
			writeEngineError(w, status)
			return true
		}
		c := e.resolve(ref)
		if e.onStop != nil {
			e.onStop()
		}
		switch {
		case c != nil && e.lateStop && c.State == container.StateRunning:
			c.stopping = max(e.lateStopAfter, 1)
			writeEngineError(w, http.StatusInternalServerError)
		case c == nil:
			writeEngineError(w, http.StatusNotFound)
		case c.State != container.StateRunning && c.State != container.StateRestarting:
			w.WriteHeader(http.StatusNotModified)
		default:
			c.State = container.StateExited
			e.mutated()
			w.WriteHeader(http.StatusNoContent)
		}

	case r.Method == http.MethodPost && op == "rename":
		if status := e.injected("rename"); status != 0 {
			writeEngineError(w, status)
			return true
		}
		c := e.resolve(ref)
		name := strings.TrimPrefix(r.URL.Query().Get("name"), "/")
		switch {
		case c == nil:
			writeEngineError(w, http.StatusNotFound)
		case e.nameTaken(name, c.ID):
			writeEngineError(w, http.StatusConflict)
		default:
			c.Name = name
			e.mutated()
			w.WriteHeader(http.StatusNoContent)
		}

	case r.Method == http.MethodDelete && op == "":
		if status := e.injected("remove"); status != 0 {
			writeEngineError(w, status)
			return true
		}
		c := e.resolve(ref)
		force, _ := strconv.ParseBool(r.URL.Query().Get("force"))
		switch {
		case c == nil:
			writeEngineError(w, http.StatusNotFound)
		case c.State == container.StateRunning && !force:
			writeEngineError(w, http.StatusConflict)
		default:
			delete(e.containers, c.ID)
			e.mutated()
			w.WriteHeader(http.StatusNoContent)
		}

	default:
		e.t.Errorf("redeploy engine: unexpected request %s %s", r.Method, path)
		writeEngineError(w, http.StatusNotImplemented)
	}
	return true
}

func (e *redeployEngine) serveStart(w http.ResponseWriter, ref string) {
	if status := e.injected("start"); status != 0 {
		writeEngineError(w, status)
		return
	}
	c := e.resolve(ref)
	if c == nil {
		writeEngineError(w, http.StatusNotFound)
		return
	}
	if c.State == container.StateRunning {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	for _, other := range e.containers {
		if other.ID != c.ID && other.State == container.StateRunning &&
			c.HostPort != "" && other.HostPort == c.HostPort {
			writeEngineJSON(w, http.StatusInternalServerError, map[string]string{
				"message": "port is already allocated",
			})
			return
		}
	}
	c.State = container.StateRunning
	e.checkSingleRunning(c)
	if e.afterStart != nil {
		e.afterStart(c)
	}
	e.mutated()
	w.WriteHeader(http.StatusNoContent)
}

func (e *redeployEngine) serveCreate(w http.ResponseWriter, r *http.Request, body []byte) {
	if status := e.injected("create"); status != 0 {
		writeEngineError(w, status)
		return
	}

	var req struct {
		Image      string
		Labels     map[string]string
		HostConfig struct {
			PortBindings map[string][]struct{ HostPort string }
			Mounts       []struct{ Target string }
		}
	}
	if err := json.Unmarshal(body, &req); err != nil {
		e.t.Errorf("decode container create body: %v", err)
	}

	name := r.URL.Query().Get("name")
	if e.nameTaken(name, "") {
		writeEngineError(w, http.StatusConflict)
		return
	}

	c := &rdContainer{
		ID:     e.newID(),
		Name:   name,
		Image:  req.Image,
		Labels: req.Labels,
		State:  container.StateCreated,
	}
	for _, bindings := range req.HostConfig.PortBindings {
		for _, b := range bindings {
			c.HostPort = b.HostPort
		}
	}
	for _, m := range req.HostConfig.Mounts {
		c.Mounts = append(c.Mounts, m.Target)
	}
	e.containers[c.ID] = c
	e.mutated()
	writeEngineJSON(w, http.StatusCreated, map[string]any{"Id": c.ID, "Warnings": []string{}})
}

// assertRedeployInvariants checks I1-I5 on the request log and engine:
// no volume removal, no v=1, every container mutation by full ID, the
// previous container removed only when committed, and no I1 violation.
func assertRedeployInvariants(t *testing.T, engine *fakeEngine, re *redeployEngine, previousID string, committed bool) {
	t.Helper()

	for _, req := range engine.log() {
		if strings.HasPrefix(req.Path, "/volumes") && req.Method == http.MethodDelete {
			t.Errorf("I2: volume removed: %s", req)
		}
		if !strings.HasPrefix(req.Path, "/containers/") || req.Path == "/containers/create" || req.Path == "/containers/json" {
			continue
		}
		ref, op, _ := strings.Cut(strings.TrimPrefix(req.Path, "/containers/"), "/")
		mutation := req.Method == http.MethodDelete || (req.Method == http.MethodPost && op != "")
		if !mutation {
			continue
		}
		if !fullContainerID.MatchString(ref) {
			t.Errorf("I4: mutation by reference %q: %s", ref, req)
		}
		if req.Method == http.MethodDelete {
			if req.Query.Get("v") != "" {
				t.Errorf("I2: container DELETE with v=%q: %s", req.Query.Get("v"), req)
			}
			if ref == previousID && !committed {
				t.Errorf("I5: previous container removed without a commit: %s", req)
			}
		}
	}

	for _, v := range re.violationLog() {
		t.Errorf("%s", v)
	}
}
