package docker

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
	"github.com/rizkyagungnurbaskoro/atlas/internal/appaddr"
)

// Hermetic tests for M6 application reachability: the configured base
// domain and proxy address. They use fake Engine APIs and never touch a
// daemon.

func TestConfigValidate(t *testing.T) {
	tests := []struct {
		name    string
		cfg     Config
		wantErr string // substring; "" means valid
	}{
		{name: "zero value"},
		{name: "custom base", cfg: Config{BaseDomain: "apps.home.arpa"}},
		{name: "ipv4 loopback", cfg: Config{ProxyAddr: netip.MustParseAddrPort("127.0.0.1:18080")}},
		{name: "ipv6 loopback", cfg: Config{ProxyAddr: netip.MustParseAddrPort("[::1]:18080")}},
		{name: "invalid base", cfg: Config{BaseDomain: "Apps.test"}, wantErr: "invalid base domain"},
		{name: "IP base", cfg: Config{BaseDomain: "1.2.3.4"}, wantErr: "invalid base domain"},
		{name: "all interfaces", cfg: Config{ProxyAddr: netip.MustParseAddrPort("0.0.0.0:8080")}, wantErr: "invalid proxy address"},
		{name: "LAN address", cfg: Config{ProxyAddr: netip.MustParseAddrPort("192.168.1.10:8080")}, wantErr: "invalid proxy address"},
		{name: "other 127/8", cfg: Config{ProxyAddr: netip.MustParseAddrPort("127.0.0.2:8080")}, wantErr: "invalid proxy address"},
		{name: "mapped IPv4", cfg: Config{ProxyAddr: netip.MustParseAddrPort("[::ffff:127.0.0.1]:8080")}, wantErr: "invalid proxy address"},
		{name: "zoned IPv6", cfg: Config{ProxyAddr: netip.MustParseAddrPort("[::1%lo0]:8080")}, wantErr: "invalid proxy address"},
		{name: "port zero", cfg: Config{ProxyAddr: netip.MustParseAddrPort("127.0.0.1:0")}, wantErr: "invalid proxy address"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.cfg.validate()
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("validate() = %v, want nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("validate() = %v, want substring %q", err, tt.wantErr)
			}
			if tt.cfg.BaseDomain != "" && strings.Contains(err.Error(), tt.cfg.BaseDomain) {
				t.Errorf("error %q contains the base domain", err)
			}
		})
	}
}

func TestManagerDefaultsWhenUnconfigured(t *testing.T) {
	m := &Manager{}
	if got := m.baseDomain(); got != appaddr.DefaultBaseDomain {
		t.Errorf("baseDomain() = %q, want %q", got, appaddr.DefaultBaseDomain)
	}
	if got := m.proxyOptions(); got != defaultProxyOptions() {
		t.Errorf("proxyOptions() = %+v, want defaults %+v", got, defaultProxyOptions())
	}
	if got := defaultProxyOptions(); got.HostIP != "127.0.0.1" || got.HostPort != "8080" {
		t.Errorf("defaultProxyOptions() host = %s:%s, want 127.0.0.1:8080", got.HostIP, got.HostPort)
	}

	// The default proxy address round-trips to the same options.
	m.cfg.ProxyAddr = netip.MustParseAddrPort(appaddr.DefaultProxyAddr)
	if got := m.proxyOptions(); got != defaultProxyOptions() {
		t.Errorf("proxyOptions() with %s = %+v, want defaults", appaddr.DefaultProxyAddr, got)
	}
}

func TestManagerProxyOptionsFromConfig(t *testing.T) {
	m := &Manager{cfg: Config{ProxyAddr: netip.MustParseAddrPort("[::1]:18080")}}

	want := defaultProxyOptions()
	want.HostIP = "::1"
	want.HostPort = "18080"
	if got := m.proxyOptions(); got != want {
		t.Fatalf("proxyOptions() = %+v, want %+v", got, want)
	}
}

func TestAppContainerLabelsBaseDomain(t *testing.T) {
	spec := cleanupTestSpec()
	spec.Name = "demo"
	spec.ContainerPort = 3000

	tests := []struct {
		base string
		want string
	}{
		{base: appaddr.DefaultBaseDomain, want: "demo.localhost"},
		{base: "apps.home.arpa", want: "demo.apps.home.arpa"},
	}
	for _, tt := range tests {
		labels := appContainerLabels(spec, "id", tt.base)
		if got := labels[labelRouteHostname]; got != tt.want {
			t.Errorf("base %q: hostname label = %q, want %q", tt.base, got, tt.want)
		}
	}
}

// TestDeployCreateLabelsUseConfiguredBase checks the create body of a
// deploy through a Manager with a custom base domain.
func TestDeployCreateLabelsUseConfiguredBase(t *testing.T) {
	engine := &fakeEngine{}
	m := newFakeEngineManager(t, engine)
	m.cfg.BaseDomain = "atlas-it.test"

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if _, err := m.DeployFromSpecWithProgress(ctx, cleanupTestSpec(), nil); err != nil {
		t.Fatalf("deploy error = %v, want nil", err)
	}

	creates := 0
	for _, req := range engine.log() {
		if req.String() != reqContainerCreate {
			continue
		}
		creates++
		var body struct {
			Labels map[string]string
		}
		if err := json.Unmarshal(req.Body, &body); err != nil {
			t.Fatalf("decode create body: %v", err)
		}
		if got := body.Labels[labelRouteHostname]; got != "cleanup-demo.atlas-it.test" {
			t.Errorf("hostname label = %q, want cleanup-demo.atlas-it.test", got)
		}
	}
	if creates != 1 {
		t.Fatalf("container creates = %d, want 1", creates)
	}
}

func TestSelectProxyRoutesBaseDomain(t *testing.T) {
	onLocalhost := appSummary(testID(1), "alpha", "80")
	onCustom := appSummary(testID(2), "beta", "80")
	onCustom.Labels[labelRouteHostname] = "beta.atlas-it.test"
	// A label naming another app's hostname under the right base is
	// still a mismatch: the label must be exactly <name>.<base>.
	impostor := appSummary(testID(3), "gamma", "80")
	impostor.Labels[labelRouteHostname] = "beta.atlas-it.test"
	// A deeper subdomain of the base is not accepted either.
	deeper := appSummary(testID(4), "delta", "80")
	deeper.Labels[labelRouteHostname] = "x.delta.atlas-it.test"
	items := []container.Summary{onLocalhost, onCustom, impostor, deeper}

	tests := []struct {
		base        string
		wantRoutes  []ProxyRoute
		wantSkipped []SkippedRoute
	}{
		{
			base:       appaddr.DefaultBaseDomain,
			wantRoutes: []ProxyRoute{{Name: "alpha", Hostname: "alpha.localhost", ContainerPort: 80}},
			wantSkipped: []SkippedRoute{
				{Container: testID(2)[:12], Reason: skipHostnameMismatch},
				{Container: testID(3)[:12], Reason: skipHostnameMismatch},
				{Container: testID(4)[:12], Reason: skipHostnameMismatch},
			},
		},
		{
			base:       "atlas-it.test",
			wantRoutes: []ProxyRoute{{Name: "beta", Hostname: "beta.atlas-it.test", ContainerPort: 80}},
			wantSkipped: []SkippedRoute{
				{Container: testID(1)[:12], Reason: skipHostnameMismatch},
				{Container: testID(3)[:12], Reason: skipHostnameMismatch},
				{Container: testID(4)[:12], Reason: skipHostnameMismatch},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.base, func(t *testing.T) {
			routes, skipped := selectProxyRoutes(items, tt.base)
			if !reflect.DeepEqual(routes, tt.wantRoutes) {
				t.Errorf("routes = %+v, want %+v", routes, tt.wantRoutes)
			}
			if !reflect.DeepEqual(skipped, tt.wantSkipped) {
				t.Errorf("skipped = %+v, want %+v", skipped, tt.wantSkipped)
			}
		})
	}
}

// TestGenerateNginxAppServersCustomBaseGolden pins the server block for
// a custom base: only server_name differs from the default golden.
func TestGenerateNginxAppServersCustomBaseGolden(t *testing.T) {
	routes := []ProxyRoute{{Name: "alpha", Hostname: "alpha.localhost", ContainerPort: 8080}}
	defaultOut, err := GenerateNginxAppServers(routes)
	if err != nil {
		t.Fatalf("default generate: %v", err)
	}
	explicitDefault, err := generateNginxAppServers(routes, appaddr.DefaultBaseDomain)
	if err != nil || explicitDefault != defaultOut {
		t.Fatalf("generateNginxAppServers(localhost) differs from GenerateNginxAppServers (err %v)", err)
	}

	got, err := generateNginxAppServers(
		[]ProxyRoute{{Name: "alpha", Hostname: "alpha.apps.home.arpa", ContainerPort: 8080}},
		"apps.home.arpa",
	)
	if err != nil {
		t.Fatalf("custom generate: %v", err)
	}
	want := strings.Replace(defaultOut, "server_name alpha.localhost;", "server_name alpha.apps.home.arpa;", 1)
	if got != want {
		t.Fatalf("custom base block mismatch:\n got %q\nwant %q", got, want)
	}
}

func TestGenerateNginxAppServersRejectsOtherBase(t *testing.T) {
	tests := []struct {
		name  string
		route ProxyRoute
		base  string
	}{
		{"default hostname under custom base", ProxyRoute{Name: "alpha", Hostname: "alpha.localhost", ContainerPort: 80}, "apps.test"},
		{"custom hostname under default base", ProxyRoute{Name: "alpha", Hostname: "alpha.apps.test", ContainerPort: 80}, appaddr.DefaultBaseDomain},
		{"invalid base", ProxyRoute{Name: "alpha", Hostname: "alpha.a;b", ContainerPort: 80}, "a;b"},
		{"empty base", ProxyRoute{Name: "alpha", Hostname: "alpha.", ContainerPort: 80}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out, err := generateNginxAppServers([]ProxyRoute{tt.route}, tt.base)
			if err == nil || out != "" {
				t.Fatalf("generate = (%q, %v), want rejection", out, err)
			}
			full, err := generateNginxConfig([]ProxyRoute{tt.route}, tt.base)
			if err == nil || full != "" {
				t.Fatalf("generateNginxConfig = (%q, %v), want rejection", full, err)
			}
		})
	}
}

// proxyInspectBody returns a complete atlas-proxy inspect response with
// the given labels, 80/tcp bindings and running state, mounted from
// configPath and connected to atlas-network.
func proxyInspectBody(configPath string, labels map[string]string, bindings []map[string]string, running bool) map[string]any {
	return map[string]any{
		"Id":   fakeProxyID,
		"Name": "/" + atlasProxyContainer,
		"Config": map[string]any{
			"Image":  atlasProxyImage,
			"Labels": labels,
		},
		"HostConfig": map[string]any{
			"PortBindings":  map[string]any{"80/tcp": bindings},
			"RestartPolicy": map[string]any{"Name": "unless-stopped"},
		},
		"NetworkSettings": map[string]any{
			"Networks": map[string]any{atlasNetworkName: map[string]any{}},
		},
		"Mounts": []map[string]any{{
			"Type":        "bind",
			"Source":      configPath,
			"Destination": atlasProxyConfigMount,
			"RW":          false,
		}},
		"State": map[string]any{"Running": running},
	}
}

func writeProxyConfig(t *testing.T) string {
	t.Helper()
	configPath := filepath.Join(t.TempDir(), "default.conf")
	if err := os.WriteFile(configPath, []byte("server {}\n"), 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return configPath
}

// newProxyStateManager returns a Manager whose fake Engine answers
// GET /containers/atlas-proxy/json with body and records everything.
// Any other request reaches the fakeEngine defaults or is reported.
func newProxyStateManager(t *testing.T, body map[string]any) (*Manager, *fakeEngine) {
	t.Helper()
	engine := &fakeEngine{
		handle: func(w http.ResponseWriter, r *http.Request, path string, _ []byte) bool {
			if r.Method == http.MethodGet && path == "/containers/"+atlasProxyContainer+"/json" {
				writeEngineJSON(w, http.StatusOK, body)
				return true
			}
			return false
		},
	}
	return newFakeEngineManager(t, engine), engine
}

// assertOnlyInspects fails unless every recorded request is a GET
// inspect of atlas-proxy: no start, stop, delete, create, or update.
func assertOnlyInspects(t *testing.T, engine *fakeEngine) {
	t.Helper()
	inspect := "GET /containers/" + atlasProxyContainer + "/json"
	requests := engine.log()
	if len(requests) == 0 {
		t.Fatal("no requests recorded, want at least one inspect")
	}
	for _, req := range requests {
		if req.String() != inspect {
			t.Errorf("unexpected request %s, want only %s", req, inspect)
		}
	}
}

func TestProxyBindingMismatchNeverMutates(t *testing.T) {
	proxyLabels := map[string]string{"atlas.proxy": "true"}
	binding := func(ip, port string) map[string]string {
		return map[string]string{"HostIp": ip, "HostPort": port}
	}

	tests := []struct {
		name     string
		addr     string // configured ATLAS_PROXY_ADDR; "" means default
		bindings []map[string]string
		wantExp  string
		wantGot  string
	}{
		{
			name:     "configured ipv6, existing default",
			addr:     "[::1]:18080",
			bindings: []map[string]string{binding("127.0.0.1", "8080")},
			wantExp:  "expected [::1]:18080",
			wantGot:  "got 127.0.0.1:8080",
		},
		{
			name:     "default, existing custom port",
			bindings: []map[string]string{binding("127.0.0.1", "18080")},
			wantExp:  "expected 127.0.0.1:8080",
			wantGot:  "got 127.0.0.1:18080",
		},
		{
			name:     "default, existing all interfaces",
			bindings: []map[string]string{binding("", "8080")},
			wantExp:  "expected 127.0.0.1:8080",
			wantGot:  "got 0.0.0.0:8080",
		},
		{
			name:     "no binding",
			bindings: nil,
			wantExp:  "expected 127.0.0.1:8080",
			wantGot:  "got no 80/tcp binding",
		},
		{
			name:     "two bindings",
			bindings: []map[string]string{binding("127.0.0.1", "8080"), binding("::1", "8080")},
			wantExp:  "expected 127.0.0.1:8080",
			wantGot:  "got 2 bindings (127.0.0.1:8080, [::1]:8080)",
		},
	}

	operations := []struct {
		name string
		call func(context.Context, *Manager, string) error
	}{
		{"StartAtlasProxy", func(ctx context.Context, m *Manager, p string) error { return m.StartAtlasProxy(ctx, p) }},
		{"ValidateAtlasProxy", func(ctx context.Context, m *Manager, p string) error { return m.ValidateAtlasProxy(ctx, p) }},
	}

	for _, tt := range tests {
		for _, op := range operations {
			t.Run(tt.name+"/"+op.name, func(t *testing.T) {
				configPath := writeProxyConfig(t)
				// Stopped, so a start would follow if validation passed.
				m, engine := newProxyStateManager(t, proxyInspectBody(configPath, proxyLabels, tt.bindings, false))
				if tt.addr != "" {
					m.cfg.ProxyAddr = netip.MustParseAddrPort(tt.addr)
				}

				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()

				err := op.call(ctx, m, configPath)
				if err == nil {
					t.Fatal("expected a binding mismatch error")
				}
				for _, want := range []string{
					"proxy port binding mismatch: " + tt.wantExp + ", " + tt.wantGot + ";",
					"atlas init never recreates an existing proxy",
					`docs/runtime.md, "Changing the proxy address"`,
				} {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("error %q does not contain %q", err, want)
					}
				}
				assertOnlyInspects(t, engine)
			})
		}
	}
}

// TestStartAtlasProxyMatchingCustomAddr proves a proxy already published
// on the configured address validates and is started.
func TestStartAtlasProxyMatchingCustomAddr(t *testing.T) {
	configPath := writeProxyConfig(t)
	body := proxyInspectBody(
		configPath,
		map[string]string{"atlas.proxy": "true"},
		[]map[string]string{{"HostIp": "::1", "HostPort": "18080"}},
		false,
	)
	m, engine := newProxyStateManager(t, body)
	m.cfg.ProxyAddr = netip.MustParseAddrPort("[::1]:18080")
	// fakeEngine starts only fakeContainerID; route the name there.
	engine.handle = wrapStartByName(engine.handle)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := m.StartAtlasProxy(ctx, configPath); err != nil {
		t.Fatalf("StartAtlasProxy = %v, want nil", err)
	}

	starts := 0
	for _, req := range engine.log() {
		if req.String() == "POST /containers/"+atlasProxyContainer+"/start" {
			starts++
		}
	}
	if starts != 1 {
		t.Fatalf("proxy starts = %d, want 1", starts)
	}
}

// wrapStartByName extends a fakeEngine handle so POST
// /containers/atlas-proxy/start succeeds.
func wrapStartByName(
	next func(http.ResponseWriter, *http.Request, string, []byte) bool,
) func(http.ResponseWriter, *http.Request, string, []byte) bool {
	return func(w http.ResponseWriter, r *http.Request, path string, body []byte) bool {
		if r.Method == http.MethodPost && path == "/containers/"+atlasProxyContainer+"/start" {
			w.WriteHeader(http.StatusNoContent)
			return true
		}
		return next(w, r, path, body)
	}
}

// TestStartAtlasProxyRefusesUnlabeledContainer checks that a container
// named atlas-proxy without atlas.proxy=true is never started, even when
// it otherwise matches.
func TestStartAtlasProxyRefusesUnlabeledContainer(t *testing.T) {
	for _, labels := range []map[string]string{
		nil,
		{"atlas.managed": "true"},
		{"atlas.proxy": "false"},
	} {
		t.Run(labelsName(labels), func(t *testing.T) {
			configPath := writeProxyConfig(t)
			m, engine := newProxyStateManager(t, proxyInspectBody(
				configPath,
				labels,
				[]map[string]string{{"HostIp": "127.0.0.1", "HostPort": "8080"}},
				false,
			))

			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()

			err := m.StartAtlasProxy(ctx, configPath)
			if !errors.Is(err, ErrUnmanaged) {
				t.Fatalf("StartAtlasProxy = %v, want ErrUnmanaged", err)
			}
			if !strings.Contains(err.Error(), "not labeled atlas.proxy=true") {
				t.Errorf("error %q does not explain the missing label", err)
			}
			assertOnlyInspects(t, engine)

			if err := m.ValidateAtlasProxy(ctx, configPath); !errors.Is(err, ErrUnmanaged) {
				t.Fatalf("ValidateAtlasProxy = %v, want ErrUnmanaged", err)
			}
		})
	}
}

func labelsName(labels map[string]string) string {
	if labels == nil {
		return "no labels"
	}
	parts := make([]string, 0, len(labels))
	for k, v := range labels {
		parts = append(parts, k+"="+v)
	}
	return strings.Join(parts, ",")
}

func TestCreateAtlasProxyUsesConfiguredAddr(t *testing.T) {
	tests := []struct {
		name   string
		addr   string // "" means default
		wantIP string
		wantHP string
	}{
		{name: "default", wantIP: "127.0.0.1", wantHP: "8080"},
		{name: "ipv6 custom", addr: "[::1]:18080", wantIP: "::1", wantHP: "18080"},
		{name: "ipv4 custom", addr: "127.0.0.1:18081", wantIP: "127.0.0.1", wantHP: "18081"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			configPath := writeProxyConfig(t)
			engine := &fakeEngine{}
			m := newFakeEngineManager(t, engine)
			if tt.addr != "" {
				m.cfg.ProxyAddr = netip.MustParseAddrPort(tt.addr)
			}

			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()

			if _, err := m.CreateAtlasProxy(ctx, configPath); err != nil {
				t.Fatalf("CreateAtlasProxy = %v, want nil", err)
			}

			creates := 0
			for _, req := range engine.log() {
				if req.String() != reqContainerCreate {
					continue
				}
				creates++
				var body struct {
					HostConfig struct {
						PortBindings network.PortMap
					}
				}
				if err := json.Unmarshal(req.Body, &body); err != nil {
					t.Fatalf("decode create body: %v", err)
				}
				want := network.PortMap{
					network.MustParsePort("80/tcp"): {{
						HostIP:   netip.MustParseAddr(tt.wantIP),
						HostPort: tt.wantHP,
					}},
				}
				if !reflect.DeepEqual(body.HostConfig.PortBindings, want) {
					t.Errorf("PortBindings = %v, want %v", body.HostConfig.PortBindings, want)
				}
			}
			if creates != 1 {
				t.Fatalf("container creates = %d, want 1", creates)
			}
		})
	}
}

// TestReconcileProxyConfigUsesConfiguredBase checks that a Manager with
// a custom base routes only <name>.<base> labels, skips default-base
// apps as hostname mismatches, and stages server_name for the base.
func TestReconcileProxyConfigUsesConfiguredBase(t *testing.T) {
	e := newReconcileEngine()
	custom := appSummary(testID(1), "beta", "80")
	custom.Labels[labelRouteHostname] = "beta.atlas-it.test"
	e.containers = []container.Summary{appSummary(testID(2), "alpha", "80"), custom}
	e.execs[execRead] = execResult{exitCode: routesAbsentExitCode}
	manager, _ := newReconcileManager(t, e)
	manager.cfg.BaseDomain = "atlas-it.test"

	result, err := manager.ReconcileProxyConfig(context.Background())
	if err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	wantSkipped := []SkippedRoute{{Container: testID(2)[:12], Reason: skipHostnameMismatch}}
	if !result.Changed || result.Routes != 1 || !reflect.DeepEqual(result.Skipped, wantSkipped) {
		t.Fatalf("result = %+v, want changed, 1 route, skipped %+v", result, wantSkipped)
	}

	staged := e.stagedContents()
	if len(staged) != 1 ||
		!strings.Contains(string(staged[0]), "server_name beta.atlas-it.test;") ||
		strings.Contains(string(staged[0]), "localhost") {
		t.Fatalf("staged = %q, want only the beta.atlas-it.test server", staged)
	}
}
