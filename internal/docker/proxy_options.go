package docker

import "strconv"

// proxyOptions defines the Docker resources used when
// creating an Atlas Nginx proxy.
//
// Production uses fixed defaults. Tests may supply isolated
// names and ports to avoid modifying existing infrastructure.
type proxyOptions struct {
	ContainerName string
	NetworkName   string
	Image         string
	HostIP        string
	HostPort      string
}

// defaultProxyOptions returns the production Atlas
// proxy configuration.
func defaultProxyOptions() proxyOptions {
	return proxyOptions{
		ContainerName: atlasProxyContainer,
		NetworkName:   atlasNetworkName,
		Image:         atlasProxyImage,
		HostIP:        "127.0.0.1",
		HostPort:      "8080",
	}
}

// proxyOptions returns the production proxy configuration with the host
// address replaced by the configured proxy address, if any. A Manager
// without one (including one built directly in tests) uses the defaults.
func (m *Manager) proxyOptions() proxyOptions {
	opts := defaultProxyOptions()
	if addr := m.cfg.ProxyAddr; addr.IsValid() {
		opts.HostIP = addr.Addr().String()
		opts.HostPort = strconv.Itoa(int(addr.Port()))
	}
	return opts
}
