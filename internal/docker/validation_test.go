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

func TestDeploySpecEnvironmentValidation(t *testing.T) {
	tests := []struct {
		name    string
		env     map[string]string
		wantErr bool
	}{
		{
			name:    "no environment variables",
			env:     nil,
			wantErr: false,
		},
		{
			name:    "empty environment map",
			env:     map[string]string{},
			wantErr: false,
		},
		{
			name: "valid environment variables",
			env: map[string]string{
				"APP_ENV":   "production",
				"LOG_LEVEL": "info",
			},
			wantErr: false,
		},
		{
			name: "empty value allowed",
			env: map[string]string{
				"OPTIONAL_SETTING": "",
			},
			wantErr: false,
		},
		{
			name: "underscore prefix allowed",
			env: map[string]string{
				"_DEBUG": "true",
			},
			wantErr: false,
		},
		{
			name: "name starts with number",
			env: map[string]string{
				"2PORT": "3000",
			},
			wantErr: true,
		},
		{
			name: "name contains hyphen",
			env: map[string]string{
				"APP-NAME": "atlas",
			},
			wantErr: true,
		},
		{
			name: "name contains whitespace",
			env: map[string]string{
				"APP NAME": "atlas",
			},
			wantErr: true,
		},
		{
			name: "value contains null byte",
			env: map[string]string{
				"APP_ENV": "production\x00debug",
			},
			wantErr: true,
		},
		{
			name: "empty variable name",
			env: map[string]string{
				"": "value",
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			spec := DeploySpec{
				Name:          "atlas-env-test",
				Image:         "nginx:alpine",
				HostPort:      8110,
				ContainerPort: 80,
				MemoryMB:      256,
				CPUs:          0.5,
				Env:           tt.env,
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

func TestDeploySpecVolumeValidation(t *testing.T) {
	tests := []struct {
		name    string
		volumes []VolumeSpec
		wantErr bool
	}{
		{
			name:    "no volumes",
			volumes: nil,
			wantErr: false,
		},
		{
			name: "valid named volume",
			volumes: []VolumeSpec{
				{
					Name:          "atlas-data",
					ContainerPath: "/data",
				},
			},
			wantErr: false,
		},
		{
			name: "multiple valid volumes",
			volumes: []VolumeSpec{
				{
					Name:          "atlas-data",
					ContainerPath: "/data",
				},
				{
					Name:          "atlas-logs",
					ContainerPath: "/var/log/app",
				},
			},
			wantErr: false,
		},
		{
			name: "read only volume",
			volumes: []VolumeSpec{
				{
					Name:          "atlas-config",
					ContainerPath: "/config",
					ReadOnly:      true,
				},
			},
			wantErr: false,
		},
		{
			name: "invalid volume name",
			volumes: []VolumeSpec{
				{
					Name:          "../mydata",
					ContainerPath: "/data",
				},
			},
			wantErr: true,
		},
		{
			name: "relative container path",
			volumes: []VolumeSpec{
				{
					Name:          "atlas-data",
					ContainerPath: "data/files",
				},
			},
			wantErr: true,
		},
		{
			name: "path traversal",
			volumes: []VolumeSpec{
				{
					Name:          "atlas-data",
					ContainerPath: "/data/../etc",
				},
			},
			wantErr: true,
		},
		{
			name: "root mount",
			volumes: []VolumeSpec{
				{
					Name:          "atlas-data",
					ContainerPath: "/",
				},
			},
			wantErr: true,
		},
		{
			name: "reserved system directory",
			volumes: []VolumeSpec{
				{
					Name:          "atlas-data",
					ContainerPath: "/proc",
				},
			},
			wantErr: true,
		},
		{
			name: "reserved subdirectory",
			volumes: []VolumeSpec{
				{
					Name:          "atlas-data",
					ContainerPath: "/sys/kernel",
				},
			},
			wantErr: true,
		},
		{
			name: "duplicate mount destination",
			volumes: []VolumeSpec{
				{
					Name:          "atlas-data",
					ContainerPath: "/data",
				},
				{
					Name:          "atlas-backup",
					ContainerPath: "/data",
				},
			},
			wantErr: true,
		},
		{
			name: "non canonical path",
			volumes: []VolumeSpec{
				{
					Name:          "atlas-data",
					ContainerPath: "/data//files",
				},
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			spec := DeploySpec{
				Name:          "atlas-volume-test",
				Image:         "nginx:stable-alpine",
				HostPort:      8112,
				ContainerPort: 80,
				MemoryMB:      256,
				CPUs:          0.5,
				Volumes:       tt.volumes,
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
