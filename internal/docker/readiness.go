package docker

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"
	"github.com/rizkyagungnurbaskoro/atlas/internal/appaddr"
)

// Application readiness (docs/adr/0008-readiness.md). WaitForReady is
// strictly read-only: it inspects the application and runs a fixed nc
// command inside atlas-proxy, and it never stops, removes, recreates or
// updates any container.

// ReadinessStatus is the outcome of a readiness check. The values are
// part of the API (the "readiness" response and event field).
type ReadinessStatus string

const (
	// ReadinessReady: the container is running, stable, and answered
	// HTTP (or reports healthy).
	ReadinessReady ReadinessStatus = "ready"
	// ReadinessNotReady: there is positive evidence that the application
	// is not serving (it exited, restarted, is unhealthy, or kept
	// failing the HTTP probe).
	ReadinessNotReady ReadinessStatus = "not_ready"
	// ReadinessUnknown: the check could not decide.
	ReadinessUnknown ReadinessStatus = "unknown"
)

// Readiness reasons. The vocabulary is fixed so clients can match it;
// it never contains container names, label values or error text.
const (
	// not_ready reasons.
	ReadinessReasonExited     = "exited"
	ReadinessReasonOOMKilled  = "oom_killed"
	ReadinessReasonRestarting = "restarting"
	ReadinessReasonUnhealthy  = "unhealthy"
	ReadinessReasonTimeout    = "timeout"
	ReadinessReasonHTTPStatus = "http_status"

	// unknown reasons.
	ReadinessReasonProxyUnavailable     = "proxy_unavailable"
	ReadinessReasonProbeUnavailable     = "probe_unavailable"
	ReadinessReasonInvalidRouteMetadata = "invalid_route_metadata"
	ReadinessReasonNotOnNetwork         = "not_on_network"
	ReadinessReasonDockerUnavailable    = "docker_unavailable"
	ReadinessReasonCanceled             = "canceled"
)

// DefaultReadinessTimeout is used when ReadinessOptions.Timeout is 0.
const DefaultReadinessTimeout = 30 * time.Second

// ReadinessResult reports the outcome of WaitForReady.
type ReadinessResult struct {
	Status ReadinessStatus
	// Reason is one of the ReadinessReason constants; empty when ready.
	Reason string
	// ExitCode is set for the exited and oom_killed reasons.
	ExitCode int
	// HTTPStatus is the last probe status for the http_status reason.
	HTTPStatus int
	// Elapsed is the time spent waiting.
	Elapsed time.Duration
	// Err carries diagnostic detail for logs only; never send it to
	// clients.
	Err error
}

// Ready reports whether the application is ready.
func (r ReadinessResult) Ready() bool {
	return r.Status == ReadinessReady
}

// ReadinessOptions configures WaitForReady.
type ReadinessOptions struct {
	// Port is the container port to probe. 0 derives it from the
	// validated atlas.route.port label, which must also be exposed.
	Port uint16
	// Path, when set, must answer 2xx or 3xx; when empty any HTTP
	// response to "/" counts.
	Path string
	// Timeout bounds the wait; 0 selects DefaultReadinessTimeout. It is
	// raised to MinReadinessTimeout (stability window plus one poll
	// interval) if shorter.
	Timeout time.Duration
	// Report, when set, receives heartbeat messages (at most one per
	// heartbeat interval) while the wait continues. It is called on the
	// goroutine that called WaitForReady.
	Report func(message string)
}

const (
	readinessPollInterval = time.Second
	// readinessStabilityWindow is how long the container must have been
	// running, without a restart, before it can be ready.
	readinessStabilityWindow = 3 * time.Second
	readinessHeartbeat       = 10 * time.Second
	// readinessNCWait is the nc connect/idle timeout (-w).
	readinessNCWait = 2 * time.Second
	// readinessProbeTimeout bounds one probe: nc's own timeout plus
	// slack for the exec round trips.
	readinessProbeTimeout = readinessNCWait + 2*time.Second
	// readinessProbeStdoutBytes caps the probe response kept; only the
	// status line is parsed, and reading stops once it is complete.
	readinessProbeStdoutBytes = 4 << 10
)

// MinReadinessTimeout is the shortest effective readiness wait: the
// stability window plus one poll interval. Shorter timeouts are raised
// to it.
const MinReadinessTimeout = readinessStabilityWindow + readinessPollInterval

// readinessTiming holds the readiness clock and intervals. Tests inject
// a fake clock through Manager.readinessTiming.
type readinessTiming struct {
	poll      time.Duration
	stability time.Duration
	heartbeat time.Duration
	probe     time.Duration
	now       func() time.Time
	// sleep waits for d or until ctx is done, returning ctx.Err() early.
	sleep func(ctx context.Context, d time.Duration) error
}

func defaultReadinessTiming() *readinessTiming {
	return &readinessTiming{
		poll:      readinessPollInterval,
		stability: readinessStabilityWindow,
		heartbeat: readinessHeartbeat,
		probe:     readinessProbeTimeout,
		now:       time.Now,
		sleep:     sleepContext,
	}
}

func sleepContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (m *Manager) readinessClock() *readinessTiming {
	if m.readinessTiming != nil {
		return m.readinessTiming
	}
	return defaultReadinessTiming()
}

// probeStatusLine matches the HTTP/1.x status line of the response.
var probeStatusLine = regexp.MustCompile(`^HTTP/1\.[01] ([0-9]{3})(?: |\r\n)`)

// readinessTarget is what the HTTP probe addresses, derived from
// validated container metadata only.
type readinessTarget struct {
	port uint16
	host string // Host header: <name>.<base domain>
}

// probeKind classifies one probe attempt.
type probeKind int

const (
	probeOK          probeKind = iota // a valid, acceptable HTTP status line
	probeBadStatus                    // a valid status line rejected by the path rule
	probeNoResponse                   // nc ran but no valid status line arrived
	probeUnavailable                  // the probe could not run
)

type probeOutcome struct {
	kind   probeKind
	status int    // HTTP status when a status line was parsed
	reason string // unknown reason for probeUnavailable
	err    error
}

// WaitForReady waits until the container identified by containerID is
// ready, there is positive evidence it is not, or the timeout passes.
//
// Ready means: running, not restarting, RestartCount and StartedAt
// unchanged since the first inspection, running for at least the
// stability window, and either Docker reports it healthy or an HTTP
// probe from atlas-proxy to its atlas-network address got a valid
// status line (any 100-599 without a path; 2xx-3xx with opts.Path).
//
// It only reads: inspections by ID and a fixed nc exec (no shell) in
// atlas-proxy. Labels are re-validated before use. The state checks run
// even when the probe cannot, so a crash is still reported as not_ready.
// Cancellation of ctx returns unknown/canceled within one poll.
func (m *Manager) WaitForReady(
	ctx context.Context,
	containerID string,
	opts ReadinessOptions,
) ReadinessResult {
	clock := m.readinessClock()
	start := clock.now()

	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = DefaultReadinessTimeout
	}
	if minimum := clock.stability + clock.poll; timeout < minimum {
		timeout = minimum
	}
	deadline := start.Add(timeout)

	// The clock deadline decides; this real-time bound is a backstop so
	// a stuck Engine call cannot outlive the wait.
	waitCtx, cancel := context.WithTimeout(ctx, timeout+clock.probe)
	defer cancel()

	finish := func(r ReadinessResult) ReadinessResult {
		r.Elapsed = clock.now().Sub(start)
		return r
	}
	canceled := func(err error) ReadinessResult {
		return finish(ReadinessResult{
			Status: ReadinessUnknown,
			Reason: ReadinessReasonCanceled,
			Err:    err,
		})
	}

	if containerID == "" {
		return finish(ReadinessResult{
			Status: ReadinessUnknown,
			Reason: ReadinessReasonDockerUnavailable,
			Err:    errors.New("container ID cannot be empty"),
		})
	}

	baseline, err := m.inspectForReadiness(waitCtx, containerID)
	if err != nil {
		if ctx.Err() != nil {
			return canceled(ctx.Err())
		}
		if errdefs.IsNotFound(err) {
			return canceled(fmt.Errorf("container removed before readiness check: %w", err))
		}
		return finish(ReadinessResult{
			Status: ReadinessUnknown,
			Reason: ReadinessReasonDockerUnavailable,
			Err:    err,
		})
	}
	if baseline.Config.Labels[labelManaged] != "true" {
		return finish(ReadinessResult{
			Status: ReadinessUnknown,
			Reason: ReadinessReasonInvalidRouteMetadata,
			Err:    ErrUnmanaged,
		})
	}

	// Every later inspection uses the resolved ID, so a container that
	// is recreated under the same name is never mistaken for this one.
	id := baseline.ID
	baseRestarts := baseline.RestartCount
	baseStartedAt := baseline.State.StartedAt
	// The stability window is measured on this process's clock from the
	// first inspection, which follows StartedAt, so the daemon's clock
	// (possibly skewed under a remote DOCKER_HOST) is never compared
	// with ours. Unchanged StartedAt and RestartCount prove no restart.
	stableFrom := start

	// The probe target comes from validated metadata only; if it cannot
	// be derived, the state layer still runs.
	target, targetErr := m.readinessTargetFor(baseline, opts.Port)
	if targetErr == nil && opts.Path != "" && !validReadinessPath(opts.Path) {
		targetErr = errors.New("invalid readiness path")
	}
	path := opts.Path
	if path == "" {
		path = "/"
	}

	// pending is the verdict if the deadline passes now; each poll that
	// learns something overwrites it.
	pending := ReadinessResult{
		Status: ReadinessUnknown,
		Reason: ReadinessReasonProbeUnavailable,
	}
	if targetErr != nil {
		pending = ReadinessResult{
			Status: ReadinessUnknown,
			Reason: ReadinessReasonInvalidRouteMetadata,
			Err:    targetErr,
		}
	}

	probeSucceeded := false
	lastReport := start
	current := baseline

	for poll := 0; ; poll++ {
		if poll > 0 {
			if err := clock.sleep(waitCtx, clock.poll); err != nil && ctx.Err() != nil {
				return canceled(ctx.Err())
			}

			now := clock.now()
			if !now.Before(deadline) || waitCtx.Err() != nil {
				return finish(pending)
			}
			if opts.Report != nil && now.Sub(lastReport) >= clock.heartbeat {
				lastReport = now
				opts.Report(fmt.Sprintf(
					"Still waiting for application readiness (%ds elapsed)",
					int(now.Sub(start).Seconds()),
				))
			}

			inspected, err := m.inspectForReadiness(waitCtx, id)
			if err != nil {
				if ctx.Err() != nil {
					return canceled(ctx.Err())
				}
				if errdefs.IsNotFound(err) {
					return canceled(fmt.Errorf("container removed during readiness check: %w", err))
				}
				if waitCtx.Err() == nil {
					pending = ReadinessResult{
						Status: ReadinessUnknown,
						Reason: ReadinessReasonDockerUnavailable,
						Err:    err,
					}
				}
				continue
			}
			current = inspected
		}

		if current.ID != id {
			return canceled(errors.New("container identity changed during readiness check"))
		}

		// State layer: terminal on positive evidence.
		state := current.State
		switch {
		case state.OOMKilled && (!state.Running || state.Restarting):
			return finish(ReadinessResult{
				Status:   ReadinessNotReady,
				Reason:   ReadinessReasonOOMKilled,
				ExitCode: state.ExitCode,
			})
		case state.Restarting ||
			current.RestartCount != baseRestarts ||
			state.StartedAt != baseStartedAt:
			return finish(ReadinessResult{
				Status: ReadinessNotReady,
				Reason: ReadinessReasonRestarting,
			})
		case !state.Running:
			return finish(ReadinessResult{
				Status:   ReadinessNotReady,
				Reason:   ReadinessReasonExited,
				ExitCode: state.ExitCode,
			})
		}

		// A paused container serves nothing: never ready (not even via
		// the health shortcut) while paused; keep polling.
		if state.Paused {
			continue
		}

		// Health layer: unhealthy vetoes; healthy replaces the probe.
		if state.Health != nil {
			switch state.Health.Status {
			case container.Unhealthy:
				return finish(ReadinessResult{
					Status: ReadinessNotReady,
					Reason: ReadinessReasonUnhealthy,
				})
			case container.Healthy:
				probeSucceeded = true
			}
		}

		// Probe layer.
		if !probeSucceeded && targetErr == nil {
			outcome := m.probeOnce(waitCtx, clock.probe, current, target, path, opts.Path != "")
			if ctx.Err() != nil {
				return canceled(ctx.Err())
			}
			switch outcome.kind {
			case probeOK:
				probeSucceeded = true
			case probeBadStatus:
				pending = ReadinessResult{
					Status:     ReadinessNotReady,
					Reason:     ReadinessReasonHTTPStatus,
					HTTPStatus: outcome.status,
				}
			case probeNoResponse:
				pending = ReadinessResult{
					Status: ReadinessNotReady,
					Reason: ReadinessReasonTimeout,
					Err:    outcome.err,
				}
			case probeUnavailable:
				if waitCtx.Err() == nil {
					pending = ReadinessResult{
						Status: ReadinessUnknown,
						Reason: outcome.reason,
						Err:    outcome.err,
					}
				}
			}
		}

		if probeSucceeded && clock.now().Sub(stableFrom) >= clock.stability {
			return finish(ReadinessResult{Status: ReadinessReady})
		}
	}
}

// inspectForReadiness inspects a container and requires the fields the
// state checks read.
func (m *Manager) inspectForReadiness(ctx context.Context, id string) (container.InspectResponse, error) {
	result, err := m.client.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
	if err != nil {
		return container.InspectResponse{}, fmt.Errorf("inspect container: %w", err)
	}
	c := result.Container
	if c.Config == nil || c.State == nil || c.ID == "" {
		return container.InspectResponse{}, errors.New("container inspection is incomplete")
	}
	return c, nil
}

// readinessTargetFor derives the probe port and Host header from
// validated container metadata. A non-zero port must agree with the
// route port label when that label is present; port 0 requires valid
// route labels (the same rules as proxy routing) and an exposed port.
func (m *Manager) readinessTargetFor(c container.InspectResponse, port uint16) (readinessTarget, error) {
	name := strings.TrimPrefix(c.Name, "/")
	if !proxyAppNamePattern.MatchString(name) {
		return readinessTarget{}, errors.New(skipInvalidName)
	}
	base := m.baseDomain()
	labels := c.Config.Labels

	if port != 0 {
		if text, ok := labels[labelRoutePort]; ok {
			labelPort, err := strconv.ParseUint(text, 10, 16)
			if err != nil || uint16(labelPort) != port {
				return readinessTarget{}, errors.New("route port label does not match the requested port")
			}
		}
		return readinessTarget{port: port, host: appaddr.Hostname(name, base)}, nil
	}

	route, reason := proxyRouteFromLabels(name, labels, base)
	if reason != "" {
		return readinessTarget{}, errors.New(reason)
	}

	exposed, err := network.ParsePort(fmt.Sprintf("%d/tcp", route.ContainerPort))
	if err != nil {
		return readinessTarget{}, errors.New(skipInvalidPort)
	}
	if _, ok := c.Config.ExposedPorts[exposed]; !ok {
		return readinessTarget{}, errors.New("route port is not exposed")
	}

	return readinessTarget{port: route.ContainerPort, host: route.Hostname}, nil
}

// readinessAddr returns the container's atlas-network address if it is
// a plausible unicast container address.
func readinessAddr(c container.InspectResponse) (netip.Addr, bool) {
	if c.NetworkSettings == nil {
		return netip.Addr{}, false
	}
	endpoint := c.NetworkSettings.Networks[atlasNetworkName]
	if endpoint == nil {
		return netip.Addr{}, false
	}
	ip := endpoint.IPAddress.Unmap()
	if !ip.IsValid() ||
		ip.IsLoopback() ||
		ip.IsUnspecified() ||
		ip.IsMulticast() ||
		ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() ||
		ip.Zone() != "" {
		return netip.Addr{}, false
	}
	return ip, true
}

// readinessRequest is the exact probe request. host is <name>.<base>
// from validated metadata and path passed validReadinessPath, so
// neither can contain CR, LF or spaces.
func readinessRequest(path, host string) string {
	return "GET " + path + " HTTP/1.0\r\n" +
		"Host: " + host + "\r\n" +
		"User-Agent: atlas-readiness\r\n" +
		"Connection: close\r\n" +
		"\r\n"
}

// parseProbeStatus returns the status code of an HTTP/1.x status line
// at the start of out, if there is a valid one.
func parseProbeStatus(out []byte) (int, bool) {
	match := probeStatusLine.FindSubmatch(out)
	if match == nil {
		return 0, false
	}
	code, err := strconv.Atoi(string(match[1]))
	if err != nil || code < 100 || code > 599 {
		return 0, false
	}
	return code, true
}

// probeOnce runs one HTTP probe from atlas-proxy against c. It never
// follows redirects; only the status line is read.
func (m *Manager) probeOnce(
	ctx context.Context,
	limit time.Duration,
	c container.InspectResponse,
	target readinessTarget,
	path string,
	strict bool,
) probeOutcome {
	ip, ok := readinessAddr(c)
	if !ok {
		return probeOutcome{kind: probeUnavailable, reason: ReadinessReasonNotOnNetwork}
	}

	probeCtx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()

	// Read-only: no proxySyncer lock is needed.
	proxy, err := m.inspectOwnedAtlasProxy(probeCtx)
	if err == nil && proxy.ID == "" {
		err = errors.New("proxy inspection returned no ID")
	}
	if err != nil {
		return probeUnavailableFor(err)
	}
	// The probe must travel atlas-network, like proxied requests do.
	if proxy.NetworkSettings == nil || proxy.NetworkSettings.Networks[atlasNetworkName] == nil {
		return probeOutcome{
			kind:   probeUnavailable,
			reason: ReadinessReasonProxyUnavailable,
			err:    fmt.Errorf("proxy %q is not attached to %s", atlasProxyContainer, atlasNetworkName),
		}
	}

	out, err := m.execProbe(probeCtx, proxy.ID, ip, target.port, readinessRequest(path, target.host))

	// A valid status line decides, however the stream ended: an app
	// that keeps the body open (SSE, chunked, slow body) has answered.
	if code, ok := parseProbeStatus(out.stdout); ok {
		if strict && (code < 200 || code > 399) {
			return probeOutcome{kind: probeBadStatus, status: code}
		}
		return probeOutcome{kind: probeOK, status: code}
	}

	if err != nil {
		if errors.Is(err, errProbeTimedOut) {
			// The application sent nothing useful within the probe
			// bound; that is a failed probe, not a broken prober.
			return probeOutcome{kind: probeNoResponse, err: err}
		}
		return probeUnavailableFor(err)
	}

	if len(out.stdout) == 0 && (out.exitCode == 126 || out.exitCode == 127) {
		return probeOutcome{
			kind:   probeUnavailable,
			reason: ReadinessReasonProbeUnavailable,
			err:    fmt.Errorf("probe command unavailable in proxy (exit %d)", out.exitCode),
		}
	}

	return probeOutcome{
		kind: probeNoResponse,
		err:  fmt.Errorf("no HTTP status line (exit %d)", out.exitCode),
	}
}

func probeUnavailableFor(err error) probeOutcome {
	reason := ReadinessReasonProxyUnavailable
	if client.IsErrConnectionFailed(err) {
		reason = ReadinessReasonDockerUnavailable
	}
	return probeOutcome{kind: probeUnavailable, reason: reason, err: err}
}

// errProbeTimedOut reports that the probe stream was cut off by the
// per-probe bound.
var errProbeTimedOut = errors.New("readiness probe timed out")

// probeExecOutput is the captured result of one probe exec.
type probeExecOutput struct {
	stdout []byte
	// exitCode is valid only when the exec was inspected after it
	// ended (no error and no status line cut short).
	exitCode int
}

// errStatusLineCaptured stops reading the probe stream once the first
// response line is complete.
var errStatusLineCaptured = errors.New("status line captured")

// statusLineWriter keeps at most limit bytes and fails with
// errStatusLineCaptured once a full line (or limit bytes) is held, so
// the rest of a large or endless body is never read.
type statusLineWriter struct {
	buf   bytes.Buffer
	limit int
}

func (w *statusLineWriter) Write(p []byte) (int, error) {
	room := w.limit - w.buf.Len()
	if len(p) > room {
		w.buf.Write(p[:room])
	} else {
		w.buf.Write(p)
	}
	if w.buf.Len() >= w.limit || bytes.IndexByte(w.buf.Bytes(), '\n') >= 0 {
		return len(p), errStatusLineCaptured
	}
	return len(p), nil
}

// execProbe runs nc (no shell) inside the proxy container proxyID,
// writes request to its stdin, keeps stdin open, and captures stdout
// up to the first line. Captured stdout is returned even with an error, so
// the caller can use a status line that arrived before the stream was
// cut off. Like execProxyRead, the hijacked stream is closed when ctx
// ends.
func (m *Manager) execProbe(
	ctx context.Context,
	proxyID string,
	ip netip.Addr,
	port uint16,
	request string,
) (probeExecOutput, error) {
	created, err := m.client.ExecCreate(
		ctx,
		proxyID,
		client.ExecCreateOptions{
			Cmd:          []string{"nc", "-w", strconv.Itoa(int(readinessNCWait / time.Second)), ip.String(), strconv.Itoa(int(port))},
			AttachStdin:  true,
			AttachStdout: true,
			AttachStderr: true,
			TTY:          false,
		},
	)
	if err != nil {
		return probeExecOutput{}, fmt.Errorf("create readiness probe: %w", err)
	}

	attached, err := m.client.ExecAttach(ctx, created.ID, client.ExecAttachOptions{})
	if err != nil {
		return probeExecOutput{}, fmt.Errorf("attach readiness probe: %w", err)
	}
	defer attached.Close()

	stop := context.AfterFunc(ctx, attached.Close)
	defer stop()

	if _, err := io.WriteString(attached.Conn, request); err != nil {
		return probeExecOutput{}, probeStreamError(ctx, "write readiness probe", err)
	}
	// stdin stays open on purpose. Closing it makes nc half-close the
	// TCP connection right after the request, and servers such as
	// uvicorn treat that FIN as a disconnect and discard a response
	// that is not yet written. The request carries Connection: close,
	// so the server ends the stream after answering. Until then the
	// wait is bounded by ctx (the probe bound); ending it closes this
	// stream and with it nc's stdin, so nc exits (nc -w limits only its
	// connect and final reads).

	stdout := &statusLineWriter{limit: readinessProbeStdoutBytes}
	stderr := &cappedBuffer{limit: maxProxyStderrBytes}
	_, err = stdcopy.StdCopy(stdout, stderr, attached.Reader)
	out := probeExecOutput{stdout: stdout.buf.Bytes()}
	switch {
	case errors.Is(err, errStatusLineCaptured):
		// The first line is all the probe needs; the deferred Close
		// drops the rest of the response.
		return out, nil
	case err != nil:
		return out, probeStreamError(ctx, "read readiness probe", err)
	}

	status, err := m.client.ExecInspect(ctx, created.ID, client.ExecInspectOptions{})
	if err != nil {
		return out, fmt.Errorf("inspect readiness probe: %w", err)
	}
	if status.Running {
		return out, fmt.Errorf("readiness probe is still running: %w", errProbeTimedOut)
	}

	out.exitCode = status.ExitCode
	return out, nil
}

// probeStreamError wraps a stream error, attributing it to the probe
// bound when ctx ended.
func probeStreamError(ctx context.Context, op string, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return fmt.Errorf("%s: %w: %w", op, errProbeTimedOut, ctxErr)
	}
	return fmt.Errorf("%s: %w", op, err)
}
