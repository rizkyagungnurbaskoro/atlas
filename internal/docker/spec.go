package docker

// VolumeSpec describes a Docker named volume mount.
type VolumeSpec struct {
	Name          string `json:"name"`
	ContainerPath string `json:"container_path"`
	ReadOnly      bool   `json:"read_only,omitempty"`
}

// ReadinessSpec configures the bounded, read-only readiness check that
// runs after the container starts (docs/adr/0008-readiness.md).
type ReadinessSpec struct {
	// Path, when set, is requested with HTTP GET and must answer 2xx or
	// 3xx. When empty, any HTTP response on "/" counts as ready.
	Path string `json:"path,omitempty"`
	// TimeoutSeconds bounds the wait; 0 selects the default (30s).
	TimeoutSeconds int `json:"timeout_seconds,omitempty"`
}

// DeploySpec describes an application deployment.
type DeploySpec struct {
	Name          string            `json:"name"`
	Image         string            `json:"image"`
	HostPort      uint16            `json:"host_port"`
	ContainerPort uint16            `json:"container_port"`
	MemoryMB      int64             `json:"memory_mb"`
	CPUs          float64           `json:"cpus"`
	Env           map[string]string `json:"env,omitempty"`
	Volumes       []VolumeSpec      `json:"volumes,omitempty"`
	Readiness     *ReadinessSpec    `json:"readiness,omitempty"`
}
