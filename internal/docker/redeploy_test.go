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

// Redeploy and rollback (M9, ADR-0009) against the stateful fake Engine
// in redeploy_engine_test.go. They never touch a real daemon. Every test
// checks the invariants I1-I5 on the request log.

const (
	rdApp       = "web"
	rdPrevName  = "web_previous"
	rdOldNonce  = "00000000000000000000000000000001"
	rdHostPort  = "18080"
	rdOldImage  = "nginx:stable-alpine"
	rdDataMount = "/data"
)

type redeployFixture struct {
	t       *testing.T
	re      *redeployEngine
	engine  *fakeEngine
	m       *Manager
	oldID   string
	events  []DeployEvent
	spec    DeploySpec
	cancel  context.CancelFunc
	ctx     context.Context
	reports ProgressReporter
}

func oldAppContainer() rdContainer {
	return rdContainer{
		Name:  rdApp,
		Image: rdOldImage,
		Labels: map[string]string{
			labelManaged:       "true",
			labelSchema:        appLabelSchemaVersion,
			labelApp:           rdApp,
			labelDeployID:      rdOldNonce,
			labelRouteHostname: "web.localhost",
			labelRoutePort:     "80",
		},
		State:    container.StateRunning,
		HostPort: rdHostPort,
		Mounts:   []string{rdDataMount},
	}
}

// newRedeployFixture starts the fake with the running app "web" (as
// modified by setup) and an owned "data" volume.
func newRedeployFixture(t *testing.T, setup func(*redeployEngine, *rdContainer)) *redeployFixture {
	t.Helper()

	re := newRedeployEngine(t)
	old := oldAppContainer()
	if setup != nil {
		setup(re, &old)
	}
	oldID := ""
	if old.Name != "" {
		oldID = re.add(old)
	}

	store := newVolumeStore(t, ownedVolume("data", rdApp))
	engine := &fakeEngine{handle: re.handle, volumes: store.serve}
	m := newFakeEngineManager(t, engine)
	m.stopSettle = 300 * time.Millisecond

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)

	f := &redeployFixture{
		t:      t,
		re:     re,
		engine: engine,
		m:      m,
		oldID:  oldID,
		ctx:    ctx,
		cancel: cancel,
		spec: DeploySpec{
			Name:          rdApp,
			Image:         rdOldImage,
			HostPort:      18080,
			ContainerPort: 80,
			MemoryMB:      128,
			CPUs:          0.5,
			Env:           map[string]string{"VERSION": "2"},
			Volumes:       []VolumeSpec{{Name: "data", ContainerPath: rdDataMount}},
		},
	}
	f.reports = func(e DeployEvent) { f.events = append(f.events, e) }
	return f
}

func (f *redeployFixture) mutations() []string {
	var out []string
	for _, req := range f.engine.log() {
		if req.Method == http.MethodDelete ||
			(req.Method == http.MethodPost && strings.HasPrefix(req.Path, "/containers/")) {
			out = append(out, req.String())
		}
	}
	return out
}

// requireRestored asserts D1 with the old container: it is named web,
// running if wantRunning, and nothing else of the app exists.
func (f *redeployFixture) requireRestored(wantRunning bool) {
	f.t.Helper()
	all := f.re.snapshot()
	if len(all) != 1 {
		f.t.Fatalf("containers = %+v, want only the restored old version", all)
	}
	got := all[0]
	if got.ID != f.oldID || got.Name != rdApp {
		f.t.Fatalf("restored container = %s named %q, want old %s named %q", got.ID, got.Name, f.oldID, rdApp)
	}
	if running := got.State == container.StateRunning; running != wantRunning {
		f.t.Errorf("restored container state = %s, want running=%v", got.State, wantRunning)
	}
}

func rdMessages(events []DeployEvent) []string {
	out := make([]string, 0, len(events))
	for _, e := range events {
		out = append(out, e.Stage+": "+e.Message)
	}
	return out
}

func TestRedeploySuccessAndCommit(t *testing.T) {
	f := newRedeployFixture(t, nil)

	h, err := f.m.BeginRedeploy(f.ctx, f.spec, f.reports)
	if err != nil {
		t.Fatalf("BeginRedeploy: %v", err)
	}

	if h.App != rdApp || h.PreviousID != f.oldID || h.PreviousDeployID != rdOldNonce || !h.PreviousWasRunning {
		t.Errorf("handle = %+v, want previous %s (nonce %s, running)", h, f.oldID, rdOldNonce)
	}
	if !fullContainerID.MatchString(h.CandidateID) || h.CandidateID == f.oldID {
		t.Errorf("candidate ID = %q, want a new full ID", h.CandidateID)
	}
	if !deployIDPattern.MatchString(h.CandidateDeployID) || h.CandidateDeployID == rdOldNonce {
		t.Errorf("candidate deploy ID = %q, want a new nonce", h.CandidateDeployID)
	}

	cand, ok := f.re.byName(rdApp)
	if !ok || cand.ID != h.CandidateID || cand.State != container.StateRunning ||
		cand.Labels[labelDeployID] != h.CandidateDeployID || cand.HostPort != rdHostPort ||
		!reflect.DeepEqual(cand.Mounts, []string{rdDataMount}) {
		t.Fatalf("candidate = %+v, want running %s with the new nonce, same port and volume", cand, h.CandidateID)
	}
	prev, ok := f.re.byName(rdPrevName)
	if !ok || prev.ID != f.oldID || prev.State != container.StateExited {
		t.Fatalf("previous = %+v, want stopped %s", prev, f.oldID)
	}

	wantMutations := []string{
		"POST /containers/" + f.oldID + "/rename",
		"POST /containers/" + f.oldID + "/stop",
		"POST /containers/create",
		"POST /containers/" + h.CandidateID + "/start",
	}
	if got := f.mutations(); !reflect.DeepEqual(got, wantMutations) {
		t.Errorf("mutations:\n got %q\nwant %q", got, wantMutations)
	}

	wantEvents := []string{
		"redeploy: Redeploying application: web",
		"image: Checking image: nginx:stable-alpine",
		"image: Using cached image: nginx:stable-alpine",
		"volume: Preparing volume: data",
		"redeploy: Keeping current version as web_previous",
		"redeploy: Stopping current version: web",
		"container: Creating container: web",
		"container: Container created: web",
		"container: Starting container: web",
		"container: Container started: web",
	}
	if got := rdMessages(f.events); !reflect.DeepEqual(got, wantEvents) {
		t.Errorf("events:\n got %q\nwant %q", got, wantEvents)
	}

	if err := f.m.CommitRedeploy(f.ctx, h); err != nil {
		t.Fatalf("CommitRedeploy: %v", err)
	}
	all := f.re.snapshot()
	if len(all) != 1 || all[0].ID != h.CandidateID || all[0].Name != rdApp {
		t.Fatalf("after commit = %+v, want only the candidate named web", all)
	}

	// The commit removes the previous container without force or v=1.
	var removal *engineRequest
	for _, req := range f.engine.log() {
		if req.Method == http.MethodDelete {
			removal = &req
		}
	}
	if removal == nil || removal.Path != "/containers/"+f.oldID || removal.Query.Get("force") != "" {
		t.Errorf("commit removal = %+v, want DELETE /containers/%s without force", removal, f.oldID)
	}

	// Committing again is a no-op.
	if err := f.m.CommitRedeploy(f.ctx, h); err != nil {
		t.Errorf("second CommitRedeploy: %v", err)
	}

	assertRedeployInvariants(t, f.engine, f.re, f.oldID, true)
}

func TestRedeployRollbackAfterGate(t *testing.T) {
	for _, wasRunning := range []bool{true, false} {
		name := "previously running"
		if !wasRunning {
			name = "previously stopped"
		}
		t.Run(name, func(t *testing.T) {
			f := newRedeployFixture(t, func(_ *redeployEngine, old *rdContainer) {
				if !wasRunning {
					old.State = container.StateExited
				}
			})

			h, err := f.m.BeginRedeploy(f.ctx, f.spec, f.reports)
			if err != nil {
				t.Fatalf("BeginRedeploy: %v", err)
			}
			if h.PreviousWasRunning != wasRunning {
				t.Errorf("PreviousWasRunning = %v, want %v", h.PreviousWasRunning, wasRunning)
			}

			// The gate failed and the client went away: rollback runs on
			// a detached context.
			f.cancel()
			f.events = nil
			if err := f.m.RollbackRedeploy(f.ctx, h, f.reports); err != nil {
				t.Fatalf("RollbackRedeploy: %v", err)
			}
			f.requireRestored(wasRunning)

			want := []string{"rollback: Removing new version: web"}
			if wasRunning {
				want = append(want, "rollback: Starting previous version: web")
			}
			want = append(want, "rollback: Restoring container name: web", "rollback: Previous version restored: web")
			if got := rdMessages(f.events); !reflect.DeepEqual(got, want) {
				t.Errorf("rollback events:\n got %q\nwant %q", got, want)
			}

			// The candidate is force-removed by ID.
			for _, req := range f.engine.log() {
				if req.Method == http.MethodDelete && req.Path == "/containers/"+h.CandidateID && req.Query.Get("force") != "1" {
					t.Errorf("candidate removal %s without force", req)
				}
			}

			assertRedeployInvariants(t, f.engine, f.re, f.oldID, false)
		})
	}
}

func TestRedeployPreconditions(t *testing.T) {
	tests := []struct {
		name      string
		setup     func(*redeployEngine, *rdContainer)
		wantIs    []error
		wantNotIs []error
		wantOK    bool
	}{
		{
			name:   "missing application",
			setup:  func(_ *redeployEngine, old *rdContainer) { old.Name = "" },
			wantIs: []error{ErrNotFound},
		},
		{
			name: "unmanaged container",
			setup: func(_ *redeployEngine, old *rdContainer) {
				delete(old.Labels, labelManaged)
			},
			wantIs: []error{ErrUnmanaged},
		},
		{
			name: "container of another app under the name",
			setup: func(_ *redeployEngine, old *rdContainer) {
				old.Labels[labelApp] = "other"
			},
			wantIs: []error{ErrUnmanaged},
		},
		{
			name: "previous version exists",
			setup: func(re *redeployEngine, _ *rdContainer) {
				prev := oldAppContainer()
				prev.Name = rdPrevName
				prev.State = container.StateExited
				prev.HostPort = ""
				re.add(prev)
			},
			wantIs: []error{ErrConflict, ErrPreviousExists},
		},
		{
			name: "previous version exists without the app",
			setup: func(re *redeployEngine, old *rdContainer) {
				old.Name = rdPrevName
				old.State = container.StateExited
			},
			wantIs:    []error{ErrConflict, ErrPreviousExists},
			wantNotIs: []error{ErrNotFound},
		},
		{
			name: "unmanaged container named like the previous version",
			setup: func(re *redeployEngine, _ *rdContainer) {
				prev := oldAppContainer()
				prev.Name = rdPrevName
				prev.State = container.StateExited
				prev.HostPort = ""
				delete(prev.Labels, labelManaged)
				re.add(prev)
			},
			wantIs:    []error{ErrConflict, ErrPreviousUnmanaged},
			wantNotIs: []error{ErrPreviousExists},
		},
		{
			name: "anonymous volume",
			setup: func(_ *redeployEngine, old *rdContainer) {
				old.Anonymous = []string{"/var/lib/data"}
			},
			wantIs: []error{ErrConflict, ErrAnonymousVolume},
		},
		{
			name: "ID prefix resolution is not the application",
			setup: func(re *redeployEngine, old *rdContainer) {
				// "abc..." IDs: the reference "abc" resolves to this
				// container by ID prefix, but it is not named abc.
				old.Name = "other-app"
				old.Labels[labelApp] = "other-app"
			},
			wantIs: []error{ErrNotFound},
		},
		{
			name: "legacy container without atlas.app is accepted",
			setup: func(_ *redeployEngine, old *rdContainer) {
				delete(old.Labels, labelApp)
				delete(old.Labels, labelDeployID)
			},
			wantOK: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newRedeployFixture(t, tt.setup)
			spec := f.spec
			if tt.name == "ID prefix resolution is not the application" {
				spec.Name = "abc"
				spec.Volumes = nil
			}

			h, err := f.m.BeginRedeploy(f.ctx, spec, f.reports)

			if tt.wantOK {
				if err != nil {
					t.Fatalf("BeginRedeploy: %v", err)
				}
				if err := f.m.CommitRedeploy(f.ctx, h); err != nil {
					t.Fatalf("CommitRedeploy: %v", err)
				}
				assertRedeployInvariants(t, f.engine, f.re, f.oldID, true)
				return
			}

			var rdErr *RedeployError
			if !errors.As(err, &rdErr) {
				t.Fatalf("BeginRedeploy error = %v, want *RedeployError", err)
			}
			if rdErr.Stage != RedeployStagePrecondition || rdErr.Rollback != RollbackNotNeeded {
				t.Errorf("stage/rollback = %s/%s, want precondition/not_needed", rdErr.Stage, rdErr.Rollback)
			}
			for _, want := range tt.wantIs {
				if !errors.Is(err, want) {
					t.Errorf("errors.Is(%v, %v) = false", err, want)
				}
			}
			for _, notWant := range tt.wantNotIs {
				if errors.Is(err, notWant) {
					t.Errorf("errors.Is(%v, %v) = true", err, notWant)
				}
			}
			if got := f.mutations(); len(got) != 0 {
				t.Errorf("mutations = %q, want none", got)
			}
			if len(f.events) != 0 {
				t.Errorf("events = %q, want none before the preconditions pass", rdMessages(f.events))
			}
			assertRedeployInvariants(t, f.engine, f.re, f.oldID, false)
		})
	}
}

// TestRedeployFailureInjection fails each forward step (F3-F6) and each
// rollback step (R1-R3) and checks the reported outcome and the state
// Docker is left in.
func TestRedeployFailureInjection(t *testing.T) {
	tests := []struct {
		name string
		fail map[string]int
		// candidateExits makes the started candidate exit at once.
		wantStage    string
		wantRollback string
		wantIs       error
		// wantState is "restored" (D1, old running), "unchanged" (D1, old
		// untouched) or an ADR state left for manual recovery.
		wantState string
	}{
		{
			name:         "F3 rename conflict",
			fail:         map[string]int{"rename#1": http.StatusConflict},
			wantStage:    RedeployStageRename,
			wantRollback: RollbackNotNeeded,
			wantIs:       ErrPreviousExists,
			wantState:    "unchanged",
		},
		{
			name:         "F3 rename fails without renaming",
			fail:         map[string]int{"rename#1": http.StatusInternalServerError},
			wantStage:    RedeployStageRename,
			wantRollback: RollbackNotNeeded,
			wantState:    "unchanged",
		},
		{
			name:         "F4 stop fails",
			fail:         map[string]int{"stop#1": http.StatusInternalServerError},
			wantStage:    RedeployStageStop,
			wantRollback: RollbackRestored,
			wantState:    "restored",
		},
		{
			name:         "F5 create fails",
			fail:         map[string]int{"create#1": http.StatusInternalServerError},
			wantStage:    RedeployStageContainer,
			wantRollback: RollbackRestored,
			wantState:    "restored",
		},
		{
			name:         "F5 create conflict",
			fail:         map[string]int{"create#1": http.StatusConflict},
			wantStage:    RedeployStageContainer,
			wantRollback: RollbackRestored,
			wantIs:       ErrConflict,
			wantState:    "restored",
		},
		{
			name:         "F6 start fails",
			fail:         map[string]int{"start#1": http.StatusInternalServerError},
			wantStage:    RedeployStageContainer,
			wantRollback: RollbackRestored,
			wantState:    "restored",
		},
		{
			// The start-failure cleanup and R1 both fail: the candidate
			// stays, so nothing is renamed back.
			name:         "R1 candidate removal fails",
			fail:         map[string]int{"start#1": http.StatusInternalServerError, "remove": http.StatusInternalServerError},
			wantStage:    RedeployStageContainer,
			wantRollback: RollbackFailed,
			wantState:    RedeployStateCandidateCreated,
		},
		{
			name:         "R2 previous start fails",
			fail:         map[string]int{"start#1": http.StatusInternalServerError, "start#2": http.StatusInternalServerError},
			wantStage:    RedeployStageContainer,
			wantRollback: RollbackFailed,
			wantState:    RedeployStateStopped,
		},
		{
			name:         "R3 rename back fails",
			fail:         map[string]int{"start#1": http.StatusInternalServerError, "rename#2": http.StatusInternalServerError},
			wantStage:    RedeployStageContainer,
			wantRollback: RollbackFailed,
			wantState:    RedeployStateRenamed,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newRedeployFixture(t, func(re *redeployEngine, _ *rdContainer) {
				for k, v := range tt.fail {
					re.fail[k] = v
				}
			})

			_, err := f.m.BeginRedeploy(f.ctx, f.spec, f.reports)
			var rdErr *RedeployError
			if !errors.As(err, &rdErr) {
				t.Fatalf("BeginRedeploy error = %v, want *RedeployError", err)
			}
			if rdErr.Stage != tt.wantStage || rdErr.Rollback != tt.wantRollback {
				t.Errorf("stage/rollback = %s/%s, want %s/%s (err %v)",
					rdErr.Stage, rdErr.Rollback, tt.wantStage, tt.wantRollback, err)
			}
			if tt.wantIs != nil && !errors.Is(err, tt.wantIs) {
				t.Errorf("errors.Is(%v, %v) = false", err, tt.wantIs)
			}

			switch tt.wantState {
			case "restored", "unchanged":
				f.requireRestored(true)
			default:
				f.re.mu.Lock()
				f.re.fail = map[string]int{}
				f.re.mu.Unlock()
				got, err := f.m.IncompleteRedeploys(f.ctx)
				if err != nil {
					t.Fatalf("IncompleteRedeploys: %v", err)
				}
				if len(got) != 1 || got[0].App != rdApp || got[0].State != tt.wantState || got[0].PreviousID != f.oldID {
					t.Fatalf("IncompleteRedeploys = %+v, want %s in %s", got, rdApp, tt.wantState)
				}
				// Manual recovery restores the old version.
				if _, err := f.m.RollbackApp(f.ctx, rdApp); err != nil {
					t.Fatalf("RollbackApp: %v", err)
				}
				f.requireRestored(true)
			}

			assertRedeployInvariants(t, f.engine, f.re, f.oldID, false)
		})
	}
}

// TestRedeployCrashRecovery stops every Engine request after the k-th
// mutation, as a controller crash would, then checks that
// IncompleteRedeploys reports the state left behind and that
// RollbackApp restores the old ID running as the app.
func TestRedeployCrashRecovery(t *testing.T) {
	tests := []struct {
		name       string
		crashAfter int
		// rollbackAfterBegin crashes during RollbackRedeploy instead.
		rollbackAfterBegin bool
		candidateExits     bool
		wantState          string
		wantCandidate      bool
	}{
		{name: "after rename", crashAfter: 1, wantState: RedeployStateRenamed},
		{name: "after stop", crashAfter: 2, wantState: RedeployStateStopped},
		{name: "after create", crashAfter: 3, wantState: RedeployStateCandidateCreated, wantCandidate: true},
		{name: "after start", crashAfter: 4, wantState: RedeployStateCandidateRunning, wantCandidate: true},
		{name: "after start with crashed candidate", crashAfter: 4, candidateExits: true, wantState: RedeployStateCandidateFailed, wantCandidate: true},
		{name: "during rollback after starting previous", crashAfter: 6, rollbackAfterBegin: true, wantState: RedeployStateRenamed},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newRedeployFixture(t, func(re *redeployEngine, _ *rdContainer) {
				re.crashAfter = tt.crashAfter
				if tt.candidateExits {
					re.afterStart = func(c *rdContainer) {
						if c.Name == rdApp {
							c.State = container.StateExited
						}
					}
				}
			})

			h, err := f.m.BeginRedeploy(f.ctx, f.spec, f.reports)
			if tt.rollbackAfterBegin {
				if err != nil {
					t.Fatalf("BeginRedeploy: %v", err)
				}
				if err := f.m.RollbackRedeploy(f.ctx, h, f.reports); err == nil {
					t.Fatal("RollbackRedeploy succeeded through a crash")
				}
			} else if tt.crashAfter < 4 {
				var rdErr *RedeployError
				if !errors.As(err, &rdErr) || rdErr.Rollback != RollbackFailed {
					t.Fatalf("BeginRedeploy error = %v, want rollback failed", err)
				}
			}

			f.re.uncrash()

			got, err := f.m.IncompleteRedeploys(f.ctx)
			if err != nil {
				t.Fatalf("IncompleteRedeploys: %v", err)
			}
			if len(got) != 1 || got[0].App != rdApp || got[0].State != tt.wantState ||
				got[0].PreviousID != f.oldID || (got[0].CandidateID != "") != tt.wantCandidate {
				t.Fatalf("IncompleteRedeploys = %+v, want %s in %s (candidate %v)", got, rdApp, tt.wantState, tt.wantCandidate)
			}

			result, err := f.m.RollbackApp(f.ctx, rdApp)
			if err != nil {
				t.Fatalf("RollbackApp: %v", err)
			}
			if result.ContainerID != f.oldID || (result.RemovedContainerID != "") != tt.wantCandidate {
				t.Errorf("RollbackApp = %+v, want old %s (candidate removed %v)", result, f.oldID, tt.wantCandidate)
			}
			f.requireRestored(true)

			if left, err := f.m.IncompleteRedeploys(f.ctx); err != nil || len(left) != 0 {
				t.Errorf("IncompleteRedeploys after recovery = %+v, %v; want none", left, err)
			}

			assertRedeployInvariants(t, f.engine, f.re, f.oldID, false)
		})
	}
}

func TestRollbackAppRefusesAnomalies(t *testing.T) {
	prevContainer := func(state container.ContainerState) rdContainer {
		prev := oldAppContainer()
		prev.Name = rdPrevName
		prev.State = state
		return prev
	}
	candidate := func(mutate func(*rdContainer)) rdContainer {
		c := oldAppContainer()
		c.Labels[labelDeployID] = "00000000000000000000000000000002"
		c.HostPort = "18081"
		if mutate != nil {
			mutate(&c)
		}
		return c
	}

	tests := []struct {
		name       string
		prev       *rdContainer
		cand       *rdContainer
		wantIs     error
		wantReason string
	}{
		{name: "no previous version", cand: ptr(candidate(nil)), wantIs: ErrNoPreviousVersion},
		{
			name: "previous version is unmanaged",
			prev: ptr(func() rdContainer {
				p := prevContainer(container.StateExited)
				delete(p.Labels, labelManaged)
				return p
			}()),
			wantIs: ErrPreviousUnmanaged,
		},
		{
			name:       "previous running while the app exists",
			prev:       ptr(prevContainer(container.StateRunning)),
			cand:       ptr(candidate(func(c *rdContainer) { c.State = container.StateExited })),
			wantIs:     ErrConflict,
			wantReason: RollbackRefusedBothRunning,
		},
		{
			name:       "unmanaged app container",
			prev:       ptr(prevContainer(container.StateExited)),
			cand:       ptr(candidate(func(c *rdContainer) { delete(c.Labels, labelManaged) })),
			wantIs:     ErrConflict,
			wantReason: RollbackRefusedCurrentUnmanaged,
		},
		{
			name:       "app container without a deploy ID",
			prev:       ptr(prevContainer(container.StateExited)),
			cand:       ptr(candidate(func(c *rdContainer) { delete(c.Labels, labelDeployID) })),
			wantIs:     ErrConflict,
			wantReason: RollbackRefusedNoDistinctDeployID,
		},
		{
			name:       "app container with the previous deploy ID",
			prev:       ptr(prevContainer(container.StateExited)),
			cand:       ptr(candidate(func(c *rdContainer) { c.Labels[labelDeployID] = rdOldNonce })),
			wantIs:     ErrConflict,
			wantReason: RollbackRefusedNoDistinctDeployID,
		},
		{
			name:       "app container of another app",
			prev:       ptr(prevContainer(container.StateExited)),
			cand:       ptr(candidate(func(c *rdContainer) { c.Labels[labelApp] = "other" })),
			wantIs:     ErrConflict,
			wantReason: RollbackRefusedCurrentUnmanaged,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newRedeployFixture(t, func(re *redeployEngine, old *rdContainer) {
				old.Name = "" // the fixture's app is not used
				if tt.prev != nil {
					re.add(*tt.prev)
				}
				if tt.cand != nil {
					re.add(*tt.cand)
				}
			})
			before := f.re.snapshot()

			result, err := f.m.RollbackApp(f.ctx, rdApp)
			if !errors.Is(err, tt.wantIs) {
				t.Fatalf("RollbackApp error = %v, want %v", err, tt.wantIs)
			}
			var refused *RollbackRefusedError
			if tt.wantReason != "" && (!errors.As(err, &refused) || refused.Reason != tt.wantReason) {
				t.Errorf("RollbackApp error = %v, want refusal reason %s", err, tt.wantReason)
			}
			if result.Changed {
				t.Error("result.Changed = true for a refusal")
			}
			if got := f.mutations(); len(got) != 0 {
				t.Errorf("mutations = %q, want none", got)
			}
			if after := f.re.snapshot(); !reflect.DeepEqual(after, before) {
				t.Errorf("containers changed:\n before %+v\n after  %+v", before, after)
			}

			if tt.prev != nil && tt.cand != nil && tt.prev.Labels[labelManaged] == "true" {
				got, err := f.m.IncompleteRedeploys(f.ctx)
				if err != nil || len(got) != 1 || got[0].State != RedeployStateAnomaly {
					t.Errorf("IncompleteRedeploys = %+v, %v; want one in %s", got, err, RedeployStateAnomaly)
				}
			}
			assertRedeployInvariants(t, f.engine, f.re, "", false)
		})
	}
}

func ptr[T any](v T) *T { return &v }

func TestCommitRedeployRefusesChangedPrevious(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*rdContainer)
	}{
		{name: "previous restarted", mutate: func(c *rdContainer) { c.State = container.StateRunning; c.HostPort = "" }},
		{name: "previous renamed", mutate: func(c *rdContainer) { c.Name = "web-other" }},
		{name: "previous relabeled", mutate: func(c *rdContainer) { c.Labels[labelDeployID] = "00000000000000000000000000000009" }},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newRedeployFixture(t, nil)
			h, err := f.m.BeginRedeploy(f.ctx, f.spec, f.reports)
			if err != nil {
				t.Fatalf("BeginRedeploy: %v", err)
			}

			f.re.mu.Lock()
			tt.mutate(f.re.containers[f.oldID])
			f.re.mu.Unlock()

			if err := f.m.CommitRedeploy(f.ctx, h); !errors.Is(err, ErrConflict) {
				t.Fatalf("CommitRedeploy error = %v, want ErrConflict", err)
			}
			if _, ok := f.re.snapshotByID(f.oldID); !ok {
				t.Error("previous container was removed")
			}
			// Nothing was removed, so I5 holds even without a commit.
			assertRedeployInvariants(t, f.engine, f.re, f.oldID, false)
		})
	}
}

func (e *redeployEngine) snapshotByID(id string) (rdContainer, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	c, ok := e.containers[id]
	if !ok {
		return rdContainer{}, false
	}
	return *c, true
}

func TestCommitRedeployFailureLeavesRecoverableState(t *testing.T) {
	f := newRedeployFixture(t, nil)
	h, err := f.m.BeginRedeploy(f.ctx, f.spec, f.reports)
	if err != nil {
		t.Fatalf("BeginRedeploy: %v", err)
	}

	f.re.mu.Lock()
	f.re.fail["remove"] = http.StatusInternalServerError
	f.re.mu.Unlock()

	if err := f.m.CommitRedeploy(f.ctx, h); err == nil {
		t.Fatal("CommitRedeploy succeeded despite the failed removal")
	}

	got, err := f.m.IncompleteRedeploys(f.ctx)
	if err != nil || len(got) != 1 || got[0].State != RedeployStateCandidateRunning || got[0].CandidateID != h.CandidateID {
		t.Fatalf("IncompleteRedeploys = %+v, %v; want D5 with the candidate", got, err)
	}
	assertRedeployInvariants(t, f.engine, f.re, f.oldID, true)
}

func TestDeployRefusesWhileManagedPreviousExists(t *testing.T) {
	f := newRedeployFixture(t, func(_ *redeployEngine, old *rdContainer) {
		old.Name = rdPrevName
		old.State = container.StateExited
	})

	_, err := f.m.DeployFromSpecWithProgress(f.ctx, f.spec, f.reports)
	if !errors.Is(err, ErrConflict) || !errors.Is(err, ErrPreviousExists) {
		t.Fatalf("deploy error = %v, want ErrConflict and ErrPreviousExists", err)
	}
	if got := f.mutations(); len(got) != 0 {
		t.Errorf("mutations = %q, want none", got)
	}

	// An unmanaged <name>_previous does not block a deploy.
	f2 := newRedeployFixture(t, func(_ *redeployEngine, old *rdContainer) {
		old.Name = rdPrevName
		old.State = container.StateExited
		delete(old.Labels, labelManaged)
	})
	if _, err := f2.m.DeployFromSpecWithProgress(f2.ctx, f2.spec, f2.reports); err != nil {
		t.Fatalf("deploy beside an unmanaged %s: %v", rdPrevName, err)
	}
}

func TestRedeployErrorUnwrap(t *testing.T) {
	err := error(&RedeployError{
		Stage:    RedeployStageContainer,
		Rollback: RollbackFailed,
		Err:      errors.Join(ErrImageNotFound, context.Canceled),
	})
	for _, want := range []error{ErrImageNotFound, context.Canceled} {
		if !errors.Is(err, want) {
			t.Errorf("errors.Is(%v, %v) = false", err, want)
		}
	}
	if !strings.Contains(err.Error(), "rollback failed") {
		t.Errorf("Error() = %q, want the rollback outcome", err)
	}
}

func TestAppNameForReference(t *testing.T) {
	tests := []struct {
		ref    string
		want   string
		wantOK bool
	}{
		{"web", "web", true},
		{"web_previous", "web", true},
		{"my-app-2_previous", "my-app-2", true},
		{"_previous", "", false},
		{"Web", "", false},
		{"web_previous_previous", "", false},
		{"web_next", "", false},
		{strings.Repeat("a", 64), "", false},
		{"", "", false},
	}
	for _, tt := range tests {
		got, ok := AppNameForReference(tt.ref)
		if got != tt.want || ok != tt.wantOK {
			t.Errorf("AppNameForReference(%q) = %q, %v; want %q, %v", tt.ref, got, ok, tt.want, tt.wantOK)
		}
	}
}

func TestRedeployHandleValidation(t *testing.T) {
	f := newRedeployFixture(t, nil)
	for _, h := range []RedeployHandle{{}, {App: "web"}, {App: "Bad", PreviousID: f.oldID}} {
		if err := f.m.CommitRedeploy(f.ctx, h); err == nil {
			t.Errorf("CommitRedeploy(%+v) = nil, want error", h)
		}
		if err := f.m.RollbackRedeploy(f.ctx, h, nil); err == nil {
			t.Errorf("RollbackRedeploy(%+v) = nil, want error", h)
		}
	}
	if got := f.mutations(); len(got) != 0 {
		t.Errorf("mutations = %q, want none", got)
	}
}

// TestRedeployLateStopIsRestoredRunning: the stop request fails (as a
// canceled or timed-out request does) while the daemon keeps stopping
// the previous version. The rollback must not report it restored while
// it is about to exit: the previous version ends up running as web.
func TestRedeployLateStopIsRestoredRunning(t *testing.T) {
	f := newRedeployFixture(t, func(re *redeployEngine, _ *rdContainer) {
		re.lateStop = true
		re.lateStopAfter = 2
	})

	_, err := f.m.BeginRedeploy(f.ctx, f.spec, f.reports)
	var rdErr *RedeployError
	if !errors.As(err, &rdErr) || rdErr.Stage != RedeployStageStop || rdErr.Rollback != RollbackRestored {
		t.Fatalf("BeginRedeploy error = %v, want stop failure with rollback restored", err)
	}

	// The in-flight stop completes after the rollback returned.
	f.re.settleStops()
	f.requireRestored(true)
	assertRedeployInvariants(t, f.engine, f.re, f.oldID, false)
}

// TestRedeployCanceledDuringStopIsRestoredRunning cancels the request
// while the previous version is being stopped. The stop runs on a
// detached context, so its outcome is known, and the rollback starts the
// previous version again.
func TestRedeployCanceledDuringStopIsRestoredRunning(t *testing.T) {
	f := newRedeployFixture(t, nil)
	f.re.mu.Lock()
	f.re.onStop = f.cancel
	f.re.mu.Unlock()

	_, err := f.m.BeginRedeploy(f.ctx, f.spec, f.reports)
	var rdErr *RedeployError
	if !errors.As(err, &rdErr) || rdErr.Rollback != RollbackRestored || !errors.Is(err, context.Canceled) {
		t.Fatalf("BeginRedeploy error = %v, want a canceled redeploy with rollback restored", err)
	}
	f.requireRestored(true)
	assertRedeployInvariants(t, f.engine, f.re, f.oldID, false)
}

// TestRedeployCanceledDuringRenameIsRestored cancels the request while
// the current container is being renamed. The rename runs on a detached
// context; the redeploy then stops and renames it back.
func TestRedeployCanceledDuringRenameIsRestored(t *testing.T) {
	f := newRedeployFixture(t, nil)
	cancelOnRename := func(w http.ResponseWriter, r *http.Request, path string, body []byte) bool {
		if r.Method == http.MethodPost && strings.HasSuffix(path, "/rename") {
			f.cancel()
		}
		return f.re.handle(w, r, path, body)
	}
	f.engine.handle = cancelOnRename

	_, err := f.m.BeginRedeploy(f.ctx, f.spec, f.reports)
	var rdErr *RedeployError
	if !errors.As(err, &rdErr) || !errors.Is(err, context.Canceled) ||
		(rdErr.Rollback != RollbackRestored && rdErr.Rollback != RollbackNotNeeded) {
		t.Fatalf("BeginRedeploy error = %v, want a canceled redeploy that changed nothing in the end", err)
	}
	f.requireRestored(true)
	assertRedeployInvariants(t, f.engine, f.re, f.oldID, false)
}

// TestLifecycleRefusesPreviousByOtherReference: a <name>_previous
// container may only be stopped, started, restarted or deleted by that
// exact name, which the controller locks for the app. A full ID or an ID
// prefix (an all-hex "app name" resolves that way too) is refused.
func TestLifecycleRefusesPreviousByOtherReference(t *testing.T) {
	for _, op := range lifecycleOps {
		for _, refKind := range []string{"full ID", "ID prefix", "exact name"} {
			t.Run(op.name+"/"+refKind, func(t *testing.T) {
				f := newRedeployFixture(t, func(_ *redeployEngine, old *rdContainer) {
					old.Name = rdPrevName
					old.State = container.StateExited
				})
				ref := map[string]string{
					"full ID":    f.oldID,
					"ID prefix":  f.oldID[:12],
					"exact name": rdPrevName,
				}[refKind]

				err := op.call(f.m, f.ctx, ref)

				if refKind == "exact name" {
					if err != nil {
						t.Fatalf("%s by exact name: %v", op.name, err)
					}
					return
				}
				if !errors.Is(err, ErrConflict) || !errors.Is(err, ErrPreviousByNameOnly) {
					t.Fatalf("%s by %s: error = %v, want ErrConflict and ErrPreviousByNameOnly", op.name, refKind, err)
				}
				if got := f.mutations(); len(got) != 0 {
					t.Errorf("mutations = %q, want none", got)
				}
				if strings.Contains(err.Error(), ref) && refKind == "ID prefix" {
					// The message is fixed; it never echoes the reference.
					t.Errorf("error %q echoes the reference", err)
				}
			})
		}
	}
}

// TestDeleteOfPreviousByIDDuringGateIsRefused: while a redeploy waits in
// the readiness gate (D5), deleting the previous version by its ID must
// not remove it before the success conditions hold (I5).
func TestDeleteOfPreviousByIDDuringGateIsRefused(t *testing.T) {
	f := newRedeployFixture(t, nil)
	h, err := f.m.BeginRedeploy(f.ctx, f.spec, f.reports)
	if err != nil {
		t.Fatalf("BeginRedeploy: %v", err)
	}

	for _, ref := range []string{h.PreviousID} { // ID prefixes: TestLifecycleRefusesPreviousByOtherReference
		if err := f.m.DeleteApp(f.ctx, ref); !errors.Is(err, ErrConflict) {
			t.Errorf("DeleteApp(%s) = %v, want ErrConflict", ref, err)
		}
	}
	if prev, ok := f.re.snapshotByID(h.PreviousID); !ok || prev.Name != rdPrevName {
		t.Fatalf("previous version = %+v, %v; want it kept as %s", prev, ok, rdPrevName)
	}

	// The rollback still restores it.
	if err := f.m.RollbackRedeploy(f.ctx, h, nil); err != nil {
		t.Fatalf("RollbackRedeploy: %v", err)
	}
	f.requireRestored(true)
	assertRedeployInvariants(t, f.engine, f.re, f.oldID, false)
}

// TestRollbackAppPartialChangeIsReported: when RollbackApp fails after
// changing containers it still reports Changed, so the controller
// reconciles the proxy.
func TestRollbackAppPartialChangeIsReported(t *testing.T) {
	f := newRedeployFixture(t, func(re *redeployEngine, old *rdContainer) {
		old.Name = rdPrevName
		old.State = container.StateExited
		re.fail["rename"] = http.StatusInternalServerError
	})

	result, err := f.m.RollbackApp(f.ctx, rdApp)
	if err == nil {
		t.Fatal("RollbackApp succeeded despite the failed rename")
	}
	if !result.Changed || result.ContainerID != f.oldID {
		t.Errorf("result = %+v, want Changed with the previous ID (it was started)", result)
	}
	assertRedeployInvariants(t, f.engine, f.re, "", false)
}
