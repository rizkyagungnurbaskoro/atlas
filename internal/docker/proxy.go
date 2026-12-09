package docker

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
	"github.com/rizkyagungnurbaskoro/atlas/internal/appaddr"
)

// ProxyRoute describes an application exposed through the proxy.
type ProxyRoute struct {
	Name          string
	Hostname      string
	ContainerPort uint16
}

var proxyAppNamePattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,39}$`)

// Skip reasons reported in SkippedRoute.Reason. The vocabulary is fixed
// so callers can display or match it; it never contains label values.
const (
	skipIncompleteLabels = "incomplete route labels"
	skipInvalidPort      = "invalid route port"
	skipInvalidName      = "invalid app name"
	skipHostnameMismatch = "hostname mismatch"
	skipDuplicateHost    = "duplicate hostname"
)

// SkippedRoute describes an Atlas-managed container on atlas-network
// that was deliberately left out of the proxy configuration.
type SkippedRoute struct {
	// Container is the short (12-character) container ID. The name is
	// not used because an invalid name is itself untrusted input.
	Container string
	// Reason is one of the fixed skip reasons; it never contains
	// container names or label values.
	Reason string
}

// DiscoverProxyRoutes finds running Atlas applications
// connected to the shared Atlas Docker network.
//
// Containers with invalid routing metadata, or whose hostnames
// collide, are skipped instead of failing discovery, so one bad
// container cannot block routing for every other application.
// ReconcileProxyConfig reports what was skipped. A failure to list
// containers is always an error, never an empty route set.
func (m *Manager) DiscoverProxyRoutes(ctx context.Context) ([]ProxyRoute, error) {
	routes, _, err := m.discoverProxyRoutes(ctx)
	return routes, err
}

// discoverProxyRoutes lists running containers and selects routes.
func (m *Manager) discoverProxyRoutes(
	ctx context.Context,
) ([]ProxyRoute, []SkippedRoute, error) {
	// The default list contains running containers only.
	result, err := m.client.ContainerList(
		ctx,
		client.ContainerListOptions{},
	)
	if err != nil {
		return nil, nil, fmt.Errorf("list containers for proxy: %w", err)
	}

	routes, skipped := selectProxyRoutes(result.Items, m.baseDomain())
	return routes, skipped, nil
}

// shortContainerID returns the 12-character form of a container ID.
func shortContainerID(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

// selectProxyRoutes applies the routing rules to listed containers for
// the base domain baseDomain. It is pure and deterministic: routes are
// sorted by hostname and skipped entries by short container ID. Every container that shares a
// hostname with another valid container is skipped, so no container
// wins a collision by list order.
func selectProxyRoutes(items []container.Summary, baseDomain string) ([]ProxyRoute, []SkippedRoute) {
	var (
		valid   []ProxyRoute
		validID []string
		skipped []SkippedRoute
	)
	hostCount := make(map[string]int)

	for _, item := range items {
		// Ignore containers not managed by Atlas.
		if item.Labels[labelManaged] != "true" {
			continue
		}

		// Only route containers on atlas-network.
		if item.NetworkSettings == nil {
			continue
		}
		if _, ok := item.NetworkSettings.Networks[atlasNetworkName]; !ok {
			continue
		}

		// Legacy Atlas containers may have no routing labels at all.
		// They are intentionally unrouted, not misconfigured.
		_, hasHostname := item.Labels[labelRouteHostname]
		_, hasPort := item.Labels[labelRoutePort]
		if !hasHostname && !hasPort {
			continue
		}

		var name string
		if len(item.Names) > 0 {
			name = strings.TrimPrefix(item.Names[0], "/")
		}

		id := shortContainerID(item.ID)
		route, reason := proxyRouteFromLabels(name, item.Labels, baseDomain)
		if reason != "" {
			skipped = append(skipped, SkippedRoute{Container: id, Reason: reason})
			continue
		}

		hostCount[route.Hostname]++
		valid = append(valid, route)
		validID = append(validID, id)
	}

	var routes []ProxyRoute
	for i, route := range valid {
		if hostCount[route.Hostname] > 1 {
			skipped = append(skipped, SkippedRoute{
				Container: validID[i],
				Reason:    skipDuplicateHost,
			})
			continue
		}
		routes = append(routes, route)
	}

	// Keep ordering deterministic.
	sort.Slice(routes, func(i, j int) bool {
		return routes[i].Hostname < routes[j].Hostname
	})
	sort.Slice(skipped, func(i, j int) bool {
		if skipped[i].Container != skipped[j].Container {
			return skipped[i].Container < skipped[j].Container
		}
		return skipped[i].Reason < skipped[j].Reason
	})

	return routes, skipped
}

// proxyRouteFromLabels validates routing metadata before it can reach
// Nginx. The hostname label must be exactly <name>.<baseDomain>, so a
// label can never widen routing beyond the configured base domain. It
// returns a skip reason, or "" when the route is valid.
func proxyRouteFromLabels(
	name string,
	labels map[string]string,
	baseDomain string,
) (ProxyRoute, string) {
	hostname, hasHostname := labels[labelRouteHostname]
	portText, hasPort := labels[labelRoutePort]

	if !hasHostname || !hasPort {
		return ProxyRoute{}, skipIncompleteLabels
	}

	if !proxyAppNamePattern.MatchString(name) {
		return ProxyRoute{}, skipInvalidName
	}

	if hostname != appaddr.Hostname(name, baseDomain) {
		return ProxyRoute{}, skipHostnameMismatch
	}

	port, err := strconv.ParseUint(portText, 10, 16)
	if err != nil || port == 0 {
		return ProxyRoute{}, skipInvalidPort
	}

	return ProxyRoute{
		Name:          name,
		Hostname:      hostname,
		ContainerPort: uint16(port),
	}, ""
}

// proxyMaxBodySize is the request body limit of every generated
// application server block (docs/adr/0013-proxy-upload-limit.md).
// Nginx answers larger requests with 413 before the app sees them.
// Applications must still enforce their own, smaller limits.
const proxyMaxBodySize = "12m"

// GenerateNginxAppServers builds the Nginx server blocks for Atlas
// routes under the default base domain. It does not modify the running
// proxy.
func GenerateNginxAppServers(routes []ProxyRoute) (string, error) {
	return generateNginxAppServers(routes, appaddr.DefaultBaseDomain)
}

// generateNginxAppServers builds the Nginx server blocks for routes
// under baseDomain. Every route is re-validated (defense in depth): its
// hostname must be exactly <name>.<baseDomain>.
func generateNginxAppServers(routes []ProxyRoute, baseDomain string) (string, error) {
	if !appaddr.ValidBaseDomain(baseDomain) {
		return "", fmt.Errorf("invalid proxy base domain")
	}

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
			route.Hostname != appaddr.Hostname(route.Name, baseDomain) ||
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

     client_max_body_size %s;

     location / {
         set $atlas_upstream http://%s:%d;
         proxy_pass $atlas_upstream;

         proxy_set_header Host $host;
         proxy_set_header X-Real-IP $remote_addr;
         proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
         proxy_set_header X-Forwarded-Proto $scheme;
     }
 }
 `, route.Hostname, proxyMaxBodySize, route.Name, route.ContainerPort)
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
	config, err := generateNginxConfig(routes, m.baseDomain())
	if err != nil {
		return "", fmt.Errorf(
			"generate Nginx configuration: %w",
			err,
		)
	}

	return config, nil
}

// GenerateNginxConfig generates a complete Nginx configuration under the
// default base domain, including the fallback 404 server.
func GenerateNginxConfig(routes []ProxyRoute) (string, error) {
	return generateNginxConfig(routes, appaddr.DefaultBaseDomain)
}

// generateNginxConfig generates a complete Nginx configuration for
// routes under baseDomain, including the fallback 404 server.
func generateNginxConfig(routes []ProxyRoute, baseDomain string) (string, error) {
	appServers, err := generateNginxAppServers(routes, baseDomain)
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
