package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestEnsureNginxConfigCreatesFile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("ATLAS_HOME", home)

	configPath, err := ensureNginxConfig()
	if err != nil {
		t.Fatalf("ensureNginxConfig failed: %v", err)
	}

	expectedPath := filepath.Join(
		home, ".atlas-local", "nginx", "default.conf",
	)

	if configPath != expectedPath {
		t.Fatalf("expected path %q, got %q", expectedPath, configPath)
	}

	content, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("read Nginx configuration: %v", err)
	}

	if string(content) != defaultNginxConfig {
		t.Fatalf("unexpected Nginx configuration content: %q", content)
	}
}

func TestEnsureNginxConfigPreservesExistingFile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("ATLAS_HOME", home)

	configPath, err := ensureNginxConfig()
	if err != nil {
		t.Fatalf("initial creation failed: %v", err)
	}

	customConfig := []byte("# Existing user configuration\n")

	if err := os.WriteFile(configPath, customConfig, 0644); err != nil {
		t.Fatalf("write custom configuration: %v", err)
	}

	if _, err := ensureNginxConfig(); err != nil {
		t.Fatalf("second initialization failed: %v", err)
	}

	actual, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("read preserved configuration: %v", err)
	}

	if string(actual) != string(customConfig) {
		t.Fatal("existing Nginx configuration was overwritten")
	}
}

func TestEnsureNginxConfigRejectsDirectory(t *testing.T) {
	home := t.TempDir()
	t.Setenv("ATLAS_HOME", home)

	configPath, err := atlasNginxConfigPath()
	if err != nil {
		t.Fatalf("resolve configuration path: %v", err)
	}

	if err := os.MkdirAll(configPath, 0755); err != nil {
		t.Fatalf("create directory at configuration path: %v", err)
	}

	if _, err := ensureNginxConfig(); err == nil {
		t.Fatal("expected error for directory configuration path")
	}
}
