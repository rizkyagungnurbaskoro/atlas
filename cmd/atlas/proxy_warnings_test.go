package main

import (
	"bytes"
	"context"
	"reflect"
	"testing"

	atlasdocker "github.com/rizkyagungnurbaskoro/atlas/internal/docker"
)

func TestWriteProxyWarnings(t *testing.T) {
	var out bytes.Buffer
	writeProxyWarnings(&out, nil)
	if out.Len() != 0 {
		t.Fatalf("no warnings wrote %q, want nothing", out.String())
	}

	writeProxyWarnings(&out, []string{"first", "second"})
	if got, want := out.String(), "Warning: first\nWarning: second\n"; got != want {
		t.Fatalf("output = %q, want %q", got, want)
	}
}

// A proxy with upgrade warnings (legacy image, no hardening) still
// initializes: warnings never fail init or change its steps.
func TestInitializeInfrastructureWithProxyWarnings(t *testing.T) {
	manager := &mockInitializationManager{
		status: atlasdocker.ProxyStatus{
			Exists:   true,
			Running:  true,
			Image:    "nginx:stable-alpine",
			Warnings: []string{"atlas-proxy was created without runtime hardening"},
		},
	}

	err := initializeInfrastructure(context.Background(), manager, "/tmp/atlas-test/default.conf",
		func(context.Context) error {
			manager.record("readiness")
			return nil
		})
	if err != nil {
		t.Fatalf("initializeInfrastructure = %v, want nil", err)
	}

	want := []string{"network", "inspect", "start", "restart-policy", "validate", "readiness"}
	if !reflect.DeepEqual(manager.calls, want) {
		t.Fatalf("calls = %v, want %v", manager.calls, want)
	}
}
