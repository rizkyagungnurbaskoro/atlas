package main

import (
	"net/netip"
	"testing"

	"github.com/moby/moby/api/types/network"
)

func TestPublishesProxyPort(t *testing.T) {
	port := network.MustParsePort("80/tcp")
	loopback := netip.MustParseAddr("127.0.0.1")

	tests := []struct {
		name  string
		ports network.PortMap
		want  bool
	}{
		{name: "nil map"},
		{name: "no 80/tcp", ports: network.PortMap{network.MustParsePort("443/tcp"): {{HostIP: loopback, HostPort: "8080"}}}},
		{name: "loopback 8080", ports: network.PortMap{port: {{HostIP: loopback, HostPort: "8080"}}}, want: true},
		{name: "wrong host port", ports: network.PortMap{port: {{HostIP: loopback, HostPort: "18080"}}}},
		{name: "all interfaces", ports: network.PortMap{port: {{HostIP: netip.MustParseAddr("0.0.0.0"), HostPort: "8080"}}}},
		{name: "unset host IP", ports: network.PortMap{port: {{HostPort: "8080"}}}},
		{
			name: "loopback among several",
			ports: network.PortMap{port: {
				{HostIP: netip.MustParseAddr("::1"), HostPort: "8080"},
				{HostIP: loopback, HostPort: "8080"},
			}},
			want: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := publishesProxyPort(tt.ports); got != tt.want {
				t.Fatalf("publishesProxyPort(%v) = %v, want %v", tt.ports, got, tt.want)
			}
		})
	}
}
