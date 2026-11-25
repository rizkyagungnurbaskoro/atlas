package docker

// DeployEvent represents a deployment progress update.
type DeployEvent struct {
	Type        string `json:"type"`
	Stage       string `json:"stage,omitempty"`
	Message     string `json:"message"`
	ContainerID string `json:"container_id,omitempty"`
	// Readiness and ReadinessReason are set on the final success event
	// (see docs/adr/0008-readiness.md). A not-ready application is still
	// a successful deployment.
	Readiness       string `json:"readiness,omitempty"`
	ReadinessReason string `json:"readiness_reason,omitempty"`
	// PreviousContainerID is set on the redeploy success event: the
	// replaced container (docs/adr/0009-redeploy-rollback.md).
	PreviousContainerID string `json:"previous_container_id,omitempty"`
	// Rollback is set on a redeploy error event after a rollback ran:
	// RollbackRestored or RollbackFailed.
	Rollback string `json:"rollback,omitempty"`
}

// ProgressReporter receives deployment progress events.
type ProgressReporter func(event DeployEvent)

// reportProgress emits an event when a reporter is provided.
func reportProgress(
	reporter ProgressReporter,
	stage string,
	message string,
) {
	if reporter == nil {
		return
	}

	reporter(DeployEvent{
		Type:    "progress",
		Stage:   stage,
		Message: message,
	})
}
