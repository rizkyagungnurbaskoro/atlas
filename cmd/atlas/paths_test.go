
package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAtlasHomeExplicitOverride(t *testing.T) {
	expected := t.TempDir()
	t.Setenv("ATLAS_HOME", expected)

	actual, err := atlasHome()
	if err != nil {
		t.Fatalf("atlasHome failed: %v", err)
	}

	if actual != expected {
		t.Fatalf("expected %q, got %q", expected, actual)
	}
}

func TestAtlasHomeWorkingDirectory(t *testing.T) {
	t.Setenv("ATLAS_HOME", "")

	expected, err := os.Getwd()
	if err != nil {
		t.Fatalf("get working directory: %v", err)
	}

	actual, err := atlasHome()
	if err != nil {
		t.Fatalf("atlasHome failed: %v", err)
	}

	if actual != expected {
		t.Fatalf("expected %q, got %q", expected, actual)
	}
}

func TestAtlasNginxConfigPath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("ATLAS_HOME", home)

	expected := filepath.Join(
		home,
		".atlas-local",
		"nginx",
		"default.conf",
	)

	actual, err := atlasNginxConfigPath()
	if err != nil {
		t.Fatalf("atlasNginxConfigPath failed: %v", err)
	}

	if actual != expected {
		t.Fatalf("expected %q, got %q", expected, actual)
	}
}

