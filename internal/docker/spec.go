package docker

// VolumeSpec describes a Docker named volume mount.
type VolumeSpec struct {
	Name          string `json:"name"`
	ContainerPath string `json:"container_path"`
	ReadOnly      bool   `json:"read_only,omitempty"`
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
}
