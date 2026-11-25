package docker

import (
	"strings"
	"testing"
)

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

// TestDeploySpecReservedNames reserves exactly Atlas's own container and
// network names; other atlas- names (the e2e script deploys atlas-e2e-*)
// stay valid.
func TestDeploySpecReservedNames(t *testing.T) {
	tests := []struct {
		name    string
		wantErr bool
	}{
		{name: "atlas-proxy", wantErr: true},
		{name: "atlas-network", wantErr: true},
		{name: "atlas-e2e-1a2b3c"},
		{name: "atlas-web"},
		{name: "atlas-proxy2"},
		{name: "atlas"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			spec := DeploySpec{
				Name: tt.name, Image: "nginx:alpine", HostPort: 8082, ContainerPort: 80, MemoryMB: 256, CPUs: 0.5,
			}
			err := spec.Validate()
			if tt.wantErr {
				if err == nil || !strings.Contains(err.Error(), "is reserved by Atlas") {
					t.Fatalf("Validate() = %v, want reserved-name error", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Validate() = %v, want nil", err)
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

func TestDeploySpecReadinessValidation(t *testing.T) {
	validSpec := DeploySpec{
		Name:          "my-website",
		Image:         "nginx:alpine",
		HostPort:      8082,
		ContainerPort: 80,
		MemoryMB:      256,
		CPUs:          0.5,
	}

	tests := []struct {
		name      string
		readiness *ReadinessSpec
		wantErr   string // substring; "" means valid
	}{
		{name: "absent"},
		{name: "empty", readiness: &ReadinessSpec{}},
		{name: "root path", readiness: &ReadinessSpec{Path: "/"}},
		{name: "path with query", readiness: &ReadinessSpec{Path: "/healthz?full=1&x=%20"}},
		{name: "path with sub-delims", readiness: &ReadinessSpec{Path: "/a/b-c_d.e~f!$&'()*+,;=:@"}},
		{name: "path at limit", readiness: &ReadinessSpec{Path: "/" + strings.Repeat("a", 255)}},
		{name: "timeout min", readiness: &ReadinessSpec{TimeoutSeconds: 1}},
		{name: "timeout max", readiness: &ReadinessSpec{TimeoutSeconds: 120}},
		{name: "path too long", readiness: &ReadinessSpec{Path: "/" + strings.Repeat("a", 256)}, wantErr: "readiness path"},
		{name: "missing slash", readiness: &ReadinessSpec{Path: "healthz"}, wantErr: "readiness path"},
		{name: "absolute URL", readiness: &ReadinessSpec{Path: "http://x/"}, wantErr: "readiness path"},
		{name: "space", readiness: &ReadinessSpec{Path: "/a b"}, wantErr: "readiness path"},
		{name: "CR", readiness: &ReadinessSpec{Path: "/a\rb"}, wantErr: "readiness path"},
		{name: "LF", readiness: &ReadinessSpec{Path: "/a\nHost: evil"}, wantErr: "readiness path"},
		{name: "CRLF injection", readiness: &ReadinessSpec{Path: "/ HTTP/1.1\r\nHost: evil\r\n\r\n"}, wantErr: "readiness path"},
		{name: "fragment", readiness: &ReadinessSpec{Path: "/a#b"}, wantErr: "readiness path"},
		{name: "NUL", readiness: &ReadinessSpec{Path: "/a\x00"}, wantErr: "readiness path"},
		{name: "tab", readiness: &ReadinessSpec{Path: "/a\tb"}, wantErr: "readiness path"},
		{name: "non-ASCII", readiness: &ReadinessSpec{Path: "/café"}, wantErr: "readiness path"},
		{name: "backslash", readiness: &ReadinessSpec{Path: "/a\\b"}, wantErr: "readiness path"},
		{name: "negative timeout", readiness: &ReadinessSpec{TimeoutSeconds: -1}, wantErr: "readiness timeout"},
		{name: "timeout too long", readiness: &ReadinessSpec{TimeoutSeconds: 121}, wantErr: "readiness timeout"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			spec := validSpec
			spec.Readiness = tt.readiness
			err := spec.Validate()

			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("error = %v, want one containing %q", err, tt.wantErr)
			}
			// Errors never echo the submitted value.
			if tt.readiness.Path != "" && strings.Contains(err.Error(), tt.readiness.Path) {
				t.Errorf("error %q echoes the path", err)
			}
		})
	}
}
