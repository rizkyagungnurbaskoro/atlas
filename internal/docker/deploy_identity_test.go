package docker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/containerd/errdefs"
)

// Deployment identity tests (M7) run DeployFromSpecWithProgress against
// the fake Engine API from deploy_cleanup_test.go, backed by a stateful
// container and network store. They never touch a real daemon. Label
// keys are spelled out literally: they are a persisted contract.

var deployIDPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

// createMode selects what the fake daemon does on POST /containers/create.
type createMode int

const (
	createNormal    createMode = iota // store the container from the request, 201
	createForeign                     // someone else created the name (other nonce)
	createUnmanaged                   // stored container lacks atlas.managed
	createNothing                     // daemon created nothing
	createConflict                    // name taken by a foreign container, 409
)

type storedContainer struct {
	ID     string
	Name   string
	Labels map[string]string
}

// identityEngine is a stateful fake of the container and network
// endpoints, plugged into fakeEngine.handle. Safe for concurrent use.
type identityEngine struct {
	t *testing.T

	createMode createMode
	// createStatus, when non-zero, is the create response after the
	// container (per createMode) was stored.
	createStatus int
	// cancelOnCreate, when set, is called after the create is stored;
	// the handler then holds the response until the client gives up.
	cancelOnCreate context.CancelFunc
	// cleanupInspectStatus, when non-zero, fails every container inspect
	// made after a create request (the post-failure ownership check).
	cleanupInspectStatus int
	// removeStatus, when non-zero, fails every container DELETE. A 404
	// models a container removed concurrently: it is dropped from the
	// store before answering.
	removeStatus int

	networkExists bool
	networkDriver string
	// networkCreateStatus, when non-zero, fails every network create.
	networkCreateStatus int
	// conflictDriver, when set, makes the first network create return
	// 409 after a concurrent creator stored a network with this driver.
	conflictDriver string
	// networkBarrierN > 0 holds the first N network inspects until all
	// arrived; each answers with the state seen on arrival.
	networkBarrierN int

	mu              sync.Mutex
	containers      map[string]storedContainer // by name
	nextID          int
	starts          []string
	createLabels    []map[string]string
	networkCreated  int // successful creates
	networkInspects int
	barrier         chan struct{}
}

func newIdentityEngine(t *testing.T) *identityEngine {
	return &identityEngine{
		t:             t,
		networkExists: true,
		networkDriver: "bridge",
		containers:    make(map[string]storedContainer),
		barrier:       make(chan struct{}),
	}
}

func (e *identityEngine) newID() string {
	e.nextID++
	return fmt.Sprintf("%064x", 0xc0de0000+e.nextID)
}

func (e *identityEngine) byIDOrName(ref string) (storedContainer, bool) {
	if c, ok := e.containers[ref]; ok {
		return c, true
	}
	for _, c := range e.containers {
		if c.ID == ref {
			return c, true
		}
	}
	return storedContainer{}, false
}

func (e *identityEngine) stored(name string) (storedContainer, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	c, ok := e.containers[name]
	return c, ok
}

func (e *identityEngine) handle(w http.ResponseWriter, r *http.Request, path string, body []byte) bool {
	switch {
	case r.Method == http.MethodPost && path == "/containers/create":
		e.serveCreate(w, r, body)

	case r.Method == http.MethodGet &&
		strings.HasPrefix(path, "/containers/") && strings.HasSuffix(path, "/json"):
		ref := strings.TrimSuffix(strings.TrimPrefix(path, "/containers/"), "/json")
		e.mu.Lock()
		c, ok := e.byIDOrName(ref)
		afterCreate := len(e.createLabels) > 0
		e.mu.Unlock()
		if afterCreate && e.cleanupInspectStatus != 0 {
			writeEngineError(w, e.cleanupInspectStatus)
			return true
		}
		if !ok {
			writeEngineError(w, http.StatusNotFound)
			return true
		}
		writeEngineJSON(w, http.StatusOK, map[string]any{
			"Id":     c.ID,
			"Name":   "/" + c.Name,
			"Config": map[string]any{"Labels": c.Labels},
			"State":  map[string]any{"Status": "created"},
		})

	case r.Method == http.MethodPost &&
		strings.HasPrefix(path, "/containers/") && strings.HasSuffix(path, "/start"):
		id := strings.TrimSuffix(strings.TrimPrefix(path, "/containers/"), "/start")
		e.mu.Lock()
		defer e.mu.Unlock()
		if _, ok := e.byIDOrName(id); !ok {
			writeEngineError(w, http.StatusNotFound)
			return true
		}
		e.starts = append(e.starts, id)
		w.WriteHeader(http.StatusNoContent)

	case r.Method == http.MethodDelete && strings.HasPrefix(path, "/containers/"):
		id := strings.TrimPrefix(path, "/containers/")
		e.mu.Lock()
		defer e.mu.Unlock()
		c, ok := e.byIDOrName(id)
		if !ok {
			writeEngineError(w, http.StatusNotFound)
			return true
		}
		switch e.removeStatus {
		case 0:
			delete(e.containers, c.Name)
			w.WriteHeader(http.StatusNoContent)
		case http.StatusNotFound:
			delete(e.containers, c.Name)
			writeEngineError(w, http.StatusNotFound)
		default:
			writeEngineError(w, e.removeStatus)
		}

	case r.Method == http.MethodGet && path == "/networks/"+atlasNetworkName:
		e.mu.Lock()
		exists, driver := e.networkExists, e.networkDriver
		e.networkInspects++
		n := e.networkInspects
		if e.networkBarrierN > 0 && n == e.networkBarrierN {
			close(e.barrier)
		}
		e.mu.Unlock()

		if e.networkBarrierN > 0 && n <= e.networkBarrierN {
			select {
			case <-e.barrier:
			case <-time.After(5 * time.Second):
				e.t.Errorf("network inspect barrier: only %d of %d inspects arrived", n, e.networkBarrierN)
			}
		}
		if !exists {
			writeEngineError(w, http.StatusNotFound)
			return true
		}
		writeEngineJSON(w, http.StatusOK, map[string]string{"Name": atlasNetworkName, "Driver": driver})

	case r.Method == http.MethodPost && path == "/networks/create":
		e.mu.Lock()
		defer e.mu.Unlock()
		switch {
		case e.networkCreateStatus != 0:
			writeEngineError(w, e.networkCreateStatus)
		case e.conflictDriver != "":
			e.networkExists, e.networkDriver = true, e.conflictDriver
			e.conflictDriver = ""
			writeEngineError(w, http.StatusConflict)
		case e.networkExists:
			writeEngineError(w, http.StatusConflict)
		default:
			e.networkExists, e.networkDriver = true, "bridge"
			e.networkCreated++
			writeEngineJSON(w, http.StatusCreated, map[string]string{"Id": "net1"})
		}

	default:
		return false
	}
	return true
}

func (e *identityEngine) serveCreate(w http.ResponseWriter, r *http.Request, body []byte) {
	var req struct {
		Labels map[string]string
	}
	if err := json.Unmarshal(body, &req); err != nil {
		e.t.Errorf("decode container create body: %v", err)
	}
	name := r.URL.Query().Get("name")

	e.mu.Lock()
	e.createLabels = append(e.createLabels, req.Labels)
	if _, taken := e.containers[name]; taken {
		e.mu.Unlock()
		writeEngineError(w, http.StatusConflict)
		return
	}

	id := e.newID()
	status := http.StatusCreated
	foreignLabels := map[string]string{
		"atlas.managed":   "true",
		"atlas.app":       name,
		"atlas.deploy.id": strings.Repeat("f", 32),
	}
	switch e.createMode {
	case createNormal:
		e.containers[name] = storedContainer{ID: id, Name: name, Labels: req.Labels}
	case createForeign:
		e.containers[name] = storedContainer{ID: id, Name: name, Labels: foreignLabels}
	case createUnmanaged:
		labels := make(map[string]string, len(req.Labels))
		for k, v := range req.Labels {
			if k != "atlas.managed" {
				labels[k] = v
			}
		}
		e.containers[name] = storedContainer{ID: id, Name: name, Labels: labels}
	case createNothing:
		status = http.StatusInternalServerError
	case createConflict:
		e.containers[name] = storedContainer{ID: id, Name: name, Labels: foreignLabels}
		status = http.StatusConflict
	}
	if e.createStatus != 0 {
		status = e.createStatus
	}
	e.mu.Unlock()

	if e.cancelOnCreate != nil {
		// The daemon is still "working" when the deploy is canceled;
		// answer only after the client has given up on the request.
		e.cancelOnCreate()
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
			e.t.Errorf("create handler: client did not abandon the request")
		}
		writeEngineError(w, http.StatusInternalServerError)
		return
	}

	if status != http.StatusCreated {
		writeEngineError(w, status)
		return
	}
	writeEngineJSON(w, status, map[string]any{"Id": id, "Warnings": []string{}})
}

func requestOrder(requests []engineRequest) []string {
	order := make([]string, 0, len(requests))
	for _, req := range requests {
		order = append(order, req.String())
	}
	return order
}

// deleteTargets returns the paths of every DELETE, failing on any
// removal that is not forced.
func deleteTargets(t *testing.T, requests []engineRequest) []string {
	t.Helper()
	var targets []string
	for _, req := range requests {
		if req.Method != http.MethodDelete {
			continue
		}
		targets = append(targets, req.Path)
		if force, err := strconv.ParseBool(req.Query.Get("force")); err != nil || !force {
			t.Errorf("DELETE %s force = %q, want true", req.Path, req.Query.Get("force"))
		}
	}
	return targets
}

func TestNewDeployIDFormat(t *testing.T) {
	seen := make(map[string]bool)
	for range 100 {
		id, err := newDeployID()
		if err != nil {
			t.Fatalf("newDeployID: %v", err)
		}
		if !deployIDPattern.MatchString(id) {
			t.Fatalf("deploy id %q, want 32 lowercase hex characters", id)
		}
		if seen[id] {
			t.Fatalf("deploy id %q repeated", id)
		}
		seen[id] = true
	}
}

// TestDeployCreateBodyHasIdentityLabels asserts the full schema v1 label
// set on each create body and that every deploy gets its own nonce.
func TestDeployCreateBodyHasIdentityLabels(t *testing.T) {
	names := []string{"ident-a", "ident-b"}

	store := newIdentityEngine(t)
	engine := &fakeEngine{handle: store.handle}
	m := newFakeEngineManager(t, engine)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	for _, name := range names {
		spec := cleanupTestSpec()
		spec.Name = name
		spec.ContainerPort = 8080
		if _, err := m.DeployFromSpecWithProgress(ctx, spec, nil); err != nil {
			t.Fatalf("deploy %s: %v", name, err)
		}
	}

	store.mu.Lock()
	bodies := append([]map[string]string(nil), store.createLabels...)
	store.mu.Unlock()
	if len(bodies) != len(names) {
		t.Fatalf("container creates = %d, want %d", len(bodies), len(names))
	}

	ids := make([]string, len(names))
	for i, labels := range bodies {
		name := names[i]
		id := labels["atlas.deploy.id"]
		if !deployIDPattern.MatchString(id) {
			t.Errorf("%s atlas.deploy.id = %q, want 32 lowercase hex characters", name, id)
		}
		want := map[string]string{
			"atlas.managed":        "true",
			"atlas.route.hostname": name + ".localhost",
			"atlas.route.port":     "8080",
			"atlas.schema":         "1",
			"atlas.app":            name,
			"atlas.deploy.id":      id,
		}
		if !reflect.DeepEqual(labels, want) {
			t.Errorf("%s create labels:\n got %v\nwant %v", name, labels, want)
		}
		ids[i] = id
	}
	if ids[0] == ids[1] {
		t.Errorf("both deploys used deploy id %q, want distinct nonces", ids[0])
	}
}

func TestDeployCreateFailureCleanup(t *testing.T) {
	const name = "cleanup-demo"
	inspectByName := "GET /containers/" + name + "/json"
	beforeCreate := []string{reqContainerInspect, reqPreviousInspect, reqImageInspect, reqNetworkInspect, reqContainerCreate}

	tests := []struct {
		name                 string
		mode                 createMode
		createStatus         int
		cleanupInspectStatus int
		removeStatus         int
		cancel               bool // cancel the deploy while create is in flight

		wantErr     string
		wantErrIs   error
		wantCleanup bool // ownership inspect by name after create
		wantRemoved bool // the stored container was force-removed by ID
		// wantDeleteTry: exactly one forced DELETE of the stored ID was
		// attempted but did not succeed.
		wantDeleteTry bool
		// wantCleanupFailed: the error reports a cleanup failure, which
		// must stay %v-formatted (not reachable via errors.Is/errdefs).
		wantCleanupFailed bool
		wantRemains       bool // a container named name still exists afterwards
	}{
		{
			name:        "canceled create with matching nonce is removed by inspected id",
			mode:        createNormal,
			cancel:      true,
			wantErr:     "orphaned container",
			wantErrIs:   context.Canceled,
			wantCleanup: true,
			wantRemoved: true,
		},
		{
			name:        "canceled create with different nonce is left alone",
			mode:        createForeign,
			cancel:      true,
			wantErrIs:   context.Canceled,
			wantCleanup: true,
			wantRemains: true,
		},
		{
			name:        "canceled create the daemon never made removes nothing",
			mode:        createNothing,
			cancel:      true,
			wantErrIs:   context.Canceled,
			wantCleanup: true,
		},
		{
			name:        "canceled create of container without atlas.managed is left alone",
			mode:        createUnmanaged,
			cancel:      true,
			wantErrIs:   context.Canceled,
			wantCleanup: true,
			wantRemains: true,
		},
		{
			name:         "server error after daemon created our container removes it",
			mode:         createNormal,
			createStatus: http.StatusInternalServerError,
			wantErr:      "orphaned container",
			wantCleanup:  true,
			wantRemoved:  true,
		},
		{
			name:                 "canceled create with failing cleanup inspect reports it unwrapped",
			mode:                 createNormal,
			cancel:               true,
			cleanupInspectStatus: http.StatusInternalServerError,
			wantErrIs:            context.Canceled,
			wantCleanup:          true,
			wantCleanupFailed:    true,
			wantRemains:          true,
		},
		{
			name:              "canceled create whose forced remove fails reports it unwrapped",
			mode:              createNormal,
			cancel:            true,
			removeStatus:      http.StatusInternalServerError,
			wantErrIs:         context.Canceled,
			wantCleanup:       true,
			wantDeleteTry:     true,
			wantCleanupFailed: true,
			wantRemains:       true,
		},
		{
			name:          "server error whose forced remove fails reports it unwrapped",
			mode:          createNormal,
			createStatus:  http.StatusInternalServerError,
			removeStatus:  http.StatusInternalServerError,
			wantErr:       "create container: Error response from daemon",
			wantCleanup:   true,
			wantDeleteTry: true,
			// The create error is itself a 500: it must stay reachable
			// via errdefs.IsInternal.
			wantCleanupFailed: true,
			wantRemains:       true,
		},
		{
			name:          "canceled create whose container vanished before remove is not a cleanup failure",
			mode:          createNormal,
			cancel:        true,
			removeStatus:  http.StatusNotFound,
			wantErrIs:     context.Canceled,
			wantCleanup:   true,
			wantDeleteTry: true,
		},
		{
			name:        "create conflict maps to ErrConflict without cleanup",
			mode:        createConflict,
			wantErr:     "application cleanup-demo already exists",
			wantErrIs:   ErrConflict,
			wantRemains: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := newIdentityEngine(t)
			store.createMode = tt.mode
			store.createStatus = tt.createStatus
			store.cleanupInspectStatus = tt.cleanupInspectStatus
			store.removeStatus = tt.removeStatus
			engine := &fakeEngine{handle: store.handle}
			m := newFakeEngineManager(t, engine)

			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if tt.cancel {
				store.cancelOnCreate = cancel
			}

			id, err := m.DeployFromSpecWithProgress(ctx, cleanupTestSpec(), nil)
			if err == nil {
				t.Fatalf("deploy succeeded with id %q, want error", id)
			}
			t.Logf("deploy error: %v", err)
			if id != "" {
				t.Errorf("deploy id = %q, want empty", id)
			}
			if !strings.Contains(err.Error(), "create container") && !errors.Is(err, ErrConflict) {
				t.Errorf("deploy error = %q, want create container error", err)
			}
			if tt.wantErr != "" && !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("deploy error = %q, want substring %q", err, tt.wantErr)
			}
			if tt.wantErrIs != nil && !errors.Is(err, tt.wantErrIs) {
				t.Errorf("errors.Is(%v, %v) = false, want true", err, tt.wantErrIs)
			}
			if !tt.wantRemoved && strings.Contains(err.Error(), "removed") {
				t.Errorf("deploy error = %q claims a removal that must not happen", err)
			}
			if got := strings.Contains(err.Error(), "cleanup check failed"); got != tt.wantCleanupFailed {
				t.Errorf("deploy error = %q, reports cleanup failure = %v, want %v", err, got, tt.wantCleanupFailed)
			}
			if tt.wantCleanupFailed {
				// The cleanup error is context only; it must not change
				// how callers classify the deploy error.
				if errors.Is(err, ErrNotFound) {
					t.Errorf("errors.Is(%v, ErrNotFound) = true, want false", err)
				}
				if tt.createStatus == 0 && errdefs.IsInternal(err) {
					t.Errorf("errdefs.IsInternal(%v) = true; cleanup error must not be wrapped", err)
				}
				if tt.createStatus == http.StatusInternalServerError && !errdefs.IsInternal(err) {
					t.Errorf("errdefs.IsInternal(%v) = false; original create error must stay wrapped", err)
				}
			}

			requests := engine.log()
			wantOrder := append([]string(nil), beforeCreate...)
			if tt.wantCleanup {
				wantOrder = append(wantOrder, inspectByName)
			}

			// The ID of whatever the daemon stored, before any removal.
			store.mu.Lock()
			createdID := fmt.Sprintf("%064x", 0xc0de0000+store.nextID)
			store.mu.Unlock()
			if tt.wantRemoved || tt.wantDeleteTry {
				wantOrder = append(wantOrder, "DELETE /containers/"+createdID)
			}
			if got := requestOrder(requests); !reflect.DeepEqual(got, wantOrder) {
				t.Errorf("request order:\n got %q\nwant %q", got, wantOrder)
			}

			deletes := deleteTargets(t, requests)
			if tt.wantRemoved {
				if !reflect.DeepEqual(deletes, []string{"/containers/" + createdID}) {
					t.Errorf("DELETEs = %q, want exactly one of /containers/%s", deletes, createdID)
				}
				if !strings.Contains(err.Error(), createdID) {
					t.Errorf("deploy error = %q, want removed id %s", err, createdID)
				}
			} else if tt.wantDeleteTry {
				if !reflect.DeepEqual(deletes, []string{"/containers/" + createdID}) {
					t.Errorf("DELETEs = %q, want exactly one attempt on /containers/%s", deletes, createdID)
				}
			} else if len(deletes) != 0 {
				t.Errorf("DELETEs = %q, want none", deletes)
			}

			store.mu.Lock()
			starts := len(store.starts)
			store.mu.Unlock()
			if starts != 0 {
				t.Errorf("container starts = %d, want 0", starts)
			}

			if _, ok := store.stored(name); ok != tt.wantRemains {
				t.Errorf("container %s exists = %v, want %v", name, ok, tt.wantRemains)
			}
		})
	}
}

func TestDeployNetworkCreateConflict(t *testing.T) {
	tests := []struct {
		name                string
		conflictDriver      string
		networkCreateStatus int

		wantErr   string // "" means success
		wantOrder []string
	}{
		{
			name:           "concurrent bridge network is accepted",
			conflictDriver: "bridge",
			wantOrder: []string{
				reqContainerInspect, reqPreviousInspect, reqImageInspect, reqNetworkInspect, reqNetworkCreate,
				reqNetworkInspect, reqContainerCreate, "POST /containers/" + fmt.Sprintf("%064x", 0xc0de0001) + "/start",
			},
		},
		{
			name:           "concurrent non-bridge network is rejected",
			conflictDriver: "overlay",
			wantErr:        "prepare Atlas network: network atlas-network must use the bridge driver",
			wantOrder: []string{
				reqContainerInspect, reqPreviousInspect, reqImageInspect, reqNetworkInspect, reqNetworkCreate, reqNetworkInspect,
			},
		},
		{
			name:                "conflict with network gone on re-inspect is an error",
			networkCreateStatus: http.StatusConflict,
			wantErr:             "prepare Atlas network: inspect Atlas network after create conflict",
			wantOrder: []string{
				reqContainerInspect, reqPreviousInspect, reqImageInspect, reqNetworkInspect, reqNetworkCreate, reqNetworkInspect,
			},
		},
		{
			name:                "non-conflict create error is returned without re-inspect",
			networkCreateStatus: http.StatusInternalServerError,
			wantErr:             "prepare Atlas network: create Atlas network",
			wantOrder: []string{
				reqContainerInspect, reqPreviousInspect, reqImageInspect, reqNetworkInspect, reqNetworkCreate,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := newIdentityEngine(t)
			store.networkExists = false
			store.conflictDriver = tt.conflictDriver
			store.networkCreateStatus = tt.networkCreateStatus
			engine := &fakeEngine{handle: store.handle}
			m := newFakeEngineManager(t, engine)

			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()

			_, err := m.DeployFromSpecWithProgress(ctx, cleanupTestSpec(), nil)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("deploy error = %v, want nil", err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("deploy error = %v, want substring %q", err, tt.wantErr)
			}

			if got := requestOrder(engine.log()); !reflect.DeepEqual(got, tt.wantOrder) {
				t.Errorf("request order:\n got %q\nwant %q", got, tt.wantOrder)
			}
			if deletes := deleteTargets(t, engine.log()); len(deletes) != 0 {
				t.Errorf("DELETEs = %q, want none", deletes)
			}
		})
	}
}

// TestDeployConcurrentFirstDeploysShareNetwork forces two first deploys
// of different apps to both see atlas-network missing; the loser of the
// create race gets 409 and must accept the winner's bridge network.
func TestDeployConcurrentFirstDeploysShareNetwork(t *testing.T) {
	store := newIdentityEngine(t)
	store.networkExists = false
	store.networkBarrierN = 2
	engine := &fakeEngine{handle: store.handle}
	m := newFakeEngineManager(t, engine)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	apps := [2]string{"race-net-a", "race-net-b"}
	var wg sync.WaitGroup
	errs := make([]error, len(apps))
	for i, app := range apps {
		wg.Add(1)
		go func() {
			defer wg.Done()
			spec := cleanupTestSpec()
			spec.Name = app
			_, errs[i] = m.DeployFromSpecWithProgress(ctx, spec, nil)
		}()
	}
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Errorf("deploy %s error = %v, want nil", apps[i], err)
		}
	}

	networkCreates, containerCreates := 0, map[string]int{}
	for _, req := range engine.log() {
		switch req.String() {
		case reqNetworkCreate:
			networkCreates++
		case reqContainerCreate:
			containerCreates[req.Query.Get("name")]++
		}
	}
	if networkCreates != 2 {
		t.Errorf("network create requests = %d, want 2 (both saw it missing)", networkCreates)
	}

	store.mu.Lock()
	created, starts := store.networkCreated, len(store.starts)
	store.mu.Unlock()
	if created != 1 {
		t.Errorf("networks created = %d, want exactly 1", created)
	}
	if want := map[string]int{apps[0]: 1, apps[1]: 1}; !reflect.DeepEqual(containerCreates, want) {
		t.Errorf("container creates = %v, want %v", containerCreates, want)
	}
	if starts != 2 {
		t.Errorf("container starts = %d, want 2", starts)
	}
	for _, app := range apps {
		if _, ok := store.stored(app); !ok {
			t.Errorf("container %s missing after deploy", app)
		}
	}
}
