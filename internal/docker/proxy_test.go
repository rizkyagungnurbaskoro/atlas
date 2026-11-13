package docker

import (
	"strings"
	"testing"
)

func TestGenerateNginxConfig(t *testing.T) {
	routes := []ProxyRoute{
		{
			Name:          "beta",
			Hostname:      "beta.localhost",
			ContainerPort: 3000,
		},
		{
			Name:          "alpha",
			Hostname:      "alpha.localhost",
			ContainerPort: 80,
		},
	}

	config, err := GenerateNginxConfig(routes)
	if err != nil {
		t.Fatalf("generate config: %v", err)
	}

	// Verify unknown hostnames are rejected.
	if !strings.Contains(config, "listen 80 default_server;") ||
		!strings.Contains(config, "return 404;") {
		t.Fatal("missing default 404 server")
	}

	// Verify both applications have routes.
	expected := []string{
		"server_name alpha.localhost;",
		"proxy_pass http://alpha:80;",
		"server_name beta.localhost;",
		"proxy_pass http://beta:3000;",
	}

	for _, value := range expected {
		if !strings.Contains(config, value) {
			t.Errorf("missing Nginx configuration: %s", value)
		}
	}

	// Verify alphabetical ordering.
	alpha := strings.Index(config, "server_name alpha.localhost;")
	beta := strings.Index(config, "server_name beta.localhost;")

	if alpha == -1 || beta == -1 || alpha >= beta {
		t.Fatal("routes are not sorted alphabetically")
	}

	// Verify the input slice was not reordered.
	if routes[0].Name != "beta" {
		t.Fatal("generator modified the original routes")
	}

	// Verify deterministic output.
	again, err := GenerateNginxConfig([]ProxyRoute{
		routes[1],
		routes[0],
	})
	if err != nil {
		t.Fatalf("generate config again: %v", err)
	}

	if config != again {
		t.Fatal("configuration differs for the same routes")
	}
}

func TestGenerateNginxConfigInvalidRoutes(t *testing.T) {
	valid := ProxyRoute{
		Name:          "myapp",
		Hostname:      "myapp.localhost",
		ContainerPort: 80,
	}

	tests := []struct {
		name   string
		routes []ProxyRoute
	}{
		{
			name: "duplicate hostname",
			routes: []ProxyRoute{
				valid,
				valid,
			},
		},
		{
			name: "invalid hostname",
			routes: []ProxyRoute{
				{
					Name:          "myapp",
					Hostname:      "evil.example.com",
					ContainerPort: 80,
				},
			},
		},
		{
			name: "invalid application name",
			routes: []ProxyRoute{
				{
					Name:          "../myapp",
					Hostname:      "../myapp.localhost",
					ContainerPort: 80,
				},
			},
		},
		{
			name: "zero container port",
			routes: []ProxyRoute{
				{
					Name:          "myapp",
					Hostname:      "myapp.localhost",
					ContainerPort: 0,
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			config, err := GenerateNginxConfig(tt.routes)

			if err == nil {
				t.Fatal("expected validation error")
			}

			if config != "" {
				t.Fatal("expected empty config on error")
			}
		})
	}
}

func TestGenerateNginxConfigNoRoutes(t *testing.T) {
	config, err := GenerateNginxConfig(nil)
	if err != nil {
		t.Fatalf("generate empty config: %v", err)
	}

	if !strings.Contains(config, "return 404;") {
		t.Fatal("missing default 404 server")
	}

	if strings.Count(config, "server {") != 1 {
		t.Fatal("expected only the default server")
	}
}
