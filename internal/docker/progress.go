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
