package docker

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
)

func TestValidateProxyMount(t *testing.T) {
	configPath := filepath.Join(
		t.TempDir(),
		"default.conf",
	)

	tests := []struct {
		name    string
		mounts  []container.MountPoint
		wantErr string
	}{
		{
			name: "valid read-only bind mount",
			mounts: []container.MountPoint{
				{
					Type:        mount.TypeBind,
					Source:      configPath,
					Destination: atlasProxyConfigMount,
					RW:          false,
				},
			},
		},
		{
			name:    "missing mount",
			mounts:  nil,
			wantErr: "mount is missing",
		},
		{
			name: "writable mount",
			mounts: []container.MountPoint{
				{
					Type:        mount.TypeBind,
					Source:      configPath,
					Destination: atlasProxyConfigMount,
					RW:          true,
				},
			},
			wantErr: "read-only",
		},
		{
			name: "incorrect source",
			mounts: []container.MountPoint{
				{
					Type:        mount.TypeBind,
					Source:      "/tmp/wrong.conf",
					Destination: atlasProxyConfigMount,
					RW:          false,
				},
			},
			wantErr: "source mismatch",
		},
		{
			name: "incorrect mount type",
			mounts: []container.MountPoint{
				{
					Type:        mount.TypeVolume,
					Source:      configPath,
					Destination: atlasProxyConfigMount,
					RW:          false,
				},
			},
			wantErr: "bind mount",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateProxyMount(tt.mounts, configPath)

			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}

			if err == nil {
				t.Fatalf("expected error containing %q", tt.wantErr)
			}

			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf(
					"expected error containing %q, got %q",
					tt.wantErr,
					err.Error(),
				)
			}
		})
	}
}
