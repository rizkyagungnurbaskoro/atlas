package docker

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/moby/moby/client"
)

// ProxyRoute describes an application exposed through the proxy.
type ProxyRoute struct {
	Name          string
	Hostname      string
	ContainerPort uint16
}

var proxyAppNamePattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,39}$`)

// DiscoverProxyRoutes finds running Atlas applications
// connected to the shared Atlas Docker network.
func (m *Manager) DiscoverProxyRoutes(ctx context.Context) ([]ProxyRoute, error) {
	result, err := m.client.ContainerList(
		ctx,
		client.ContainerListOptions{},
	)
	if err != nil {
		return nil, fmt.Errorf("list containers for proxy: %w", err)
	}

	var routes []ProxyRoute

	for _, item := range result.Items {
		// Ignore containers not managed by Atlas.
		if item.Labels["atlas.managed"] != "true" {
			continue
		}

		// Only route containers on atlas-network.
		if item.NetworkSettings == nil {
			continue
		}
		if _, ok := item.NetworkSettings.Networks[atlasNetworkName]; !ok {
			continue
		}

		// Legacy Atlas containers may not have routing labels.
		// Skip them rather than rejecting the entire configuration.
		hostname, hasHostname := item.Labels["atlas.route.hostname"]
		portText, hasPort := item.Labels["atlas.route.port"]

		if !hasHostname && !hasPort {
			continue
		}

		// Incomplete routing metadata is still an error.
		if !hasHostname || !hasPort {
			return nil, fmt.Errorf(
				"incomplete proxy routing labels for container %s",
				item.ID,
			)
		}

		if len(item.Names) == 0 {
			return nil, fmt.Errorf("Atlas container %s has no name", item.ID)
		}

		name := strings.TrimPrefix(item.Names[0], "/")

		// Validate metadata before using it in Nginx.
		if !proxyAppNamePattern.MatchString(name) ||
			hostname != name+".localhost" {
			return nil, fmt.Errorf("invalid proxy hostname for %s", name)
		}

		port, err := strconv.ParseUint(
			portText, 10, 16,
		)
		if err != nil || port == 0 {
			return nil, fmt.Errorf("invalid proxy port for %s", name)
		}

		routes = append(routes, ProxyRoute{
			Name:          name,
			Hostname:      hostname,
			ContainerPort: uint16(port),
		})
	}

	// Keep route ordering deterministic.
	sort.Slice(routes, func(i, j int) bool {
		return routes[i].Hostname < routes[j].Hostname
	})

	return routes, nil
}

// GenerateNginxConfig builds an Nginx configuration from Atlas routes.
// It does not modify the running proxy.
func GenerateNginxAppServers(routes []ProxyRoute) (string, error) {
	// Sort a copy to avoid modifying the caller's routes.
	ordered := append([]ProxyRoute(nil), routes...)

	sort.Slice(ordered, func(i, j int) bool {
		return ordered[i].Hostname < ordered[j].Hostname
	})

	var builder strings.Builder

	seen := make(map[string]bool)

	for _, route := range ordered {
		// Validate before inserting values into Nginx config.
		if !proxyAppNamePattern.MatchString(route.Name) ||
			route.Hostname != route.Name+".localhost" ||
			route.ContainerPort == 0 {
			return "", fmt.Errorf(
				"invalid proxy route for %q",
				route.Name,
			)
		}

		if seen[route.Hostname] {
			return "", fmt.Errorf(
				"duplicate proxy hostname: %s",
				route.Hostname,
			)
		}
		seen[route.Hostname] = true

		// The upstream is a variable resolved per request through
		// Docker's embedded DNS (127.0.0.11). A stopped or missing app
		// then yields 502 instead of preventing Nginx from starting or
		// reloading, and an app restarted with a new IP is found again
		// once the cached answer expires. proxy_pass has no URI part,
		// so the original request URI is passed unchanged.
		fmt.Fprintf(&builder, `
 server {
     listen 80;
     server_name %s;

     resolver 127.0.0.11 valid=10s ipv6=off;
     resolver_timeout 5s;

     location / {
         set $atlas_upstream http://%s:%d;
         proxy_pass $atlas_upstream;

         proxy_set_header Host $host;
         proxy_set_header X-Real-IP $remote_addr;
         proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
         proxy_set_header X-Forwarded-Proto $scheme;
     }
 }
 `, route.Hostname, route.Name, route.ContainerPort)
	}

	return builder.String(), nil
}

// BuildProxyConfig discovers running Atlas applications
// and generates their Nginx configuration.
//
// This operation is read-only. It does not modify the proxy.
func (m *Manager) BuildProxyConfig(ctx context.Context) (string, error) {
	// Step 1: Discover running Atlas applications.
	routes, err := m.DiscoverProxyRoutes(ctx)
	if err != nil {
		return "", fmt.Errorf(
			"discover proxy routes: %w",
			err,
		)
	}

	// Step 2: Generate Nginx configuration.
	config, err := GenerateNginxConfig(routes)
	if err != nil {
		return "", fmt.Errorf(
			"generate Nginx configuration: %w",
			err,
		)
	}

	return config, nil
}

// GenerateNginxConfig generates a complete Nginx configuration,
// including the fallback 404 server.
func GenerateNginxConfig(routes []ProxyRoute) (string, error) {
	appServers, err := GenerateNginxAppServers(routes)
	if err != nil {
		return "", err
	}

	defaultServer := `server {
     listen 80 default_server;
     server_name _;
     return 404;
 }
 `

	return defaultServer + appServers, nil
}
