package docker

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/client"
)

// Redeploy by recreate-with-rollback (docs/adr/0009-redeploy-rollback.md).
//
// N is the application name <name>, P is <name>_previous. The forward
// path renames the current container to P (F3), stops it (F4), creates
// and starts the candidate as N (F5, F6), and leaves the readiness gate
// (F7) to the caller, which then calls CommitRedeploy (F8) or
// RollbackRedeploy (R1-R3). Every mutation addresses a container by
// its inspected ID, and no volume is ever removed.

const (
	// previousSuffix is appended to the application name while a
	// redeploy keeps the previous version. App names cannot contain an
	// underscore, so <name>_previous never collides with an app.
	previousSuffix = "_previous"

	// redeployCleanupTimeout bounds commit and rollback, which run on a
	// context detached from the request so a disconnect cannot stop them
	// halfway. The F3 rename and F4 stop use the same bound, so their
	// outcome is always known.
	redeployCleanupTimeout = 60 * time.Second

	// defaultStopSettleTimeout bounds how long a rollback waits for a
	// stop that failed but may still be in progress to finish, before it
	// decides whether the previous version must be started again.
	defaultStopSettleTimeout = 15 * time.Second
)

// Rollback outcomes reported by RedeployError and the NDJSON "rollback"
// field. RollbackNotNeeded is never sent to clients.
const (
	RollbackRestored  = "restored"
	RollbackFailed    = "failed"
	RollbackNotNeeded = "not_needed"
)

// Redeploy stages reported by RedeployError.
const (
	RedeployStagePrecondition = "precondition"
	RedeployStagePrepare      = "prepare"
	RedeployStageRename       = "rename"
	RedeployStageStop         = "stop"
	RedeployStageContainer    = "container"
)

// previousNamePattern matches the exact Docker name of a previous
// version, capturing the application name.
var previousNamePattern = regexp.MustCompile(`^/([a-z][a-z0-9-]{0,39})_previous$`)

// previousName returns <app>_previous.
func previousName(app string) string {
	return app + previousSuffix
}

// AppNameForReference returns the application a lifecycle reference
// addresses: ref itself when it is a valid app name, or <app> for
// <app>_previous. Container IDs longer than an app name report false.
func AppNameForReference(ref string) (string, bool) {
	if appNamePattern.MatchString(ref) {
		return ref, true
	}
	if app, ok := strings.CutSuffix(ref, previousSuffix); ok && appNamePattern.MatchString(app) {
		return app, true
	}
	return "", false
}

// RedeployHandle records what BeginRedeploy changed, so the caller can
// commit or roll back. IDs are full container IDs.
type RedeployHandle struct {
	App                string
	CandidateID        string
	CandidateDeployID  string
	PreviousID         string
	PreviousDeployID   string
	PreviousWasRunning bool

	// stopAttempted records that F4 sent a stop, so a rollback that finds
	// the previous version still running waits for that stop to settle.
	stopAttempted bool
}

// RedeployError is returned by BeginRedeploy. Rollback is
// RollbackNotNeeded when nothing was changed (or a change was undone
// before anything else happened), RollbackRestored when the previous
// version was restored, and RollbackFailed when it was not, so manual
// action is needed. errors.Is reaches the wrapped sentinels.
type RedeployError struct {
	Stage    string
	Rollback string
	Err      error
}

func (e *RedeployError) Error() string {
	return fmt.Sprintf("redeploy %s (rollback %s): %v", e.Stage, e.Rollback, e.Err)
}

func (e *RedeployError) Unwrap() error {
	return e.Err
}

// RollbackResult reports a manual rollback. It is also returned with an
// error after a partial change.
type RollbackResult struct {
	App string
	// ContainerID is the restored previous container, now named <app>.
	ContainerID string
	// RemovedContainerID is the removed candidate; empty when there was
	// none.
	RemovedContainerID string
	// Changed reports that at least one container was changed, so the
	// proxy must be reconciled even when an error is returned.
	Changed bool
}

// Reasons a manual rollback refuses to touch the container named
// <app>. The vocabulary is fixed.
const (
	RollbackRefusedCurrentUnmanaged   = "current_unmanaged"
	RollbackRefusedNoDistinctDeployID = "no_distinct_deploy_id"
	RollbackRefusedBothRunning        = "both_running"
)

// RollbackRefusedError reports that RollbackApp changed nothing because
// the container named <app> is not a candidate it may remove. It
// matches ErrConflict.
type RollbackRefusedError struct {
	Reason string
}

func (e *RollbackRefusedError) Error() string {
	return fmt.Sprintf("%v: rollback refused (%s); nothing changed", ErrConflict, e.Reason)
}

func (e *RollbackRefusedError) Unwrap() error {
	return ErrConflict
}

// Incomplete redeploy states (ADR-0009, States).
const (
	RedeployStateRenamed          = "D2" // P running, no N
	RedeployStateStopped          = "D3" // P stopped, no N
	RedeployStateCandidateCreated = "D4" // P stopped, N created
	RedeployStateCandidateRunning = "D5" // P stopped, N running
	RedeployStateCandidateFailed  = "D6" // P stopped, N exited or restarting
	RedeployStateAnomaly          = "D7" // changed outside Atlas
)

// IncompleteRedeploy describes an Atlas-managed <app>_previous found in
// Docker.
type IncompleteRedeploy struct {
	App         string
	State       string
	PreviousID  string
	CandidateID string // empty when there is no <app>
}

// detachedCleanupContext returns a context that keeps ctx's values but
// not its cancellation, bounded by redeployCleanupTimeout.
func detachedCleanupContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), redeployCleanupTimeout)
}

// ownsApp reports whether c belongs to app: Atlas-managed, atlas.app
// equal to app or absent (pre-M7), and named exactly <app> or
// <app>_previous.
func ownsApp(c container.InspectResponse, app string) bool {
	if c.ID == "" || c.Config == nil {
		return false
	}
	labels := c.Config.Labels
	if labels[labelManaged] != "true" {
		return false
	}
	if owner := labels[labelApp]; owner != "" && owner != app {
		return false
	}
	return c.Name == "/"+app || c.Name == "/"+previousName(app)
}

// inspectContainer inspects ref. found is false for NotFound.
func (m *Manager) inspectContainer(ctx context.Context, ref string) (container.InspectResponse, bool, error) {
	result, err := m.client.ContainerInspect(ctx, ref, client.ContainerInspectOptions{})
	if err != nil {
		if errdefs.IsNotFound(err) {
			return container.InspectResponse{}, false, nil
		}
		return container.InspectResponse{}, false, fmt.Errorf("inspect container %q: %w", ref, err)
	}
	return result.Container, true, nil
}

// refuseManagedPrevious returns an ErrPreviousExists conflict when an
// Atlas-managed <app>_previous exists.
func (m *Manager) refuseManagedPrevious(ctx context.Context, app string) error {
	prev, found, err := m.inspectContainer(ctx, previousName(app))
	if err != nil {
		return fmt.Errorf("check previous version: %w", err)
	}
	if found && prev.Config != nil && prev.Config.Labels[labelManaged] == "true" {
		return fmt.Errorf("%w: %w: application %s", ErrConflict, ErrPreviousExists, app)
	}
	return nil
}

// anonymousVolumeTargets returns the destinations of volumes mounted in
// c that were not requested by name: image-declared (anonymous)
// volumes, whose data a recreated container would not get.
func anonymousVolumeTargets(c container.InspectResponse) []string {
	declared := make(map[string]bool)
	if c.HostConfig != nil {
		for _, m := range c.HostConfig.Mounts {
			declared[m.Target] = true
		}
		for _, bind := range c.HostConfig.Binds {
			parts := strings.Split(bind, ":")
			if len(parts) >= 2 {
				declared[parts[1]] = true
			}
		}
	}

	var anonymous []string
	for _, mp := range c.Mounts {
		if mp.Type == mount.TypeVolume && !declared[mp.Destination] {
			anonymous = append(anonymous, mp.Destination)
		}
	}
	sort.Strings(anonymous)
	return anonymous
}

// BeginRedeploy runs F1-F6: it checks the preconditions, prepares the
// image, network and volumes, renames the current container to
// <name>_previous, stops it, and creates and starts the candidate as
// <name>. The caller must then gate on readiness and call
// CommitRedeploy or RollbackRedeploy with the returned handle.
//
// Nothing is reported before the preconditions pass, so a caller can
// still answer with a plain HTTP status. A failure after the rename
// rolls back at once (on a detached context); the *RedeployError says
// whether the previous version was restored.
func (m *Manager) BeginRedeploy(
	ctx context.Context,
	spec DeploySpec,
	reporter ProgressReporter,
) (RedeployHandle, error) {
	fail := func(stage, rollback string, err error) error {
		return &RedeployError{Stage: stage, Rollback: rollback, Err: err}
	}

	// F1: preconditions. Nothing has changed yet.
	if err := spec.Validate(); err != nil {
		return RedeployHandle{}, fail(RedeployStagePrecondition, RollbackNotNeeded,
			fmt.Errorf("invalid deployment: %w", err))
	}

	h, err := m.redeployPreconditions(ctx, spec.Name)
	if err != nil {
		return RedeployHandle{}, fail(RedeployStagePrecondition, RollbackNotNeeded, err)
	}

	candidateDeployID, err := newDeployID()
	if err != nil {
		return RedeployHandle{}, fail(RedeployStagePrecondition, RollbackNotNeeded, err)
	}
	h.CandidateDeployID = candidateDeployID

	reportProgress(reporter, "redeploy", "Redeploying application: "+spec.Name)

	// F2: prepare. Nothing has changed yet.
	if err := m.prepareDeploy(ctx, spec, reporter); err != nil {
		return h, fail(RedeployStagePrepare, RollbackNotNeeded, err)
	}
	if err := ctx.Err(); err != nil {
		return h, fail(RedeployStagePrepare, RollbackNotNeeded, err)
	}

	// F3: rename the current container to <name>_previous (first
	// mutation). It runs on a detached, bounded context so a canceled
	// request cannot leave its outcome unknown.
	reportProgress(reporter, "redeploy", "Keeping current version as "+previousName(spec.Name))
	if err := m.renamePrevious(ctx, h); err != nil {
		return h, err
	}

	// rollback undoes F3-F6 after a later failure.
	rollback := func(stage string, cause error) error {
		if rbErr := m.RollbackRedeploy(ctx, h, reporter); rbErr != nil {
			return fail(stage, RollbackFailed, errors.Join(cause, fmt.Errorf("rollback: %w", rbErr)))
		}
		return fail(stage, RollbackRestored, cause)
	}

	if err := ctx.Err(); err != nil {
		return h, rollback(RedeployStageRename, err)
	}

	// F4: stop the previous version so the candidate can bind the host
	// port and is the only writer of the volumes. The stop also runs on a
	// detached, bounded context: a stop abandoned by a canceled request
	// would keep going in the daemon after the rollback had decided the
	// previous version was still running.
	if h.PreviousWasRunning {
		reportProgress(reporter, "redeploy", "Stopping current version: "+spec.Name)
		h.stopAttempted = true
		stopCtx, cancel := detachedCleanupContext(ctx)
		_, err := m.client.ContainerStop(stopCtx, h.PreviousID, client.ContainerStopOptions{})
		cancel()
		if err != nil {
			return h, rollback(RedeployStageStop, fmt.Errorf("stop current container: %w", err))
		}
		if err := ctx.Err(); err != nil {
			return h, rollback(RedeployStageStop, err)
		}
	}

	// F5 and F6: create the candidate with a new nonce and start it. A
	// failed create or start removes the candidate itself.
	candidateID, err := m.createAndStartApp(ctx, spec, h.CandidateDeployID, reporter)
	if err != nil {
		return h, rollback(RedeployStageContainer, err)
	}
	h.CandidateID = candidateID

	return h, nil
}

// redeployPreconditions checks F1 and returns a handle describing the
// current container: <name> must exist under its exact name and belong
// to the app, <name>_previous must not exist, and the current container
// must not keep data in anonymous volumes.
func (m *Manager) redeployPreconditions(ctx context.Context, app string) (RedeployHandle, error) {
	current, found, err := m.inspectContainer(ctx, app)
	if err != nil {
		return RedeployHandle{}, fmt.Errorf("check existing application: %w", err)
	}

	prev, prevFound, err := m.inspectContainer(ctx, previousName(app))
	if err != nil {
		return RedeployHandle{}, fmt.Errorf("check previous version: %w", err)
	}
	if prevFound {
		if !ownsApp(prev, app) {
			return RedeployHandle{}, fmt.Errorf("%w: %w: application %s", ErrConflict, ErrPreviousUnmanaged, app)
		}
		return RedeployHandle{}, fmt.Errorf("%w: %w: application %s", ErrConflict, ErrPreviousExists, app)
	}

	// Docker also resolves a reference by ID prefix; only the exact
	// name is the application.
	if !found || current.Name != "/"+app {
		return RedeployHandle{}, fmt.Errorf("%w: %q", ErrNotFound, app)
	}
	if !ownsApp(current, app) {
		return RedeployHandle{}, ErrUnmanaged
	}
	if current.State == nil {
		return RedeployHandle{}, fmt.Errorf("container state unavailable")
	}
	if targets := anonymousVolumeTargets(current); len(targets) > 0 {
		return RedeployHandle{}, fmt.Errorf("%w: %w: %s", ErrConflict, ErrAnonymousVolume, strings.Join(targets, ", "))
	}

	return RedeployHandle{
		App:                app,
		PreviousID:         current.ID,
		PreviousDeployID:   current.Config.Labels[labelDeployID],
		PreviousWasRunning: current.State.Running,
	}, nil
}

// renamePrevious runs F3. A conflict means <name>_previous appeared
// meanwhile; nothing changed. Any other failure leaves the result
// uncertain, so the container is inspected on a detached context and
// renamed back if the rename did happen.
func (m *Manager) renamePrevious(ctx context.Context, h RedeployHandle) error {
	renameCtx, cancelRename := detachedCleanupContext(ctx)
	_, err := m.client.ContainerRename(renameCtx, h.PreviousID, client.ContainerRenameOptions{NewName: previousName(h.App)})
	cancelRename()
	if err == nil {
		return nil
	}

	if errdefs.IsConflict(err) {
		return &RedeployError{
			Stage:    RedeployStageRename,
			Rollback: RollbackNotNeeded,
			Err:      fmt.Errorf("%w: %w: rename current container: %w", ErrConflict, ErrPreviousExists, err),
		}
	}

	cause := fmt.Errorf("rename current container: %w", err)

	cleanupCtx, cancel := detachedCleanupContext(ctx)
	defer cancel()

	c, found, inspectErr := m.inspectContainer(cleanupCtx, h.PreviousID)
	switch {
	case inspectErr != nil:
		return &RedeployError{Stage: RedeployStageRename, Rollback: RollbackFailed,
			Err: errors.Join(cause, fmt.Errorf("rollback: %w", inspectErr))}
	case !found:
		return &RedeployError{Stage: RedeployStageRename, Rollback: RollbackFailed,
			Err: errors.Join(cause, errors.New("rollback: current container disappeared"))}
	case c.Name == "/"+h.App:
		// The rename did not happen.
		return &RedeployError{Stage: RedeployStageRename, Rollback: RollbackNotNeeded, Err: cause}
	case c.Name == "/"+previousName(h.App) && ownsApp(c, h.App):
		if _, err := m.client.ContainerRename(cleanupCtx, c.ID, client.ContainerRenameOptions{NewName: h.App}); err != nil {
			return &RedeployError{Stage: RedeployStageRename, Rollback: RollbackFailed,
				Err: errors.Join(cause, fmt.Errorf("rollback: rename back: %w", err))}
		}
		return &RedeployError{Stage: RedeployStageRename, Rollback: RollbackRestored, Err: cause}
	default:
		return &RedeployError{Stage: RedeployStageRename, Rollback: RollbackFailed,
			Err: errors.Join(cause, fmt.Errorf("%w: rollback: current container changed outside Atlas", ErrConflict))}
	}
}

// validHandle rejects a handle that BeginRedeploy cannot have returned.
func validHandle(h RedeployHandle) error {
	if !appNamePattern.MatchString(h.App) || h.PreviousID == "" {
		return errors.New("invalid redeploy handle")
	}
	return nil
}

// CommitRedeploy runs F8 after the candidate passed the readiness gate:
// it removes the previous container (never its volumes) after checking
// that it is still the one BeginRedeploy renamed and that it is
// stopped. A previous container that is already gone counts as done.
// It runs on a detached, bounded context.
func (m *Manager) CommitRedeploy(ctx context.Context, h RedeployHandle) error {
	if err := validHandle(h); err != nil {
		return err
	}

	ctx, cancel := detachedCleanupContext(ctx)
	defer cancel()

	prev, found, err := m.inspectContainer(ctx, h.PreviousID)
	if err != nil {
		return fmt.Errorf("inspect previous container: %w", err)
	}
	if !found {
		return nil
	}

	if prev.ID != h.PreviousID ||
		prev.Name != "/"+previousName(h.App) ||
		!ownsApp(prev, h.App) ||
		prev.Config.Labels[labelDeployID] != h.PreviousDeployID {
		return fmt.Errorf("%w: previous container changed; not removed", ErrConflict)
	}
	if prev.State == nil || prev.State.Running {
		return fmt.Errorf("%w: previous container is running; not removed", ErrConflict)
	}

	if _, err := m.client.ContainerRemove(ctx, prev.ID, client.ContainerRemoveOptions{
		Force:         false,
		RemoveVolumes: false,
	}); err != nil && !errdefs.IsNotFound(err) {
		return fmt.Errorf("remove previous container: %w", err)
	}

	return nil
}

// RollbackRedeploy runs R1-R3: it removes the candidate (only if it
// carries this redeploy's nonce), starts the previous container if it
// was running before, and renames it back to <name>. It runs on a
// detached, bounded context; nil means the previous version is
// restored.
func (m *Manager) RollbackRedeploy(
	ctx context.Context,
	h RedeployHandle,
	reporter ProgressReporter,
) error {
	if err := validHandle(h); err != nil {
		return err
	}

	ctx, cancel := detachedCleanupContext(ctx)
	defer cancel()

	// R1.
	reportProgress(reporter, "rollback", "Removing new version: "+h.App)
	if err := m.removeCandidate(ctx, h); err != nil {
		return fmt.Errorf("remove new container: %w", err)
	}

	// R2 and R3.
	if err := m.restorePrevious(ctx, h, reporter); err != nil {
		return err
	}

	reportProgress(reporter, "rollback", "Previous version restored: "+h.App)
	return nil
}

// removeCandidate runs R1. With a known candidate ID it inspects that
// ID; otherwise (the create failed) it inspects <name> and touches it
// only if it carries this redeploy's nonce. NotFound counts as done.
func (m *Manager) removeCandidate(ctx context.Context, h RedeployHandle) error {
	byName := h.CandidateID == ""
	ref := h.CandidateID
	if byName {
		ref = h.App
	}

	c, found, err := m.inspectContainer(ctx, ref)
	if err != nil {
		return err
	}
	if !found {
		return nil
	}

	ours := c.ID != "" &&
		c.Name == "/"+h.App &&
		c.Config != nil &&
		c.Config.Labels[labelManaged] == "true" &&
		h.CandidateDeployID != "" &&
		c.Config.Labels[labelDeployID] == h.CandidateDeployID
	if !ours {
		if byName {
			// Someone else's container (or an ID-prefix match): never
			// touched. Renaming back then fails with a conflict.
			return nil
		}
		return fmt.Errorf("%w: new container changed; not removed", ErrConflict)
	}

	if _, err := m.client.ContainerRemove(ctx, c.ID, client.ContainerRemoveOptions{
		Force:         true,
		RemoveVolumes: false,
	}); err != nil && !errdefs.IsNotFound(err) {
		return fmt.Errorf("remove container %s: %w", c.ID, err)
	}
	return nil
}

// restorePrevious runs R2 and R3 on the previous container, by ID.
func (m *Manager) restorePrevious(ctx context.Context, h RedeployHandle, reporter ProgressReporter) error {
	prev, found, err := m.inspectContainer(ctx, h.PreviousID)
	if err != nil {
		return fmt.Errorf("inspect previous container: %w", err)
	}
	if !found {
		return errors.New("previous container no longer exists")
	}
	if prev.ID != h.PreviousID || !ownsApp(prev, h.App) || prev.State == nil {
		return fmt.Errorf("%w: previous container changed outside Atlas", ErrConflict)
	}

	// R2. A failed F4 stop may still be in progress in the daemon; wait
	// for it to settle so a version about to exit is started again.
	if h.PreviousWasRunning && prev.State.Running && h.stopAttempted {
		if prev, err = m.waitStopSettled(ctx, prev); err != nil {
			return err
		}
	}
	if h.PreviousWasRunning && !prev.State.Running {
		reportProgress(reporter, "rollback", "Starting previous version: "+h.App)
		if _, err := m.client.ContainerStart(ctx, prev.ID, client.ContainerStartOptions{}); err != nil {
			return fmt.Errorf("start previous container: %w", err)
		}
	}

	// R3.
	if prev.Name == "/"+previousName(h.App) {
		reportProgress(reporter, "rollback", "Restoring container name: "+h.App)
		if _, err := m.client.ContainerRename(ctx, prev.ID, client.ContainerRenameOptions{NewName: h.App}); err != nil {
			return fmt.Errorf("rename previous container: %w", err)
		}
	}

	return nil
}

// stopSettleTimeout returns the configured settle bound.
func (m *Manager) stopSettleTimeout() time.Duration {
	if m.stopSettle > 0 {
		return m.stopSettle
	}
	return defaultStopSettleTimeout
}

// waitStopSettled re-inspects c (by ID) until it is no longer running
// or the settle bound passes, and returns the last inspection. A
// container that keeps running is taken to have survived the stop.
func (m *Manager) waitStopSettled(ctx context.Context, c container.InspectResponse) (container.InspectResponse, error) {
	settle := m.stopSettleTimeout()
	poll := min(250*time.Millisecond, settle/5)
	deadline := time.Now().Add(settle)

	for c.State != nil && c.State.Running && time.Now().Before(deadline) {
		timer := time.NewTimer(poll)
		select {
		case <-ctx.Done():
			timer.Stop()
			return c, fmt.Errorf("wait for previous container to stop: %w", ctx.Err())
		case <-timer.C:
		}

		next, found, err := m.inspectContainer(ctx, c.ID)
		if err != nil {
			return c, fmt.Errorf("inspect previous container: %w", err)
		}
		if !found {
			return c, errors.New("previous container no longer exists")
		}
		if next.ID != c.ID || next.State == nil {
			return c, fmt.Errorf("%w: previous container changed outside Atlas", ErrConflict)
		}
		c = next
	}
	return c, nil
}

// RollbackApp restores <app>_previous as <app> after an incomplete
// redeploy (states D2-D6). A container named <app> is removed only if
// it is Atlas-managed, belongs to the app, and carries a deploy ID that
// differs from the previous version's; otherwise nothing is changed and
// an ErrConflict is returned. The previous version is then started and
// renamed back. It runs on a detached, bounded context.
func (m *Manager) RollbackApp(ctx context.Context, app string) (RollbackResult, error) {
	if !appNamePattern.MatchString(app) {
		return RollbackResult{}, fmt.Errorf("%w: %q", ErrNoPreviousVersion, app)
	}

	ctx, cancel := detachedCleanupContext(ctx)
	defer cancel()

	prev, found, err := m.inspectContainer(ctx, previousName(app))
	if err != nil {
		return RollbackResult{}, fmt.Errorf("check previous version: %w", err)
	}
	if !found || prev.Name != "/"+previousName(app) {
		return RollbackResult{}, fmt.Errorf("%w: %q", ErrNoPreviousVersion, app)
	}
	if !ownsApp(prev, app) || prev.State == nil {
		return RollbackResult{}, fmt.Errorf("%w: %w: %s", ErrConflict, ErrPreviousUnmanaged, app)
	}

	result := RollbackResult{App: app, ContainerID: prev.ID}
	refuse := func(reason string) (RollbackResult, error) {
		return RollbackResult{}, &RollbackRefusedError{Reason: reason}
	}

	candidate, found, err := m.inspectContainer(ctx, app)
	if err != nil {
		return RollbackResult{}, fmt.Errorf("check current container: %w", err)
	}
	if found && candidate.Name == "/"+app {
		candidateNonce := ""
		if candidate.Config != nil {
			candidateNonce = candidate.Config.Labels[labelDeployID]
		}
		switch {
		case !ownsApp(candidate, app) || candidate.State == nil:
			return refuse(RollbackRefusedCurrentUnmanaged)
		case candidateNonce == "" || candidateNonce == prev.Config.Labels[labelDeployID]:
			return refuse(RollbackRefusedNoDistinctDeployID)
		case prev.State.Running:
			return refuse(RollbackRefusedBothRunning)
		}

		if _, err := m.client.ContainerRemove(ctx, candidate.ID, client.ContainerRemoveOptions{
			Force:         true,
			RemoveVolumes: false,
		}); err != nil && !errdefs.IsNotFound(err) {
			return RollbackResult{}, fmt.Errorf("remove new container: %w", err)
		}
		result.RemovedContainerID = candidate.ID
		result.Changed = true
	}

	if !prev.State.Running {
		if _, err := m.client.ContainerStart(ctx, prev.ID, client.ContainerStartOptions{}); err != nil {
			return result, fmt.Errorf("start previous container: %w", err)
		}
		result.Changed = true
	}

	if _, err := m.client.ContainerRename(ctx, prev.ID, client.ContainerRenameOptions{NewName: app}); err != nil {
		return result, fmt.Errorf("rename previous container: %w", err)
	}
	result.Changed = true

	return result, nil
}

// IncompleteRedeploys lists every Atlas-managed <app>_previous and the
// state it is in. It only reads.
func (m *Manager) IncompleteRedeploys(ctx context.Context) ([]IncompleteRedeploy, error) {
	listed, err := m.client.ContainerList(ctx, client.ContainerListOptions{All: true})
	if err != nil {
		return nil, fmt.Errorf("list Docker containers: %w", err)
	}

	byName := make(map[string]container.Summary, len(listed.Items))
	for _, c := range listed.Items {
		for _, name := range c.Names {
			byName[name] = c
		}
	}

	found := make([]IncompleteRedeploy, 0)
	for _, prev := range listed.Items {
		if prev.Labels[labelManaged] != "true" {
			continue
		}
		app := ""
		for _, name := range prev.Names {
			if match := previousNamePattern.FindStringSubmatch(name); match != nil {
				app = match[1]
			}
		}
		if app == "" {
			continue
		}

		entry := IncompleteRedeploy{App: app, PreviousID: prev.ID}
		candidate, hasCandidate := byName["/"+app]
		if hasCandidate {
			entry.CandidateID = candidate.ID
		}
		entry.State = redeployState(app, prev, candidate, hasCandidate)
		found = append(found, entry)
	}

	sort.Slice(found, func(i, j int) bool { return found[i].App < found[j].App })
	return found, nil
}

// redeployState derives the ADR-0009 state from list summaries.
func redeployState(app string, prev, candidate container.Summary, hasCandidate bool) string {
	if owner := prev.Labels[labelApp]; owner != "" && owner != app {
		return RedeployStateAnomaly
	}
	prevRunning := prev.State == container.StateRunning ||
		prev.State == container.StateRestarting ||
		prev.State == container.StatePaused

	if !hasCandidate {
		if prevRunning {
			return RedeployStateRenamed
		}
		return RedeployStateStopped
	}

	nonce := candidate.Labels[labelDeployID]
	if prevRunning ||
		candidate.Labels[labelManaged] != "true" ||
		(candidate.Labels[labelApp] != "" && candidate.Labels[labelApp] != app) ||
		nonce == "" || nonce == prev.Labels[labelDeployID] {
		return RedeployStateAnomaly
	}

	switch candidate.State {
	case container.StateCreated:
		return RedeployStateCandidateCreated
	case container.StateRunning, container.StatePaused:
		return RedeployStateCandidateRunning
	default:
		return RedeployStateCandidateFailed
	}
}
