package main

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"

	atlasdocker "github.com/rizkyagungnurbaskoro/atlas/internal/docker"
)

// mockInitializationManager records initialization operations.
type mockInitializationManager struct {
	status atlasdocker.ProxyStatus
	calls  []string
	errors map[string]error
}

func (m *mockInitializationManager) record(call string) {
	m.calls = append(m.calls, call)
}

func (m *mockInitializationManager) failure(operation string) error {
	if m.errors == nil {
		return nil
	}
	return m.errors[operation]
}

func (m *mockInitializationManager) EnsureAtlasNetwork(
	ctx context.Context,
) error {
	m.record("network")
	return m.failure("network")
}

func (m *mockInitializationManager) InspectAtlasProxy(
	ctx context.Context,
) (atlasdocker.ProxyStatus, error) {
	m.record("inspect")
	if err := m.failure("inspect"); err != nil {
		return atlasdocker.ProxyStatus{}, err
	}
	return m.status, nil
}

func (m *mockInitializationManager) CreateAtlasProxy(
	ctx context.Context,
	configPath string,
) (string, error) {
	m.record("create")
	if err := m.failure("create"); err != nil {
		return "", err
	}

	if m.status.Exists {
		return "", fmt.Errorf("proxy already exists")
	}

	m.status.Exists = true
	return "mock-proxy-id", nil
}

func (m *mockInitializationManager) StartAtlasProxy(
	ctx context.Context,
	configPath string,
) error {
	m.record("start")
	if err := m.failure("start"); err != nil {
		return err
	}

	if !m.status.Exists {
		return fmt.Errorf("proxy does not exist")
	}

	m.status.Running = true
	return nil
}

func (m *mockInitializationManager) EnsureAtlasProxyRestartPolicy(
	ctx context.Context,
) error {
	m.record("restart-policy")
	if err := m.failure("restart-policy"); err != nil {
		return err
	}

	if !m.status.Exists {
		return fmt.Errorf("proxy does not exist")
	}

	return nil
}

func (m *mockInitializationManager) ValidateRunningProxy(
	ctx context.Context,
) error {
	m.record("validate")
	if err := m.failure("validate"); err != nil {
		return err
	}

	if !m.status.Running {
		return fmt.Errorf("proxy is not running")
	}

	return nil
}

var _ initializationManager = (*mockInitializationManager)(nil)

// Ensure the mock implements the complete initialization interface.
func TestMockInitializationManagerInterface(t *testing.T) {
	var manager initializationManager = &mockInitializationManager{}
	if manager == nil {
		t.Fatal("mock manager is nil")
	}
}

func TestInitializeInfrastructureScenarios(t *testing.T) {
	tests := []struct {
		name          string
		initialStatus atlasdocker.ProxyStatus
		expectedCalls []string
	}{
		{
			name: "existing running proxy",
			initialStatus: atlasdocker.ProxyStatus{
				Exists:  true,
				Running: true,
				Image:   "nginx:stable-alpine",
			},
			expectedCalls: []string{
				"network",
				"inspect",
				"start",
				"restart-policy",
				"validate",
				"readiness",
			},
		},
		{
			name: "missing proxy",
			initialStatus: atlasdocker.ProxyStatus{
				Exists: false,
			},
			expectedCalls: []string{
				"network",
				"inspect",
				"create",
				"start",
				"restart-policy",
				"validate",
				"readiness",
			},
		},
		{
			name: "existing stopped proxy",
			initialStatus: atlasdocker.ProxyStatus{
				Exists:  true,
				Running: false,
				Image:   "nginx:stable-alpine",
			},
			expectedCalls: []string{
				"network",
				"inspect",
				"start",
				"restart-policy",
				"validate",
				"readiness",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			manager := &mockInitializationManager{
				status: tt.initialStatus,
			}

			checkReady := func(ctx context.Context) error {
				manager.record("readiness")
				return nil
			}

			err := initializeInfrastructure(
				context.Background(),
				manager,
				"/tmp/atlas-test/default.conf",
				checkReady,
			)
			if err != nil {
				t.Fatalf("initializeInfrastructure failed: %v", err)
			}

			if !reflect.DeepEqual(manager.calls, tt.expectedCalls) {
				t.Fatalf(
					"unexpected initialization sequence:\nexpected: %v\nactual:   %v",
					tt.expectedCalls,
					manager.calls,
				)
			}

			if !manager.status.Exists || !manager.status.Running {
				t.Fatal("proxy is not running after initialization")
			}
		})
	}
}

func TestInitializeInfrastructureFailures(t *testing.T) {
	tests := []struct {
		name          string
		initialStatus atlasdocker.ProxyStatus
		failAt        string
		expectedCalls []string
	}{
		{
			name:   "network failure",
			failAt: "network",
			expectedCalls: []string{
				"network",
			},
		},
		{
			name:   "proxy inspection failure",
			failAt: "inspect",
			expectedCalls: []string{
				"network",
				"inspect",
			},
		},
		{
			name:   "proxy creation failure",
			failAt: "create",
			expectedCalls: []string{
				"network",
				"inspect",
				"create",
			},
		},
		{
			name: "proxy startup failure",
			initialStatus: atlasdocker.ProxyStatus{
				Exists: true,
			},
			failAt: "start",
			expectedCalls: []string{
				"network",
				"inspect",
				"start",
			},
		},
		{
			name: "proxy restart-policy failure",
			initialStatus: atlasdocker.ProxyStatus{
				Exists: true,
			},
			failAt: "restart-policy",
			expectedCalls: []string{
				"network",
				"inspect",
				"start",
				"restart-policy",
			},
		},
		{
			name: "Nginx validation failure",
			initialStatus: atlasdocker.ProxyStatus{
				Exists: true,
			},
			failAt: "validate",
			expectedCalls: []string{
				"network",
				"inspect",
				"start",
				"restart-policy",
				"validate",
			},
		},
		{
			name: "HTTP readiness failure",
			initialStatus: atlasdocker.ProxyStatus{
				Exists: true,
			},
			failAt: "readiness",
			expectedCalls: []string{
				"network",
				"inspect",
				"start",
				"restart-policy",
				"validate",
				"readiness",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			manager := &mockInitializationManager{
				status: tt.initialStatus,
				errors: map[string]error{
					tt.failAt: fmt.Errorf(
						"injected %s failure",
						tt.failAt,
					),
				},
			}

			checkReady := func(ctx context.Context) error {
				manager.record("readiness")
				return manager.failure("readiness")
			}

			err := initializeInfrastructure(
				context.Background(),
				manager,
				"/tmp/atlas-test/default.conf",
				checkReady,
			)
			if err == nil {
				t.Fatal("expected initialization to fail")
			}

			if !strings.Contains(err.Error(), tt.failAt) {
				t.Fatalf(
					"error %q does not identify failed operation %q",
					err,
					tt.failAt,
				)
			}

			if !reflect.DeepEqual(manager.calls, tt.expectedCalls) {
				t.Fatalf(
					"unexpected operations:\nexpected: %v\nactual:   %v",
					tt.expectedCalls,
					manager.calls,
				)
			}
		})
	}
}
