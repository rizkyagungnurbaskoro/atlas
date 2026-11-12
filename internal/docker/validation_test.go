package docker

import "testing"

func TestDeploySpecValidation(t *testing.T) {
	validSpec := DeploySpec{
		Name:          "my-website",
		Image:         "nginx:alpine",
		HostPort:      8082,
		ContainerPort: 80,
		MemoryMB:      256,
		CPUs:          0.5,
	}

	tests := []struct {
		name    string
		modify  func(*DeploySpec)
		wantErr bool
	}{
		{
			name: "valid deployment",
		},
		{
			name: "empty name",
			modify: func(s *DeploySpec) {
				s.Name = ""
			},
			wantErr: true,
		},
		{
			name: "uppercase name",
			modify: func(s *DeploySpec) {
				s.Name = "MyWebsite"
			},
			wantErr: true,
		},
		{
			name: "empty image",
			modify: func(s *DeploySpec) {
				s.Image = ""
			},
			wantErr: true,
		},
		{
			name: "invalid image whitespace",
			modify: func(s *DeploySpec) {
				s.Image = "nginx :alpine"
			},
			wantErr: true,
		},
		{
			name: "invalid host port",
			modify: func(s *DeploySpec) {
				s.HostPort = 0
			},
			wantErr: true,
		},
		{
			name: "invalid container port",
			modify: func(s *DeploySpec) {
				s.ContainerPort = 0
			},
			wantErr: true,
		},
		{
			name: "memory too low",
			modify: func(s *DeploySpec) {
				s.MemoryMB = 32
			},
			wantErr: true,
		},
		{
			name: "memory too high",
			modify: func(s *DeploySpec) {
				s.MemoryMB = 8192
			},
			wantErr: true,
		},
		{
			name: "CPU too low",
			modify: func(s *DeploySpec) {
				s.CPUs = 0
			},
			wantErr: true,
		},
		{
			name: "CPU too high",
			modify: func(s *DeploySpec) {
				s.CPUs = 8
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			spec := validSpec

			if tt.modify != nil {
				tt.modify(&spec)
			}

			err := spec.Validate()

			if tt.wantErr && err == nil {
				t.Fatal("expected validation error, got nil")
			}

			if !tt.wantErr && err != nil {
				t.Fatalf("unexpected validation error: %v", err)
			}
		})
	}
}
