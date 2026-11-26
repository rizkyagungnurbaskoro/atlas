package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestInstanceLockPathResolution(t *testing.T) {
	regular := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(regular, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	dirOnly := t.TempDir()

	// lstat fakes for hostServiceLockPath.
	absent := func(string) (fs.FileInfo, error) { return nil, fs.ErrNotExist }
	present := func(name string) (fs.FileInfo, error) {
		if name != hostServiceLockPath {
			t.Errorf("lstat(%q), want only %q", name, hostServiceLockPath)
		}
		return os.Lstat(regular)
	}
	notRegular := func(string) (fs.FileInfo, error) { return os.Lstat(dirOnly) }

	const tmp = "/tmp-test"
	tests := []struct {
		name    string
		env     map[string]string
		lstat   func(string) (fs.FileInfo, error)
		want    lockTarget
		wantErr string
	}{
		{
			name:  "runtime directory",
			env:   map[string]string{"RUNTIME_DIRECTORY": "/run/atlas", "XDG_RUNTIME_DIR": "/run/user/1000"},
			lstat: present,
			want:  lockTarget{path: "/run/atlas/controller.lock", create: true},
		},
		{
			name:  "runtime directory list uses first element",
			env:   map[string]string{"RUNTIME_DIRECTORY": "/run/atlas:/run/other"},
			lstat: absent,
			want:  lockTarget{path: "/run/atlas/controller.lock", create: true},
		},
		{
			name:    "relative runtime directory is fatal",
			env:     map[string]string{"RUNTIME_DIRECTORY": "run/atlas", "XDG_RUNTIME_DIR": "/run/user/1000"},
			lstat:   absent,
			wantErr: "invalid RUNTIME_DIRECTORY: must be an absolute path",
		},
		{
			name:    "runtime directory list with relative first element is fatal",
			env:     map[string]string{"RUNTIME_DIRECTORY": ":/run/atlas"},
			lstat:   absent,
			wantErr: "invalid RUNTIME_DIRECTORY: must be an absolute path",
		},
		{
			name:  "service lock file present is opened without create",
			env:   map[string]string{"XDG_RUNTIME_DIR": "/run/user/1000"},
			lstat: present,
			want:  lockTarget{path: hostServiceLockPath},
		},
		{
			name:  "service lock path not a regular file is ignored",
			env:   map[string]string{"XDG_RUNTIME_DIR": "/run/user/1000"},
			lstat: notRegular,
			want:  lockTarget{path: "/run/user/1000/atlas/controller.lock", create: true, mkdir: true},
		},
		{
			name:  "xdg runtime dir",
			env:   map[string]string{"XDG_RUNTIME_DIR": "/run/user/1000"},
			lstat: absent,
			want:  lockTarget{path: "/run/user/1000/atlas/controller.lock", create: true, mkdir: true},
		},
		{
			name:  "relative xdg runtime dir falls back to temp",
			env:   map[string]string{"XDG_RUNTIME_DIR": "relative"},
			lstat: absent,
			want:  lockTarget{path: "/tmp-test/atlas-1000/controller.lock", create: true, mkdir: true},
		},
		{
			name:  "empty environment uses temp dir with uid",
			env:   map[string]string{"RUNTIME_DIRECTORY": "", "XDG_RUNTIME_DIR": ""},
			lstat: absent,
			want:  lockTarget{path: "/tmp-test/atlas-1000/controller.lock", create: true, mkdir: true},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := instanceLockPath(envLookup(tt.env), tt.lstat, 1000, tmp)
			if tt.wantErr != "" {
				if err == nil || err.Error() != tt.wantErr {
					t.Fatalf("instanceLockPath() error = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("instanceLockPath() error = %v", err)
			}
			if got != tt.want {
				t.Errorf("instanceLockPath() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestHeldErrorPID(t *testing.T) {
	tests := []struct {
		content string
		want    string
	}{
		{"1234\n", "another Atlas controller is running: lock /x/controller.lock is held (pid 1234 according to the lock file); stop it before starting another controller"},
		{"", "another Atlas controller is running: lock /x/controller.lock is held; stop it before starting another controller"},
		{"garbage", "another Atlas controller is running: lock /x/controller.lock is held; stop it before starting another controller"},
		{"-5\n", "another Atlas controller is running: lock /x/controller.lock is held; stop it before starting another controller"},
	}
	for _, tt := range tests {
		err := heldError("/x/controller.lock", []byte(tt.content))
		if !errors.Is(err, errControllerRunning) {
			t.Errorf("heldError(%q) is not errControllerRunning", tt.content)
		}
		if err.Error() != tt.want {
			t.Errorf("heldError(%q) = %q, want %q", tt.content, err, tt.want)
		}
	}
}
