//go:build unix

package main

import (
	"os"
	"syscall"
	"testing"
)

// The hardened proxy reads the bind-mounted configuration without
// DAC_OVERRIDE, so the file must be world-readable even under a
// restrictive umask.
func TestEnsureNginxConfigIsWorldReadableUnderUmask(t *testing.T) {
	t.Setenv("ATLAS_HOME", t.TempDir())

	old := syscall.Umask(0o077)
	defer syscall.Umask(old)

	configPath, err := ensureNginxConfig()
	if err != nil {
		t.Fatalf("ensureNginxConfig: %v", err)
	}

	info, err := os.Stat(configPath)
	if err != nil {
		t.Fatalf("stat config: %v", err)
	}
	if got := info.Mode().Perm(); got != 0o644 {
		t.Fatalf("config mode = %#o, want 0644", got)
	}
}
