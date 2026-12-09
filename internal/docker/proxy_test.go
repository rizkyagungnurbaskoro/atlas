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
		"set $atlas_upstream http://alpha:80;",
		"server_name beta.localhost;",
		"set $atlas_upstream http://beta:3000;",
	}

	for _, value := range expected {
		if !strings.Contains(config, value) {
			t.Errorf("missing Nginx configuration: %s", value)
		}
	}

	// Every app server resolves its upstream at request time, so a
	// stopped app cannot block Nginx start or reload.
	for _, directive := range []string{
		"resolver 127.0.0.11 valid=10s ipv6=off;",
		"resolver_timeout 5s;",
		"proxy_pass $atlas_upstream;",
	} {
		if got := strings.Count(config, directive); got != len(routes) {
			t.Errorf("%q appears %d times, want %d", directive, got, len(routes))
		}
	}

	// No static upstream may remain: Nginx resolves those at startup.
	if strings.Contains(config, "proxy_pass http://") {
		t.Error("configuration still contains a static proxy_pass upstream")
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

// TestGenerateNginxAppServersGolden pins the exact server block,
// including runtime upstream resolution through Docker's embedded DNS.
func TestGenerateNginxAppServersGolden(t *testing.T) {
	got, err := GenerateNginxAppServers([]ProxyRoute{
		{Name: "alpha", Hostname: "alpha.localhost", ContainerPort: 8080},
	})
	if err != nil {
		t.Fatalf("generate app servers: %v", err)
	}

	const want = `
 server {
     listen 80;
     server_name alpha.localhost;

     resolver 127.0.0.11 valid=10s ipv6=off;
     resolver_timeout 5s;

     client_max_body_size 12m;

     location / {
         set $atlas_upstream http://alpha:8080;
         proxy_pass $atlas_upstream;

         proxy_set_header Host $host;
         proxy_set_header X-Real-IP $remote_addr;
         proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
         proxy_set_header X-Forwarded-Proto $scheme;
     }
 }
 `

	if got != want {
		t.Fatalf("app server block mismatch:\n got %q\nwant %q", got, want)
	}
}

// TestGenerateNginxConfigRejectsInjection ensures values that could
// break out of the set/proxy_pass directives never reach the template.
func TestGenerateNginxConfigRejectsInjection(t *testing.T) {
	names := []string{
		"app;resolver 8.8.8.8",
		"app$host",
		"app{}",
		"app\nproxy_pass",
		"app http://evil",
		"App",
	}

	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			config, err := GenerateNginxConfig([]ProxyRoute{{
				Name:          name,
				Hostname:      name + ".localhost",
				ContainerPort: 80,
			}})
			if err == nil {
				t.Fatalf("expected route %q to be rejected", name)
			}
			if config != "" {
				t.Fatal("expected empty config on error")
			}
		})
	}
}

// TestGenerateNginxAppServersBodyLimit checks every app block carries the
// 12m request limit, and that it is the only place the limit appears.
func TestGenerateNginxAppServersBodyLimit(t *testing.T) {
	got, err := GenerateNginxAppServers([]ProxyRoute{
		{Name: "alpha", Hostname: "alpha.localhost", ContainerPort: 8080},
		{Name: "beta", Hostname: "beta.localhost", ContainerPort: 8000},
	})
	if err != nil {
		t.Fatalf("generate app servers: %v", err)
	}

	if n := strings.Count(got, "server {"); n != 2 {
		t.Fatalf("server blocks = %d, want 2", n)
	}
	if n := strings.Count(got, "client_max_body_size 12m;"); n != 2 {
		t.Fatalf("client_max_body_size 12m directives = %d, want 2", n)
	}
}

// TestGenerateNginxConfigDefaultServerHasNoBodyLimit pins that the
// default 404 server is unchanged by the application body limit.
func TestGenerateNginxConfigDefaultServerHasNoBodyLimit(t *testing.T) {
	config, err := GenerateNginxConfig(nil)
	if err != nil {
		t.Fatalf("generate empty config: %v", err)
	}
	if strings.Contains(config, "client_max_body_size") {
		t.Fatal("default server must not set client_max_body_size")
	}
}
