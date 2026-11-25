package main

import (
	"context"
	"fmt"
	"log"
	"time"

	atlasdocker "github.com/rizkyagungnurbaskoro/atlas/internal/docker"
)

// ReadinessChecker reports whether a started application is ready. It
// only reads; it never changes the container (docs/adr/0008-readiness.md).
type ReadinessChecker interface {
	WaitForReady(ctx context.Context, id string, opts atlasdocker.ReadinessOptions) atlasdocker.ReadinessResult
}

var _ ReadinessChecker = (*atlasdocker.Manager)(nil)

const (
	// lifecycleReadinessTimeout bounds the readiness wait after start
	// and restart.
	lifecycleReadinessTimeout = 10 * time.Second
	// readinessContextSlack lets the checker reach its own deadline and
	// report it before the request-side bound cancels it.
	readinessContextSlack = 5 * time.Second
	// readinessReasonCheckerUnavailable is reported when the manager
	// cannot check readiness.
	readinessReasonCheckerUnavailable = "checker_unavailable"
)

// readinessCheckerFor returns the manager's readiness checker, if any.
func readinessCheckerFor(manager AppManager) (ReadinessChecker, bool) {
	checker, ok := manager.(ReadinessChecker)
	return checker, ok
}

// checkReadiness runs checker within a child of ctx bounded slightly
// beyond opts.Timeout. A nil checker yields unknown/checker_unavailable.
// Raw error detail is logged, never returned to clients.
func checkReadiness(
	ctx context.Context,
	checker ReadinessChecker,
	id string,
	opts atlasdocker.ReadinessOptions,
) atlasdocker.ReadinessResult {
	if checker == nil {
		return atlasdocker.ReadinessResult{
			Status: atlasdocker.ReadinessUnknown,
			Reason: readinessReasonCheckerUnavailable,
		}
	}

	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = atlasdocker.DefaultReadinessTimeout
	}
	readyCtx, cancel := context.WithTimeout(ctx, timeout+readinessContextSlack)
	defer cancel()

	result := checker.WaitForReady(readyCtx, id, opts)

	switch result.Status {
	case atlasdocker.ReadinessReady, atlasdocker.ReadinessNotReady, atlasdocker.ReadinessUnknown:
	default:
		log.Printf("readiness check for %s returned an invalid status", id)
		result = atlasdocker.ReadinessResult{
			Status: atlasdocker.ReadinessUnknown,
			Reason: readinessReasonCheckerUnavailable,
			Err:    result.Err,
		}
	}

	if result.Status == atlasdocker.ReadinessReady {
		result.Reason = ""
	}

	if result.Err != nil {
		log.Printf("readiness check for %s: %s/%s after %s: %v",
			id, result.Status, result.Reason, result.Elapsed.Round(time.Millisecond), result.Err)
	} else if !result.Ready() {
		log.Printf("readiness check for %s: %s/%s after %s",
			id, result.Status, result.Reason, result.Elapsed.Round(time.Millisecond))
	}

	return result
}

// deployReadinessOptions builds the readiness options for a deploy spec.
func deployReadinessOptions(spec atlasdocker.DeploySpec) atlasdocker.ReadinessOptions {
	opts := atlasdocker.ReadinessOptions{
		Port:    spec.ContainerPort,
		Timeout: atlasdocker.DefaultReadinessTimeout,
	}
	if spec.Readiness != nil {
		opts.Path = spec.Readiness.Path
		if spec.Readiness.TimeoutSeconds > 0 {
			opts.Timeout = time.Duration(spec.Readiness.TimeoutSeconds) * time.Second
		}
	}
	// Report the wait the checker will actually apply.
	if opts.Timeout < atlasdocker.MinReadinessTimeout {
		opts.Timeout = atlasdocker.MinReadinessTimeout
	}
	return opts
}

// lifecycleReadinessOptions are used after start and restart: the
// default probe on the validated route port, bounded by 10s.
func lifecycleReadinessOptions() atlasdocker.ReadinessOptions {
	return atlasdocker.ReadinessOptions{Timeout: lifecycleReadinessTimeout}
}

// readinessStartMessage is the deploy stream's first readiness event.
func readinessStartMessage(timeout time.Duration) string {
	return fmt.Sprintf("Waiting for application readiness (timeout %ds)", int(timeout/time.Second))
}

// readinessMessage maps a result to a fixed client-facing message. It
// never includes error text, names or label values.
func readinessMessage(result atlasdocker.ReadinessResult) string {
	switch result.Status {
	case atlasdocker.ReadinessReady:
		return "Application is ready"

	case atlasdocker.ReadinessNotReady:
		switch result.Reason {
		case atlasdocker.ReadinessReasonExited:
			return fmt.Sprintf("Application not ready: container exited (code %d)", result.ExitCode)
		case atlasdocker.ReadinessReasonOOMKilled:
			return "Application not ready: out of memory"
		case atlasdocker.ReadinessReasonRestarting:
			return "Application not ready: container is restarting"
		case atlasdocker.ReadinessReasonUnhealthy:
			return "Application not ready: health check reports unhealthy"
		case atlasdocker.ReadinessReasonTimeout:
			return "Application not ready: no HTTP response before the timeout"
		case atlasdocker.ReadinessReasonHTTPStatus:
			return fmt.Sprintf("Application not ready: HTTP status %d", result.HTTPStatus)
		default:
			return "Application not ready"
		}

	default:
		switch result.Reason {
		case atlasdocker.ReadinessReasonProxyUnavailable:
			return "Readiness unknown: proxy unavailable"
		case atlasdocker.ReadinessReasonProbeUnavailable:
			return "Readiness unknown: HTTP probe unavailable in the proxy"
		case atlasdocker.ReadinessReasonInvalidRouteMetadata:
			return "Readiness unknown: invalid routing metadata"
		case atlasdocker.ReadinessReasonNotOnNetwork:
			return "Readiness unknown: application has no atlas-network address"
		case atlasdocker.ReadinessReasonDockerUnavailable:
			return "Readiness unknown: Docker unavailable"
		case atlasdocker.ReadinessReasonCanceled:
			return "Readiness unknown: check canceled"
		case readinessReasonCheckerUnavailable:
			return "Readiness unknown: readiness checks unavailable"
		default:
			return "Readiness unknown"
		}
	}
}
