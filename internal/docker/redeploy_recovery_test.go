package docker

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/moby/moby/api/types/container"
)

// Recovery paths of an incomplete redeploy (ADR-0009, Recovery) against
// the stateful fake Engine. They never touch a real daemon.

// rdCandidateNonce is the deploy ID of a candidate built by hand.
const rdCandidateNonce = "00000000000000000000000000000002"

// containerRemoval is one recorded DELETE /containers/{ref} request.
type containerRemoval struct {
	ref   string
	force string
	v     string
}

// containerRemovals returns every container DELETE in the request log.
func containerRemovals(engine *fakeEngine) []containerRemoval {
	var out []containerRemoval
	for _, req := range engine.log() {
		if req.Method != http.MethodDelete || !strings.HasPrefix(req.Path, "/containers/") {
			continue
		}
		out = append(out, containerRemoval{
			ref:   strings.TrimPrefix(req.Path, "/containers/"),
			force: req.Query.Get("force"),
			v:     req.Query.Get("v"),
		})
	}
	return out
}

// assertRemovals checks that the request log holds exactly the wanted
// container removals: by full ID, never with v (RemoveVolumes), and with
// force only where wantForce says so.
func assertRemovals(t *testing.T, engine *fakeEngine, want map[string]bool) {
	t.Helper()
	got := containerRemovals(engine)
	if len(got) != len(want) {
		t.Errorf("container removals = %+v, want %d (%v)", got, len(want), want)
	}
	for _, r := range got {
		wantForce, ok := want[r.ref]
		if !ok {
			t.Errorf("unexpected removal of %s (force=%q v=%q)", r.ref, r.force, r.v)
			continue
		}
		if !fullContainerID.MatchString(r.ref) {
			t.Errorf("removal by reference %q, want a full container ID", r.ref)
		}
		if r.v != "" {
			t.Errorf("removal of %s with v=%q: volumes must never be removed", r.ref, r.v)
		}
		if gotForce := r.force == "1" || r.force == "true"; gotForce != wantForce {
			t.Errorf("removal of %s force=%q, want force=%v", r.ref, r.force, wantForce)
		}
	}
}

// rdState describes a hand-built D-state.
type rdState struct {
	state     string
	prevState container.ContainerState
	// candState is "" when there is no container named web.
	candState container.ContainerState
}

var rdStates = []rdState{
	{state: RedeployStateRenamed, prevState: container.StateRunning},
	{state: RedeployStateStopped, prevState: container.StateExited},
	{state: RedeployStateCandidateCreated, prevState: container.StateExited, candState: container.StateCreated},
	{state: RedeployStateCandidateRunning, prevState: container.StateExited, candState: container.StateRunning},
	{state: RedeployStateCandidateFailed, prevState: container.StateExited, candState: container.StateExited},
	{state: RedeployStateCandidateFailed + " restarting", prevState: container.StateExited, candState: container.StateRestarting},
}

// newStateFixture builds st: web_previous is the old version (old
// nonce), web the candidate with a distinct nonce. It returns the fixture
// and the candidate ID ("" without a candidate).
func newStateFixture(t *testing.T, st rdState) (*redeployFixture, string) {
	t.Helper()
	candID := ""
	f := newRedeployFixture(t, func(re *redeployEngine, old *rdContainer) {
		old.Name = rdPrevName
		old.State = st.prevState
		if st.candState != "" {
			cand := oldAppContainer()
			cand.Labels = map[string]string{}
			for k, v := range oldAppContainer().Labels {
				cand.Labels[k] = v
			}
			cand.Labels[labelDeployID] = rdCandidateNonce
			cand.Image = "nginx:new"
			cand.State = st.candState
			candID = re.add(cand)
		}
	})

	got, err := f.m.IncompleteRedeploys(f.ctx)
	wantState := strings.Fields(st.state)[0]
	if err != nil || len(got) != 1 || got[0].State != wantState || got[0].PreviousID != f.oldID || got[0].CandidateID != candID {
		t.Fatalf("IncompleteRedeploys = %+v, %v; want %s with previous %s and candidate %q", got, err, wantState, f.oldID, candID)
	}
	return f, candID
}

// TestRollbackAppFromEveryState runs the supported recovery
// `atlas apps rollback web --yes` (RollbackApp) from D2-D6. A start of
// web_previous beside a candidate is first refused with ErrTwoVersions
// (that is the guard), and the rollback is not blocked by it. Only the
// candidate is removed, by full ID, with force and never with its
// volumes; the old version ends running as web.
func TestRollbackAppFromEveryState(t *testing.T) {
	for _, st := range rdStates {
		t.Run(st.state, func(t *testing.T) {
			f, candID := newStateFixture(t, st)

			if candID != "" {
				err := f.m.StartApp(f.ctx, rdPrevName)
				if !errors.Is(err, ErrTwoVersions) {
					t.Fatalf("StartApp(%s) beside a candidate = %v, want ErrTwoVersions", rdPrevName, err)
				}
				if got := f.mutations(); len(got) != 0 {
					t.Fatalf("refused start mutated: %q", got)
				}
			}

			result, err := f.m.RollbackApp(f.ctx, rdApp)
			if err != nil {
				t.Fatalf("RollbackApp: %v (ErrTwoVersions must never block a rollback: %v)", err, errors.Is(err, ErrTwoVersions))
			}
			if result.ContainerID != f.oldID || result.RemovedContainerID != candID || !result.Changed {
				t.Errorf("result = %+v, want old %s restored, candidate %q removed, Changed", result, f.oldID, candID)
			}
			f.requireRestored(true)

			want := map[string]bool{}
			if candID != "" {
				want[candID] = true
			}
			assertRemovals(t, f.engine, want)

			if left, err := f.m.IncompleteRedeploys(f.ctx); err != nil || len(left) != 0 {
				t.Errorf("IncompleteRedeploys after rollback = %+v, %v; want none", left, err)
			}
			// The restored app can be restarted: no second version is left.
			if err := f.m.RestartApp(f.ctx, rdApp); err != nil {
				t.Errorf("RestartApp after rollback: %v", err)
			}
			assertRedeployInvariants(t, f.engine, f.re, f.oldID, false)
		})
	}
}

// TestDeletePreviousFromEveryState runs the supported way to keep the
// new version, `atlas apps delete web_previous --yes` (DeleteApp by the
// exact name), from D2-D6. A stopped previous version is removed by full
// ID without force and without its volumes; a running one (D2) is
// refused with ErrConflict, never ErrTwoVersions, and nothing changes.
// The candidate is never touched.
func TestDeletePreviousFromEveryState(t *testing.T) {
	for _, st := range rdStates {
		t.Run(st.state, func(t *testing.T) {
			f, candID := newStateFixture(t, st)

			err := f.m.DeleteApp(f.ctx, rdPrevName)
			if errors.Is(err, ErrTwoVersions) {
				t.Fatalf("DeleteApp(%s) = %v: ErrTwoVersions must never block a delete", rdPrevName, err)
			}

			if st.prevState == container.StateRunning {
				if !errors.Is(err, ErrConflict) {
					t.Fatalf("DeleteApp(%s) while running = %v, want ErrConflict", rdPrevName, err)
				}
				assertRemovals(t, f.engine, map[string]bool{})
				if _, ok := f.re.snapshotByID(f.oldID); !ok {
					t.Fatal("running previous version was removed")
				}
				// The supported path from D2 still works.
				if _, err := f.m.RollbackApp(f.ctx, rdApp); err != nil {
					t.Fatalf("RollbackApp after the refused delete: %v", err)
				}
				f.requireRestored(true)
				return
			}

			if err != nil {
				t.Fatalf("DeleteApp(%s): %v", rdPrevName, err)
			}
			assertRemovals(t, f.engine, map[string]bool{f.oldID: false})
			if _, ok := f.re.snapshotByID(f.oldID); ok {
				t.Error("previous version still exists")
			}
			if candID != "" {
				c, ok := f.re.snapshotByID(candID)
				if !ok || c.Name != rdApp || c.State != st.candState {
					t.Errorf("candidate = %+v, %v; want it untouched as %s (%s)", c, ok, rdApp, st.candState)
				}
				// With the previous version gone, the new one may be
				// started again: ErrTwoVersions no longer applies.
				if st.candState != container.StateRunning && st.candState != container.StateRestarting {
					if err := f.m.StartApp(f.ctx, rdApp); err != nil {
						t.Errorf("StartApp(%s) after deleting the previous version: %v", rdApp, err)
					}
				}
			}
			if left, err := f.m.IncompleteRedeploys(f.ctx); err != nil || len(left) != 0 {
				t.Errorf("IncompleteRedeploys after delete = %+v, %v; want none", left, err)
			}
		})
	}
}

// TestRecoveryNeverRemovesForeignContainers: a container Atlas does not
// own under web or web_previous is never removed by either recovery
// path, and nothing is ever removed with its volumes.
func TestRecoveryNeverRemovesForeignContainers(t *testing.T) {
	foreign := func(name string, state container.ContainerState) rdContainer {
		return rdContainer{Name: name, Image: "busybox", Labels: map[string]string{"owner": "someone"}, State: state}
	}
	otherApp := func(name string) rdContainer {
		c := oldAppContainer()
		c.Name = name
		c.Labels = map[string]string{labelManaged: "true", labelApp: "other", labelDeployID: rdCandidateNonce}
		c.State = container.StateExited
		return c
	}
	managedPrev := func() rdContainer {
		c := oldAppContainer()
		c.Name = rdPrevName
		c.State = container.StateExited
		return c
	}
	managedApp := func() rdContainer {
		c := oldAppContainer()
		c.Labels[labelDeployID] = rdCandidateNonce
		c.State = container.StateExited
		return c
	}

	tests := []struct {
		name       string
		containers []rdContainer
		call       func(f *redeployFixture) error
		wantIs     error
		// wantRemoved names the container (by name) the call may remove,
		// without force; "" means none.
		wantRemoved string
	}{
		{
			name:       "rollback with a foreign web",
			containers: []rdContainer{managedPrev(), foreign(rdApp, container.StateExited)},
			call:       func(f *redeployFixture) error { _, err := f.m.RollbackApp(f.ctx, rdApp); return err },
			wantIs:     ErrConflict,
		},
		{
			name:       "rollback with a running foreign web",
			containers: []rdContainer{managedPrev(), foreign(rdApp, container.StateRunning)},
			call:       func(f *redeployFixture) error { _, err := f.m.RollbackApp(f.ctx, rdApp); return err },
			wantIs:     ErrConflict,
		},
		{
			name:       "rollback with another app's web",
			containers: []rdContainer{managedPrev(), otherApp(rdApp)},
			call:       func(f *redeployFixture) error { _, err := f.m.RollbackApp(f.ctx, rdApp); return err },
			wantIs:     ErrConflict,
		},
		{
			name:       "rollback with a foreign web_previous",
			containers: []rdContainer{foreign(rdPrevName, container.StateExited), managedApp()},
			call:       func(f *redeployFixture) error { _, err := f.m.RollbackApp(f.ctx, rdApp); return err },
			wantIs:     ErrPreviousUnmanaged,
		},
		{
			name:       "delete a foreign web_previous",
			containers: []rdContainer{foreign(rdPrevName, container.StateExited), managedApp()},
			call:       func(f *redeployFixture) error { return f.m.DeleteApp(f.ctx, rdPrevName) },
			wantIs:     ErrUnmanaged,
		},
		{
			name:       "delete a foreign web beside a managed previous",
			containers: []rdContainer{managedPrev(), foreign(rdApp, container.StateExited)},
			call:       func(f *redeployFixture) error { return f.m.DeleteApp(f.ctx, rdApp) },
			wantIs:     ErrUnmanaged,
		},
		{
			name:        "delete the managed previous beside a foreign web",
			containers:  []rdContainer{managedPrev(), foreign(rdApp, container.StateRunning)},
			call:        func(f *redeployFixture) error { return f.m.DeleteApp(f.ctx, rdPrevName) },
			wantRemoved: rdPrevName,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ids := map[string]string{}
			f := newRedeployFixture(t, func(re *redeployEngine, old *rdContainer) {
				old.Name = ""
				for _, c := range tt.containers {
					ids[c.Name] = re.add(c)
				}
			})

			err := tt.call(f)
			if tt.wantIs != nil && !errors.Is(err, tt.wantIs) {
				t.Fatalf("error = %v, want %v", err, tt.wantIs)
			}
			if tt.wantIs == nil && err != nil {
				t.Fatalf("error = %v, want nil", err)
			}

			want := map[string]bool{}
			if tt.wantRemoved != "" {
				want[ids[tt.wantRemoved]] = false
			}
			assertRemovals(t, f.engine, want)
			for _, c := range tt.containers {
				if c.Labels[labelManaged] == "true" && c.Labels[labelApp] == rdApp {
					continue
				}
				if _, ok := f.re.snapshotByID(ids[c.Name]); !ok {
					t.Errorf("foreign container %s was removed", c.Name)
				}
			}
		})
	}
}

// TestRollbackRedeployFailureAtEachStep fails each step of the
// post-gate rollback (R1 remove candidate, R2 start previous, R3 rename
// back). RollbackRedeploy must report the failure (the controller then
// says the previous version was NOT restored), leave a state the
// startup scan reports, never remove the previous version or a volume,
// and a later manual RollbackApp must restore the old version.
func TestRollbackRedeployFailureAtEachStep(t *testing.T) {
	tests := []struct {
		name      string
		fail      string
		wantErr   string
		wantState string
	}{
		{name: "R1 remove candidate", fail: "remove", wantErr: "remove new container", wantState: RedeployStateCandidateRunning},
		{name: "R2 start previous", fail: "start", wantErr: "start previous container", wantState: RedeployStateStopped},
		{name: "R3 rename back", fail: "rename", wantErr: "rename previous container", wantState: RedeployStateRenamed},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newRedeployFixture(t, nil)
			h, err := f.m.BeginRedeploy(f.ctx, f.spec, f.reports)
			if err != nil {
				t.Fatalf("BeginRedeploy: %v", err)
			}

			f.re.mu.Lock()
			f.re.fail[tt.fail] = http.StatusInternalServerError
			f.re.mu.Unlock()

			f.events = nil
			err = f.m.RollbackRedeploy(f.ctx, h, f.reports)
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("RollbackRedeploy = %v, want an error containing %q", err, tt.wantErr)
			}
			for _, m := range rdMessages(f.events) {
				if strings.Contains(m, "Previous version restored") {
					t.Errorf("failed rollback reported %q", m)
				}
			}

			f.re.mu.Lock()
			f.re.fail = map[string]int{}
			f.re.mu.Unlock()

			got, err := f.m.IncompleteRedeploys(f.ctx)
			if err != nil || len(got) != 1 || got[0].State != tt.wantState || got[0].PreviousID != f.oldID {
				t.Fatalf("IncompleteRedeploys = %+v, %v; want %s in %s", got, err, rdApp, tt.wantState)
			}

			result, err := f.m.RollbackApp(f.ctx, rdApp)
			if err != nil {
				t.Fatalf("manual RollbackApp: %v", err)
			}
			if result.ContainerID != f.oldID {
				t.Errorf("RollbackApp restored %s, want %s", result.ContainerID, f.oldID)
			}
			f.requireRestored(true)

			// Only the candidate is ever removed (force, never volumes).
			for _, r := range containerRemovals(f.engine) {
				if r.ref != h.CandidateID || r.v != "" || r.force != "1" {
					t.Errorf("removal %+v, want only the candidate %s with force and without v", r, h.CandidateID)
				}
			}
			assertRedeployInvariants(t, f.engine, f.re, f.oldID, false)
		})
	}
}

// TestShutdownDuringGateLeavesScannableState models SIGTERM while the
// candidate is in the readiness gate: the request context is canceled,
// the controller rolls back on a detached context, and the process may
// die (drain and handler-exit bounds) after any rollback step. The
// state left behind is the one IncompleteRedeploys reports and
// RollbackApp recovers.
func TestShutdownDuringGateLeavesScannableState(t *testing.T) {
	tests := []struct {
		name string
		// killAfter is the number of rollback mutations that complete
		// before the process dies; -1 means the rollback completes.
		killAfter int
		wantState string // "" means restored
	}{
		{name: "killed before R1", killAfter: 0, wantState: RedeployStateCandidateRunning},
		{name: "killed after R1", killAfter: 1, wantState: RedeployStateStopped},
		{name: "killed after R2", killAfter: 2, wantState: RedeployStateRenamed},
		{name: "rollback completes", killAfter: -1},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newRedeployFixture(t, nil)
			h, err := f.m.BeginRedeploy(f.ctx, f.spec, f.reports)
			if err != nil {
				t.Fatalf("BeginRedeploy: %v", err)
			}

			// SIGTERM: the drain timed out and the connection closed.
			f.cancel()

			f.re.mu.Lock()
			switch {
			case tt.killAfter == 0:
				f.re.crashed = true
			case tt.killAfter > 0:
				f.re.crashAfter = f.re.mutations + tt.killAfter
			}
			f.re.mu.Unlock()

			err = f.m.RollbackRedeploy(f.ctx, h, f.reports)
			if tt.wantState == "" {
				if err != nil {
					t.Fatalf("RollbackRedeploy on a canceled request context: %v", err)
				}
				f.requireRestored(true)
				assertRedeployInvariants(t, f.engine, f.re, f.oldID, false)
				return
			}
			if err == nil {
				t.Fatal("RollbackRedeploy succeeded through the kill")
			}

			// The next controller start scans the daemon.
			f.re.uncrash()
			ctx := t.Context()
			got, err := f.m.IncompleteRedeploys(ctx)
			if err != nil || len(got) != 1 || got[0].State != tt.wantState || got[0].PreviousID != f.oldID {
				t.Fatalf("IncompleteRedeploys = %+v, %v; want %s in %s", got, err, rdApp, tt.wantState)
			}
			if _, err := f.m.RollbackApp(ctx, rdApp); err != nil {
				t.Fatalf("RollbackApp: %v", err)
			}
			f.requireRestored(true)
			assertRedeployInvariants(t, f.engine, f.re, f.oldID, false)
		})
	}
}
