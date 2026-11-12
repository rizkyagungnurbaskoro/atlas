package docker

// DeploySpec describe an application deployment.
type DeploySpec struct {
	Name          string  `json:"name"`
	Image         string  `json:"image"`
	HostPort      uint16  `json:"host_port"`
	ContainerPort uint16  `json:"container_port"`
	MemoryMB      int64   `json:"memory_mb"`
	CPUs          float64 `json:"cpus"`
}
