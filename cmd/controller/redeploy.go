package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	atlasdocker "github.com/rizkyagungnurbaskoro/atlas/internal/docker"
)

// Redeploy and rollback (docs/adr/0009-redeploy-rollback.md).

// RedeployAppManager replaces an application with recreate-with-rollback
// and recovers incomplete redeploys.
type RedeployAppManager interface {
	BeginRedeploy(ctx context.Context, spec atlasdocker.DeploySpec, reporter atlasdocker.ProgressReporter) (atlasdocker.RedeployHandle, error)
	CommitRedeploy(ctx context.Context, h atlasdocker.RedeployHandle) error
	RollbackRedeploy(ctx context.Context, h atlasdocker.RedeployHandle, reporter atlasdocker.ProgressReporter) error
	RollbackApp(ctx context.Context, app string) (atlasdocker.RollbackResult, error)
	IncompleteRedeploys(ctx context.Context) ([]atlasdocker.IncompleteRedeploy, error)
}

var _ RedeployAppManager = (*atlasdocker.Manager)(nil)

const (
	// redeployTimeout bounds the forward path and the readiness gate,
	// like a deploy. Commit and rollback run on their own detached,
	// bounded contexts in the manager.
	redeployTimeout = 5 * time.Minute

	// rollbackRequestTimeout bounds a manual rollback.
	rollbackRequestTimeout = 90 * time.Second

	// incompleteRedeployScanTimeout bounds the startup scan.
	incompleteRedeployScanTimeout = 30 * time.Second

	// Fixed client-facing messages.
	msgAppBusy        = "Application operation in progress"
	msgPreviousExists = "Application has a previous version from an incomplete redeploy; roll it back or delete it first"
	msgAnonymousVol   = "Previous version stores data in an anonymous volume; add a named volume for that path before redeploying"
	msgNoPrevious     = "No previous version to roll back to"
	msgPreviousByName = "A previous version can only be managed by its <name>_previous name"
	// msgShuttingDown refuses a redeploy that arrives during shutdown.
	msgShuttingDown = "Controller is shutting down; retry after it restarts"
	// msgRedeployShutdown ends a redeploy that shutdown canceled before
	// it changed anything.
	msgRedeployShutdown = "Redeploy canceled: the controller is shutting down; nothing changed"
	// msgShutdownRollback reports a readiness gate canceled by shutdown.
	msgShutdownRollback = "Controller is shutting down; rolling back"
	// msgPreviousUnmanagedGeneric is used where the app name is unknown.
	msgPreviousUnmanagedGeneric = "A container named <name>_previous exists that Atlas does not manage; resolve it manually"
	// msgTwoVersionsGeneric is used where the app name is unknown.
	msgTwoVersionsGeneric = "Starting this container would run two versions of the application; nothing changed; " +
		"restore the previous version with: atlas apps rollback <name> --yes"
)

// Fixed messages that name the application. app must be a validated
// application name.
func msgPreviousUnmanaged(app string) string {
	return "A container named " + app + "_previous exists that Atlas does not manage; resolve it manually"
}

// msgTwoVersions names the application in the ErrTwoVersions message.
func msgTwoVersions(app string) string {
	return "Starting this container would run two versions of " + app + "; nothing changed; " +
		"restore the previous version with: atlas apps rollback " + app + " --yes"
}

// writeLifecycleError is writeAppError with the ErrTwoVersions message
// naming app, the validated application whose lock is held ("" when
// unknown).
func writeLifecycleError(w http.ResponseWriter, app string, err error) {
	if app != "" && errors.Is(err, atlasdocker.ErrTwoVersions) {
		writeJSON(w, http.StatusConflict, map[string]string{"error": msgTwoVersions(app)})
		return
	}
	writeAppError(w, err)
}

// rollbackRefusedMessage maps a RollbackRefusedError reason to a fixed
// message.
func rollbackRefusedMessage(app, reason string) string {
	switch reason {
	case atlasdocker.RollbackRefusedCurrentUnmanaged:
		return "The container named " + app + " is not an Atlas-managed version of this application; nothing changed; resolve it manually"
	case atlasdocker.RollbackRefusedNoDistinctDeployID:
		return "The container named " + app + " has no deploy ID distinct from the previous version; nothing changed; resolve it manually"
	case atlasdocker.RollbackRefusedBothRunning:
		return "Both versions exist and the previous one is running; nothing changed; resolve it manually"
	default:
		return "Application state conflict"
	}
}

// writeRedeployAppError is writeAppError with messages that name the
// validated application where the rule needs it.
func writeRedeployAppError(w http.ResponseWriter, app string, err error) {
	var refused *atlasdocker.RollbackRefusedError
	switch {
	case errors.Is(err, atlasdocker.ErrPreviousUnmanaged):
		writeJSON(w, http.StatusConflict, map[string]string{"error": msgPreviousUnmanaged(app)})
	case errors.As(err, &refused):
		writeJSON(w, http.StatusConflict, map[string]string{"error": rollbackRefusedMessage(app, refused.Reason)})
	default:
		writeAppError(w, err)
	}
}

// appLocker serializes operations on one application within this
// process. It never blocks: a busy application is refused.
type appLocker struct {
	mu   sync.Mutex
	held map[string]struct{}
}

func newAppLocker() *appLocker {
	return &appLocker{held: make(map[string]struct{})}
}

// TryLock takes the lock for app and reports whether it was free.
func (l *appLocker) TryLock(app string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, busy := l.held[app]; busy {
		return false
	}
	l.held[app] = struct{}{}
	return true
}

// Unlock releases the lock for app.
func (l *appLocker) Unlock(app string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.held, app)
}

// lockedReference is a lifecycle reference whose application lock is
// held.
type lockedReference struct {
	// target is what the manager must act on: the reference itself when
	// it is an application name, otherwise the full container ID it
	// resolved to.
	target string
	// app is the locked application, or "" when the container's name is
	// not an application name (so no name-addressed operation can reach
	// it either).
	app    string
	unlock func()
}

// lockReference locks the application a lifecycle reference addresses
// and returns the reference to act on. An application name (<app> or
// <app>_previous) is locked directly. Any other reference (a full
// container ID or an ID prefix) is resolved first: the container's name
// selects the application to lock, and the operation then addresses the
// full ID, so an ID can never bypass the lock that name-addressed calls
// and redeploys take (ADR-0009, Concurrency). A name made only of hex
// digits is resolved too, because Docker also accepts it as an ID prefix;
// one shorter than a short ID must then resolve to the container of that
// name, otherwise it answers 404 (see resolvedAsNamed).
//
// It answers the request (409 busy, or the mapped resolution error) and
// returns false when the operation must not run.
func (l *appLocker) lockReference(ctx context.Context, w http.ResponseWriter, manager AppManager, ref string) (lockedReference, bool) {
	if app, ok := atlasdocker.AppNameForReference(ref); ok && !isHexReference(ref) {
		return l.lockApp(w, app, ref)
	}

	detail, err := manager.InspectApp(ctx, ref)
	if err == nil && (detail == nil || detail.ID == "") {
		err = errors.New("inspect returned no container ID")
	}
	if err == nil && !resolvedAsNamed(ref, detail.Name) {
		err = fmt.Errorf("%w: application %q", atlasdocker.ErrNotFound, ref)
	}
	if err != nil {
		log.Printf("failed to resolve container reference %q: %v", truncateForLog(ref), err)
		writeAppError(w, err)
		return lockedReference{}, false
	}

	app, ok := atlasdocker.AppNameForReference(strings.TrimPrefix(detail.Name, "/"))
	if !ok {
		return lockedReference{target: detail.ID, unlock: func() {}}, true
	}
	return l.lockApp(w, app, detail.ID)
}

// lockApp takes the lock for app, answering 409 when it is busy.
func (l *appLocker) lockApp(w http.ResponseWriter, app, target string) (lockedReference, bool) {
	if !l.TryLock(app) {
		writeAppBusy(w)
		return lockedReference{}, false
	}
	return lockedReference{target: target, app: app, unlock: func() { l.Unlock(app) }}, true
}

// minIDPrefixLength is the length of Docker's short container ID. A
// shorter hex reference that is also a valid app name is only ever taken
// as that app's name.
const minIDPrefixLength = 12

// isShortHexAppName reports whether ref is a valid app name made only of
// hex digits and shorter than a Docker short ID ("a", "be", "cafe").
// Docker resolves such a reference by ID prefix when no container has
// that name, which would reach another application.
func isShortHexAppName(ref string) bool {
	app, ok := atlasdocker.AppNameForReference(ref)
	return ok && app == ref && isHexReference(ref) && len(ref) < minIDPrefixLength
}

// resolvedAsNamed reports whether a reference resolved to the container
// name Docker returned (with its leading "/") as the caller meant it. A
// short hex app name must resolve to the container named <ref> or
// <ref>_previous; anything else is an ID-prefix match on another
// container. Every other reference is accepted as Docker resolved it.
func resolvedAsNamed(ref, name string) bool {
	if !isShortHexAppName(ref) {
		return true
	}
	return name == "/"+ref || name == "/"+ref+"_previous"
}

// isHexReference reports whether ref could be a container ID prefix.
func isHexReference(ref string) bool {
	if ref == "" {
		return false
	}
	for i := 0; i < len(ref); i++ {
		c := ref[i]
		if !('0' <= c && c <= '9') && !('a' <= c && c <= 'f') {
			return false
		}
	}
	return true
}

func writeAppBusy(w http.ResponseWriter) {
	writeJSON(w, http.StatusConflict, map[string]string{"error": msgAppBusy})
}

// decodeDeploySpec applies the deploy endpoints' input rules: at most
// 1 MiB, one JSON object, no unknown fields, a valid spec. It answers
// 400 and returns false otherwise.
func decodeDeploySpec(w http.ResponseWriter, r *http.Request) (atlasdocker.DeploySpec, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)

	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()

	var spec atlasdocker.DeploySpec
	if err := decoder.Decode(&spec); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON request"})
		return spec, false
	}

	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "request must contain one JSON object"})
		return spec, false
	}

	if err := spec.Validate(); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return spec, false
	}

	return spec, true
}

// ndjsonStream writes deploy events. The 200 header is sent with the
// first event, so a failure before any event can still be answered with
// a JSON error status. After a write error it stops and cancels the
// operation. It must only be used from the handler goroutine.
type ndjsonStream struct {
	w       http.ResponseWriter
	flusher http.Flusher
	encoder *json.Encoder
	cancel  context.CancelFunc
	started bool
	failed  bool
}

func newNDJSONStream(w http.ResponseWriter, flusher http.Flusher, cancel context.CancelFunc) *ndjsonStream {
	return &ndjsonStream{w: w, flusher: flusher, encoder: json.NewEncoder(w), cancel: cancel}
}

func (s *ndjsonStream) emit(event atlasdocker.DeployEvent) {
	if s.failed {
		return
	}
	if !s.started {
		s.w.Header().Set("Content-Type", "application/x-ndjson")
		s.w.Header().Set("Cache-Control", "no-cache")
		s.w.WriteHeader(http.StatusOK)
		s.started = true
	}
	if err := s.encoder.Encode(event); err != nil {
		log.Printf("failed to stream redeploy event: %v", err)
		s.failed = true
		s.cancel()
		return
	}
	s.flusher.Flush()
}

func (s *ndjsonStream) progress(stage, message string) {
	s.emit(atlasdocker.DeployEvent{Type: "progress", Stage: stage, Message: message})
}

// redeployErrorMessage maps a failure that changed nothing to a fixed
// client message.
func redeployErrorMessage(app string, err error) string {
	switch {
	case errors.Is(err, atlasdocker.ErrPreviousUnmanaged):
		return msgPreviousUnmanaged(app)
	case errors.Is(err, atlasdocker.ErrImageNotFound):
		return "Docker image not found in registry"
	case errors.Is(err, atlasdocker.ErrImagePullFailed):
		return "Failed to pull Docker image"
	case errors.Is(err, atlasdocker.ErrPreviousExists):
		return msgPreviousExists
	case errors.Is(err, atlasdocker.ErrAnonymousVolume):
		return msgAnonymousVol
	case errors.Is(err, atlasdocker.ErrVolumeNotOwned):
		return "Volume is not owned by this application"
	case errors.Is(err, atlasdocker.ErrConflict):
		return "Application state conflict"
	case errors.Is(err, context.DeadlineExceeded):
		return "Redeploy timed out"
	case errors.Is(err, context.Canceled):
		return "Redeploy canceled"
	default:
		return "Redeploy failed"
	}
}

// registerRedeployRoutes adds POST /redeploy/stream and
// POST /apps/{id}/rollback.
//
// stopping is canceled when the controller starts shutting down (drain
// start). A redeploy that has not committed is then canceled with cause
// errControllerShutdown, so it rolls back while the shutdown budget still
// has room for it, and new redeploys are refused with 503. A commit
// already under way completes, and a manual rollback is never canceled
// by it.
func registerRedeployRoutes(
	mux *http.ServeMux,
	manager AppManager,
	syncer *proxySyncer,
	locker *appLocker,
	reserved reservedHostPorts,
	stopping context.Context,
) {
	mux.HandleFunc("POST /redeploy/stream", func(w http.ResponseWriter, r *http.Request) {
		if manager == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "Docker manager unavailable"})
			return
		}
		redeployer, ok := manager.(RedeployAppManager)
		if !ok {
			writeJSON(w, http.StatusNotImplemented, map[string]string{"error": "redeploy unavailable"})
			return
		}

		spec, ok := decodeDeploySpec(w, r)
		if !ok || !reserved.allow(w, spec) {
			return
		}

		flusher, ok := w.(http.Flusher)
		if !ok {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "HTTP streaming unsupported"})
			return
		}

		if stopping.Err() != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": msgShuttingDown})
			return
		}

		if !locker.TryLock(spec.Name) {
			writeAppBusy(w)
			return
		}
		defer locker.Unlock(spec.Name)

		// The redeploy ends with the request, at its timeout, or when the
		// controller starts shutting down, whichever comes first. A
		// shutdown that begins after the check above still cancels it:
		// AfterFunc runs at once for a context that is already done.
		base, cancelCause := context.WithCancelCause(r.Context())
		defer cancelCause(nil)
		stop := context.AfterFunc(stopping, func() { cancelCause(errControllerShutdown) })
		defer stop()
		ctx, cancel := context.WithTimeout(base, redeployTimeout)
		defer cancel()

		run := &redeployRun{
			redeployer: redeployer,
			manager:    manager,
			syncer:     syncer,
			spec:       spec,
			reqCtx:     r.Context(),
			stream:     newNDJSONStream(w, flusher, cancel),
		}
		run.serve(ctx, w)
	})

	mux.HandleFunc("POST /apps/{id}/rollback", func(w http.ResponseWriter, r *http.Request) {
		if manager == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "Docker manager unavailable"})
			return
		}
		redeployer, ok := manager.(RedeployAppManager)
		if !ok {
			writeJSON(w, http.StatusNotImplemented, map[string]string{"error": "rollback unavailable"})
			return
		}

		app := r.PathValue("id")
		if name, ok := atlasdocker.AppNameForReference(app); !ok || name != app {
			writeAppError(w, atlasdocker.ErrNoPreviousVersion)
			return
		}

		if !locker.TryLock(app) {
			writeAppBusy(w)
			return
		}
		defer locker.Unlock(app)

		ctx, cancel := context.WithTimeout(r.Context(), rollbackRequestTimeout)
		defer cancel()

		result, err := redeployer.RollbackApp(ctx, app)
		if err != nil {
			log.Printf("failed to roll back application %q: %v", app, err)
			if result.Changed {
				// Containers changed before the failure: bring the routes
				// in line with what is running now.
				syncer.Trigger(r.Context(), "rollback")
			}
			writeRedeployAppError(w, app, err)
			return
		}

		// Report readiness (read-only, bounded), then reconcile proxy
		// routes after the change.
		checker, _ := readinessCheckerFor(manager)
		readiness := checkReadiness(r.Context(), checker, result.ContainerID, lifecycleReadinessOptions())

		proxySync := syncer.Trigger(r.Context(), "rollback")

		writeJSON(w, http.StatusOK, map[string]string{
			"status":               "rolled_back",
			"container_id":         result.ContainerID,
			"removed_container_id": result.RemovedContainerID,
			"proxy_sync":           string(proxySync),
			"readiness":            string(readiness.Status),
			"readiness_reason":     readiness.Reason,
		})
	})
}

// redeployRun is one POST /redeploy/stream request.
type redeployRun struct {
	redeployer RedeployAppManager
	manager    AppManager
	syncer     *proxySyncer
	spec       atlasdocker.DeploySpec
	reqCtx     context.Context
	stream     *ndjsonStream
}

// serve runs F1-F9 or R1-R4. When the controller's shutdown cancels ctx
// (cause errControllerShutdown) before the commit, the redeploy rolls
// back exactly as after a failed gate: the manager removes the candidate
// (R1, checked against its nonce) before it starts the previous version
// (R2), so two versions never run, and neither path removes a volume or
// rewrites a label or nonce. A commit already in F8 runs on the detached
// request context and completes.
func (run *redeployRun) serve(ctx context.Context, w http.ResponseWriter) {
	stream := run.stream

	h, err := run.redeployer.BeginRedeploy(ctx, run.spec, stream.emit)
	if err != nil {
		shutdown := errors.Is(context.Cause(ctx), errControllerShutdown)
		if shutdown {
			log.Printf("redeploy of %s canceled by controller shutdown: %v", run.spec.Name, err)
		} else {
			log.Printf("redeploy of %s failed: %v", run.spec.Name, err)
		}

		if !stream.started {
			// Nothing was streamed yet (preconditions): answer with the
			// mapped status. A shutdown that began after the handler's
			// stopping check is reported like one that began before it.
			if shutdown {
				writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": msgShuttingDown})
				return
			}
			writeRedeployAppError(w, run.spec.Name, err)
			return
		}

		var rdErr *atlasdocker.RedeployError
		outcome := atlasdocker.RollbackNotNeeded
		if errors.As(err, &rdErr) {
			outcome = rdErr.Rollback
		}

		switch outcome {
		case atlasdocker.RollbackRestored:
			run.finishRollback(h, true)
		case atlasdocker.RollbackFailed:
			run.finishRollback(h, false)
		default:
			message := redeployErrorMessage(run.spec.Name, err)
			if shutdown {
				message = msgRedeployShutdown
			}
			stream.emit(atlasdocker.DeployEvent{
				Type:    "error",
				Stage:   "redeploy",
				Message: message,
			})
		}
		return
	}

	// From here the handle must end in exactly one commit or rollback.
	// The guard covers any path (including a panic) that skips both.
	settled := false
	defer func() {
		if !settled {
			log.Printf("redeploy of %s ended without a decision; rolling back", run.spec.Name)
			if err := run.redeployer.RollbackRedeploy(context.WithoutCancel(run.reqCtx), h, nil); err != nil {
				log.Printf("rollback of %s failed: %v", run.spec.Name, err)
			}
		}
	}()

	// F7: the readiness gate (SC2 and SC3).
	checker, hasChecker := readinessCheckerFor(run.manager)
	opts := deployReadinessOptions(run.spec)
	if hasChecker {
		stream.progress("readiness", readinessStartMessage(opts.Timeout))
		opts.Report = func(message string) { stream.progress("readiness", message) }
	}
	readiness := checkReadiness(ctx, checker, h.CandidateID, opts)
	stream.progress("readiness", readinessMessage(readiness))

	if readiness.Ready() && ctx.Err() == nil {
		settled = true
		run.commit(h, readiness)
		return
	}

	settled = true
	if errors.Is(context.Cause(ctx), errControllerShutdown) {
		log.Printf("redeploy of %s canceled by controller shutdown; rolling back", run.spec.Name)
		stream.progress("rollback", msgShutdownRollback)
	} else {
		if ctx.Err() != nil {
			log.Printf("redeploy of %s canceled during the readiness gate; rolling back", run.spec.Name)
		}
		stream.progress("rollback", "New version did not pass the readiness check; rolling back")
	}
	// Roll back even when the client is gone (SC3): the request
	// context may be canceled here.
	if err := run.redeployer.RollbackRedeploy(context.WithoutCancel(ctx), h, stream.emit); err != nil {
		log.Printf("rollback of %s failed: %v", run.spec.Name, err)
		run.finishRollback(h, false)
		return
	}
	run.finishRollback(h, true)
}

// commit runs F8 and F9. A failed removal of the previous version is a
// warning: the new version already met the success conditions.
func (run *redeployRun) commit(h atlasdocker.RedeployHandle, readiness atlasdocker.ReadinessResult) {
	stream := run.stream

	if err := run.redeployer.CommitRedeploy(run.reqCtx, h); err != nil {
		log.Printf("redeploy of %s: previous container not removed: %v", run.spec.Name, err)
		stream.progress("redeploy", "Warning: previous version kept; remove it with: atlas apps delete "+
			run.spec.Name+"_previous --yes")
	} else {
		stream.progress("redeploy", "Previous version removed")
	}

	stream.progress("proxy", proxySyncMessage(run.syncer.Trigger(run.reqCtx, "redeploy")))

	stream.emit(atlasdocker.DeployEvent{
		Type:                "success",
		Stage:               "redeploy",
		Message:             "Application redeployed successfully",
		ContainerID:         h.CandidateID,
		PreviousContainerID: h.PreviousID,
		Readiness:           string(readiness.Status),
		ReadinessReason:     readiness.Reason,
	})
}

// finishRollback reports the end of a rollback (R4). When the previous
// version was restored its readiness is checked (informational, on a
// context detached from the request) and reported on the error event.
func (run *redeployRun) finishRollback(h atlasdocker.RedeployHandle, restored bool) {
	stream := run.stream
	detached := context.WithoutCancel(run.reqCtx)

	event := atlasdocker.DeployEvent{Type: "error", Stage: "rollback"}

	if restored {
		checker, _ := readinessCheckerFor(run.manager)
		readiness := checkReadiness(detached, checker, h.PreviousID, lifecycleReadinessOptions())
		stream.progress("readiness", "Previous version: "+readinessMessage(readiness))

		event.Rollback = atlasdocker.RollbackRestored
		event.Message = "Redeploy failed; the previous version was restored"
		event.ContainerID = h.PreviousID
		event.Readiness = string(readiness.Status)
		event.ReadinessReason = readiness.Reason
	} else {
		event.Rollback = atlasdocker.RollbackFailed
		event.Message = "Redeploy failed and the previous version was not restored; run: atlas apps rollback " +
			run.spec.Name + " --yes"
	}

	// The containers changed either way.
	stream.progress("proxy", proxySyncMessage(run.syncer.Trigger(detached, "rollback")))
	stream.emit(event)
}

// IncompleteRedeployFinder lists incomplete redeploys without changing
// anything.
type IncompleteRedeployFinder interface {
	IncompleteRedeploys(ctx context.Context) ([]atlasdocker.IncompleteRedeploy, error)
}

// logIncompleteRedeploys logs one hint per incomplete redeploy found at
// startup. It never changes anything (ADR-0009, Recovery).
func logIncompleteRedeploys(ctx context.Context, finder IncompleteRedeployFinder) {
	ctx, cancel := context.WithTimeout(ctx, incompleteRedeployScanTimeout)
	defer cancel()

	found, err := finder.IncompleteRedeploys(ctx)
	if err != nil {
		log.Printf("check for incomplete redeploys: %v", err)
		return
	}

	for _, r := range found {
		switch r.State {
		case atlasdocker.RedeployStateAnomaly:
			log.Printf("incomplete redeploy of %s (state %s): changed outside Atlas; inspect %s and %s_previous manually",
				r.App, r.State, r.App, r.App)
			continue
		case atlasdocker.RedeployStateRenamed, atlasdocker.RedeployStateStopped,
			atlasdocker.RedeployStateCandidateCreated, atlasdocker.RedeployStateCandidateFailed:
			// No new version is serving (D2, D3: none exists; D4: never
			// started; D6: exited or crash-looping). Deleting
			// <app>_previous here would discard the last working
			// version, so only the rollback is offered.
			log.Printf("incomplete redeploy of %s (state %s): restore the previous version with `atlas apps rollback %s --yes`",
				r.App, r.State, r.App)
			continue
		}
		// D5: the new version is running but was never committed.
		log.Printf("incomplete redeploy of %s (state %s): restore the previous version with "+
			"`atlas apps rollback %s --yes`, or keep the new one with `atlas apps delete %s_previous --yes`",
			r.App, r.State, r.App, r.App)
	}
}
