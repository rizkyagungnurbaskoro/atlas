package docker

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
)

// Runtime hardening (docs/runtime.md, "Container runtime hardening").
// These tests run against fake Engine APIs and never touch a daemon.

// createdHostConfig decodes the hardening-relevant HostConfig fields
// of a POST /containers/create body.
type createdHostConfig struct {
	Privileged  bool
	CapAdd      []string
	CapDrop     []string
	SecurityOpt []string
	PidsLimit   *int64
	Memory      int64
	MemorySwap  int64
}

func decodeCreatedHostConfig(t *testing.T, body []byte) createdHostConfig {
	t.Helper()

	var req struct {
		HostConfig createdHostConfig
	}
	if err := json.Unmarshal(body, &req); err != nil {
		t.Fatalf("decode container create body: %v", err)
	}
	// The Privileged key must be sent explicitly as false, not omitted.
	var raw struct {
		HostConfig map[string]json.RawMessage
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		t.Fatalf("decode container create body: %v", err)
	}
	if got := string(raw.HostConfig["Privileged"]); got != "false" {
		t.Errorf("HostConfig.Privileged = %q, want explicit false", got)
	}
	return req.HostConfig
}

// onlyCreate returns the body of the single container create request.
func onlyCreate(t *testing.T, requests []engineRequest) []byte {
	t.Helper()

	var bodies [][]byte
	for _, req := range requests {
		if req.String() == reqContainerCreate {
			bodies = append(bodies, req.Body)
		}
	}
	if len(bodies) != 1 {
		t.Fatalf("container create requests = %d, want 1", len(bodies))
	}
	return bodies[0]
}

func assertHardening(t *testing.T, got createdHostConfig, capAdd []string, pids, memory int64) {
	t.Helper()

	if got.Privileged {
		t.Errorf("Privileged = true, want false")
	}
	if !reflect.DeepEqual(got.CapDrop, []string{"ALL"}) {
		t.Errorf("CapDrop = %q, want [ALL]", got.CapDrop)
	}
	// The client normalizes names to the CAP_ form on the wire.
	if len(got.CapAdd) != len(capAdd) || !sameCapabilities(got.CapAdd, capAdd) {
		t.Errorf("CapAdd = %q, want %q", got.CapAdd, capAdd)
	}
	if !reflect.DeepEqual(got.SecurityOpt, []string{"no-new-privileges:true"}) {
		t.Errorf("SecurityOpt = %q, want [no-new-privileges:true]", got.SecurityOpt)
	}
	if got.PidsLimit == nil || *got.PidsLimit != pids {
		t.Errorf("PidsLimit = %v, want %d", got.PidsLimit, pids)
	}
	if got.Memory != memory || got.MemorySwap != memory {
		t.Errorf("Memory = %d, MemorySwap = %d, want both %d (no swap)", got.Memory, got.MemorySwap, memory)
	}
}

var wantAppCapAdd = []string{
	"CHOWN", "DAC_OVERRIDE", "FOWNER", "FSETID", "KILL", "NET_BIND_SERVICE", "SETGID", "SETUID",
}

var wantProxyCapAdd = []string{"CHOWN", "SETGID", "SETUID", "NET_BIND_SERVICE", "KILL"}

func TestDeployCreateBodyHasRuntimeHardening(t *testing.T) {
	engine := &fakeEngine{}
	m := newFakeEngineManager(t, engine)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	spec := cleanupTestSpec()
	if _, err := m.DeployFromSpecWithProgress(ctx, spec, nil); err != nil {
		t.Fatalf("deploy error = %v, want nil", err)
	}

	got := decodeCreatedHostConfig(t, onlyCreate(t, engine.log()))
	assertHardening(t, got, wantAppCapAdd, 1024, spec.MemoryMB*1024*1024)
}

func TestRedeployCandidateHasRuntimeHardening(t *testing.T) {
	f := newRedeployFixture(t, nil)

	h, err := f.m.BeginRedeploy(f.ctx, f.spec, f.reports)
	if err != nil {
		t.Fatalf("BeginRedeploy: %v", err)
	}
	if h.CandidateID == "" {
		t.Fatal("BeginRedeploy returned no candidate")
	}

	got := decodeCreatedHostConfig(t, onlyCreate(t, f.engine.log()))
	assertHardening(t, got, wantAppCapAdd, 1024, f.spec.MemoryMB*1024*1024)
}

// writeProxyConfigMode writes a proxy configuration file with mode perm
// (chmod, so the umask cannot change it).
func writeProxyConfigMode(t *testing.T, perm os.FileMode) string {
	t.Helper()

	configPath := filepath.Join(t.TempDir(), "default.conf")
	if err := os.WriteFile(configPath, []byte("server {}\n"), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	if err := os.Chmod(configPath, perm); err != nil {
		t.Fatalf("chmod config: %v", err)
	}
	return configPath
}

func TestCreateProxyBodyHasRuntimeHardening(t *testing.T) {
	configPath := writeProxyConfigMode(t, 0o644)

	engine := &fakeEngine{}
	m := newFakeEngineManager(t, engine)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if _, err := m.createProxyWithOptions(ctx, configPath, defaultProxyOptions()); err != nil {
		t.Fatalf("create proxy error = %v, want nil", err)
	}

	body := onlyCreate(t, engine.log())
	got := decodeCreatedHostConfig(t, body)
	assertHardening(t, got, wantProxyCapAdd, 512, 256*1024*1024)

	var req struct{ Image string }
	if err := json.Unmarshal(body, &req); err != nil {
		t.Fatalf("decode create body: %v", err)
	}
	if req.Image != atlasProxyImage {
		t.Errorf("proxy image = %q, want the pin %q", req.Image, atlasProxyImage)
	}
}

func TestCreateProxyRefusesUnreadableConfig(t *testing.T) {
	configPath := writeProxyConfigMode(t, 0o600)

	engine := &fakeEngine{}
	m := newFakeEngineManager(t, engine)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	_, err := m.createProxyWithOptions(ctx, configPath, defaultProxyOptions())
	if err == nil || !strings.Contains(err.Error(), "world-readable") {
		t.Fatalf("error = %v, want a world-readable refusal", err)
	}
	if requests := engine.log(); len(requests) != 0 {
		t.Fatalf("requests = %v, want none before the refusal", requests)
	}
}

func TestApplyHardeningUsesFreshSlices(t *testing.T) {
	var first container.HostConfig
	applyAppHardening(&first)
	first.CapAdd[0] = "SYS_ADMIN"
	first.CapDrop[0] = "NONE"
	*first.PidsLimit = -1

	var second container.HostConfig
	second.Memory = 64 * 1024 * 1024
	applyAppHardening(&second)
	if second.CapAdd[0] != "CHOWN" || second.CapDrop[0] != "ALL" || *second.PidsLimit != appPidsLimit {
		t.Fatalf("policy shared state across calls: %+v", second)
	}
	if appCapAdd[0] != "CHOWN" {
		t.Fatalf("appCapAdd mutated: %q", appCapAdd)
	}
	if second.MemorySwap != second.Memory {
		t.Fatalf("MemorySwap = %d, want Memory %d", second.MemorySwap, second.Memory)
	}

	var unlimited container.HostConfig
	applyAppHardening(&unlimited)
	if unlimited.Memory != 0 || unlimited.MemorySwap != 0 {
		t.Fatalf("zero Memory: Memory=%d MemorySwap=%d, want both 0", unlimited.Memory, unlimited.MemorySwap)
	}
}

func hardenedProxyHostConfig() *container.HostConfig {
	hc := &container.HostConfig{}
	applyProxyHardening(hc)
	return hc
}

func TestProxyHardeningGaps(t *testing.T) {
	pids := func(n int64) *int64 { return &n }

	tests := []struct {
		name   string
		mutate func(hc *container.HostConfig)
		want   []string
	}{
		{name: "hardened", mutate: func(*container.HostConfig) {}},
		{
			name: "daemon-normalized capability names",
			mutate: func(hc *container.HostConfig) {
				hc.CapAdd = []string{"CAP_KILL", "CAP_CHOWN", "CAP_SETUID", "CAP_SETGID", "CAP_NET_BIND_SERVICE"}
			},
		},
		{
			name:   "legacy proxy has no hardening",
			mutate: func(hc *container.HostConfig) { *hc = container.HostConfig{} },
			want:   []string{"capabilities not dropped", "capability allow-list", "no-new-privileges", "pids limit", "memory limit"},
		},
		{
			name:   "privileged",
			mutate: func(hc *container.HostConfig) { hc.Privileged = true },
			want:   []string{"privileged"},
		},
		{
			name:   "extra capability",
			mutate: func(hc *container.HostConfig) { hc.CapAdd = append(hc.CapAdd, "NET_RAW") },
			want:   []string{"capability allow-list"},
		},
		{
			name:   "unlimited pids",
			mutate: func(hc *container.HostConfig) { hc.PidsLimit = pids(-1) },
			want:   []string{"pids limit"},
		},
		{
			name:   "swap allowed",
			mutate: func(hc *container.HostConfig) { hc.MemorySwap = -1 },
			want:   []string{"memory limit"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hc := hardenedProxyHostConfig()
			tt.mutate(hc)
			if got := proxyHardeningGaps(hc); !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("gaps = %q, want %q", got, tt.want)
			}
		})
	}

	if got := proxyHardeningGaps(nil); len(got) != 1 {
		t.Fatalf("gaps(nil) = %q, want one entry", got)
	}
}

func TestProxyWarnings(t *testing.T) {
	labeled := map[string]string{"atlas.proxy": "true"}

	tests := []struct {
		name  string
		image string
		host  *container.HostConfig
		label map[string]string
		want  []string // substrings, one per warning
	}{
		{name: "pinned and hardened", image: atlasProxyImage, host: hardenedProxyHostConfig(), label: labeled},
		{
			name: "legacy image, unhardened", image: legacyAtlasProxyImage, host: &container.HostConfig{}, label: labeled,
			want: []string{"uses the legacy image", "was created without runtime hardening"},
		},
		{
			name: "pinned image, unhardened", image: atlasProxyImage, host: &container.HostConfig{}, label: labeled,
			want: []string{"atlas-proxy was created without runtime hardening"},
		},
		{name: "unlabeled container", image: legacyAtlasProxyImage, host: &container.HostConfig{}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := proxyWarnings(container.InspectResponse{
				Config:     &container.Config{Image: tt.image, Labels: tt.label},
				HostConfig: tt.host,
			})
			if len(got) != len(tt.want) {
				t.Fatalf("warnings = %q, want %d", got, len(tt.want))
			}
			for i, sub := range tt.want {
				if !strings.Contains(got[i], sub) || !strings.Contains(got[i], "docs/runtime.md") {
					t.Errorf("warning %d = %q, want substring %q and a docs reference", i, got[i], sub)
				}
			}
		})
	}
}

// legacyProxyInspect serves an atlas-proxy created by an older Atlas:
// the unpinned image and no runtime hardening, otherwise correct.
func legacyProxyInspect(configPath string) func(w http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		writeEngineJSON(w, http.StatusOK, map[string]any{
			"Id":   fakeProxyID,
			"Name": "/" + atlasProxyContainer,
			"Config": map[string]any{
				"Image":  legacyAtlasProxyImage,
				"Labels": map[string]string{"atlas.proxy": "true"},
			},
			"HostConfig": map[string]any{
				"RestartPolicy": map[string]any{"Name": "unless-stopped"},
				"PortBindings": map[string]any{
					"80/tcp": []map[string]string{{"HostIp": "127.0.0.1", "HostPort": "8080"}},
				},
			},
			"Mounts": []map[string]any{{
				"Type":        "bind",
				"Source":      configPath,
				"Destination": atlasProxyConfigMount,
				"RW":          false,
			}},
			"NetworkSettings": map[string]any{
				"Networks": map[string]any{atlasNetworkName: map[string]any{}},
			},
			"State": map[string]any{"Running": true},
		})
	}
}

func TestValidateLegacyUnhardenedProxyWarns(t *testing.T) {
	configPath := writeProxyConfigMode(t, 0o644)
	engine := &proxyPolicyEngine{inspect: legacyProxyInspect(configPath)}
	m := newProxyPolicyManager(t, engine)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := m.ValidateAtlasProxy(ctx, configPath); err != nil {
		t.Fatalf("ValidateAtlasProxy(legacy, unhardened) = %v, want valid", err)
	}

	status, err := m.InspectAtlasProxy(ctx)
	if err != nil {
		t.Fatalf("InspectAtlasProxy: %v", err)
	}
	if len(status.Warnings) != 2 ||
		!strings.Contains(status.Warnings[0], "uses the legacy image") ||
		!strings.Contains(status.Warnings[1], "atlas-proxy was created without runtime hardening") {
		t.Fatalf("warnings = %q, want legacy-image and hardening warnings", status.Warnings)
	}

	// Validation and inspection are read-only.
	for _, req := range engine.log() {
		if req.Method != http.MethodGet {
			t.Errorf("unexpected mutating request %s", req)
		}
	}
}

func TestValidateProxyRefusesOtherImage(t *testing.T) {
	if !proxyImageAccepted(atlasProxyImage, atlasProxyImage) ||
		!proxyImageAccepted(legacyAtlasProxyImage, atlasProxyImage) {
		t.Fatal("pin or legacy image refused for the production proxy")
	}
	for _, got := range []string{"nginx:latest", "nginx:1.30-alpine", "nginx@sha256:8eb2b5540eae779603cc3db84b3986a15ecb5308b54303146eee9837c137b51a"} {
		if proxyImageAccepted(got, atlasProxyImage) {
			t.Errorf("image %q accepted, want refused", got)
		}
	}
	// Isolated test proxies with a custom image never accept the legacy one.
	if proxyImageAccepted(legacyAtlasProxyImage, "example/proxy:1") {
		t.Error("legacy image accepted for a custom expected image")
	}
}

var proxyImagePinPattern = regexp.MustCompile(`^nginx:[0-9.]+-alpine@sha256:[0-9a-f]{64}$`)

func TestProxyImagePinMatchesScripts(t *testing.T) {
	if !proxyImagePinPattern.MatchString(atlasProxyImage) {
		t.Fatalf("atlasProxyImage = %q, want tag@digest matching %s", atlasProxyImage, proxyImagePinPattern)
	}

	assignment := regexp.MustCompile(`(?m)^readonly IMAGE='([^']*)'`)
	for _, script := range []string{"integration-test.sh", "e2e-test.sh"} {
		content, err := os.ReadFile(filepath.Join("..", "..", "scripts", script))
		if err != nil {
			t.Fatalf("read scripts/%s: %v", script, err)
		}
		matches := assignment.FindAllStringSubmatch(string(content), -1)
		if len(matches) != 1 {
			t.Errorf("scripts/%s: %d readonly IMAGE assignments, want 1", script, len(matches))
			continue
		}
		if got := matches[0][1]; got != atlasProxyImage {
			t.Errorf("scripts/%s IMAGE = %q, want atlasProxyImage %q", script, got, atlasProxyImage)
		}
	}
}

func TestAppHardeningGaps(t *testing.T) {
	hardened := &container.HostConfig{}
	hardened.Memory = 128 * 1024 * 1024
	applyAppHardening(hardened)
	if got := appHardeningGaps(hardened); got != nil {
		t.Errorf("hardened app gaps = %q, want none", got)
	}

	unlimited := &container.HostConfig{}
	applyAppHardening(unlimited)
	if got := appHardeningGaps(unlimited); got != nil {
		t.Errorf("hardened app without memory limit gaps = %q, want none", got)
	}

	legacy := &container.HostConfig{}
	legacy.Memory = 128 * 1024 * 1024
	legacy.MemorySwap = 2 * legacy.Memory
	want := []string{"capabilities not dropped", "capability allow-list", "no-new-privileges", "pids limit", "swap not disabled"}
	if got := appHardeningGaps(legacy); !reflect.DeepEqual(got, want) {
		t.Errorf("legacy app gaps = %q, want %q", got, want)
	}

	if got := appHardeningGaps(nil); got != nil {
		t.Errorf("nil host config gaps = %q, want none", got)
	}
}
