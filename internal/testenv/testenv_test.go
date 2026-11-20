package testenv

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/moby/moby/api/types/system"
	"github.com/moby/moby/client"
)

// These tests use a fake Engine API over httptest and never contact a
// real Docker daemon.

var apiVersionPrefix = regexp.MustCompile(`^/v[0-9]+\.[0-9]+`)

const testDaemonID = "TEST:DAEMON:0001"

// fakeInfoEngine serves GET /info (and /_ping) and records every request.
type fakeInfoEngine struct {
	status int
	info   system.Info

	mu       sync.Mutex
	requests []string
}

func (f *fakeInfoEngine) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := apiVersionPrefix.ReplaceAllString(r.URL.Path, "")

	f.mu.Lock()
	f.requests = append(f.requests, r.Method+" "+path)
	f.mu.Unlock()

	switch {
	case path == "/_ping":
		w.WriteHeader(http.StatusOK)
	case r.Method == http.MethodGet && path == "/info":
		w.Header().Set("Content-Type", "application/json")
		if f.status != 0 {
			w.WriteHeader(f.status)
			_ = json.NewEncoder(w).Encode(map[string]string{"message": "boom"})
			return
		}
		_ = json.NewEncoder(w).Encode(f.info)
	default:
		http.Error(w, "unexpected request", http.StatusNotImplemented)
	}
}

func (f *fakeInfoEngine) log() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.requests...)
}

func newFakeClient(t *testing.T, engine http.Handler) *client.Client {
	t.Helper()
	srv := httptest.NewServer(engine)
	t.Cleanup(srv.Close)

	cli, err := client.New(
		client.WithHost("tcp://"+srv.Listener.Addr().String()),
		client.WithAPIVersion(client.MaxAPIVersion),
	)
	if err != nil {
		t.Fatalf("create fake client: %v", err)
	}
	t.Cleanup(func() { _ = cli.Close() })
	return cli
}

func disposableInfo() system.Info {
	return system.Info{
		ID:              testDaemonID,
		Name:            "atlas-test-daemon",
		OperatingSystem: "Ubuntu 24.04 LTS",
		Labels:          []string{"other=1", Marker},
	}
}

func TestCheck(t *testing.T) {
	tests := []struct {
		name    string
		status  int
		modify  func(*system.Info)
		wantID  string
		wantErr string // substring; "" means accepted
	}{
		{name: "marked daemon accepted"},
		{name: "marked daemon with matching ID accepted", wantID: testDaemonID},
		{
			name:    "unmarked daemon refused",
			modify:  func(i *system.Info) { i.Labels = []string{"other=1"} },
			wantErr: "is not marked " + Marker,
		},
		{
			name:    "no labels refused",
			modify:  func(i *system.Info) { i.Labels = nil },
			wantErr: "is not marked",
		},
		{
			name:    "marker false refused",
			modify:  func(i *system.Info) { i.Labels = []string{"atlas.test.disposable=false"} },
			wantErr: "is not marked",
		},
		{
			name:    "marker other value refused",
			modify:  func(i *system.Info) { i.Labels = []string{"atlas.test.disposable=TRUE", "atlas.test.disposable=true "} },
			wantErr: "is not marked",
		},
		{
			name:    "marked docker-desktop name refused",
			modify:  func(i *system.Info) { i.Name = "docker-desktop" },
			wantErr: "Docker Desktop",
		},
		{
			name:    "marked Docker Desktop OS refused",
			modify:  func(i *system.Info) { i.OperatingSystem = "Docker Desktop" },
			wantErr: "Docker Desktop",
		},
		{
			name:    "ID mismatch refused",
			wantID:  "OTHER:DAEMON",
			wantErr: "does not match " + EnvDaemonID,
		},
		{
			name:    "info error returned",
			status:  http.StatusInternalServerError,
			wantErr: "query daemon info",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			info := disposableInfo()
			if tt.modify != nil {
				tt.modify(&info)
			}
			engine := &fakeInfoEngine{status: tt.status, info: info}
			cli := newFakeClient(t, engine)

			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()

			got, err := Check(ctx, func(ctx context.Context) (system.Info, error) {
				result, err := cli.Info(ctx, client.InfoOptions{})
				return result.Info, err
			}, tt.wantID)

			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("Check() error = %v, want accepted", err)
				}
				if got.ID != testDaemonID {
					t.Fatalf("Check() ID = %q, want %q", got.ID, testDaemonID)
				}
			} else {
				if err == nil {
					t.Fatalf("Check() accepted daemon, want error containing %q", tt.wantErr)
				}
				if !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("Check() error = %q, want substring %q", err, tt.wantErr)
				}
				if !strings.Contains(err.Error(), "refusing") {
					t.Fatalf("Check() error = %q, must contain %q", err, "refusing")
				}
			}

			for _, req := range engine.log() {
				if req != "GET /info" && req != "GET /_ping" && req != "HEAD /_ping" {
					t.Fatalf("Check() made request %q; only GET /info (and /_ping) allowed; log %v", req, engine.log())
				}
			}
			if !slices.Contains(engine.log(), "GET /info") {
				t.Fatalf("Check() did not query /info; log %v", engine.log())
			}
		})
	}
}

func TestConfig(t *testing.T) {
	tests := []struct {
		name      string
		env       map[string]string
		requireID bool
		wantHost  string
		wantID    string
		wantErr   string
	}{
		{
			name:    "host unset",
			wantErr: EnvHost + " is not set",
		},
		{
			name:    "host whitespace",
			env:     map[string]string{EnvHost: "  "},
			wantErr: EnvHost + " is not set",
		},
		{
			name:    "tcp host refused",
			env:     map[string]string{EnvHost: "tcp://127.0.0.1:1"},
			wantErr: "must be a unix:// socket",
		},
		{
			name:    "ssh host refused",
			env:     map[string]string{EnvHost: "ssh://user@host"},
			wantErr: "must be a unix:// socket",
		},
		{
			name:    "bare unix scheme refused",
			env:     map[string]string{EnvHost: "unix://"},
			wantErr: "must be a unix:// socket",
		},
		{
			name:    "relative unix path refused",
			env:     map[string]string{EnvHost: "unix://relative/atlas.sock"},
			wantErr: "must be a unix:// socket",
		},
		{
			name:    "unix root only refused",
			env:     map[string]string{EnvHost: "unix:///"},
			wantErr: "must be a unix:// socket",
		},
		{
			name:     "unix host accepted",
			env:      map[string]string{EnvHost: "unix:///tmp/atlas-test.sock"},
			wantHost: "unix:///tmp/atlas-test.sock",
		},
		{
			name:      "shared tier without daemon ID refused",
			env:       map[string]string{EnvHost: "unix:///tmp/atlas-test.sock"},
			requireID: true,
			wantErr:   "scripts/integration-test.sh",
		},
		{
			name:      "shared tier with daemon ID accepted",
			env:       map[string]string{EnvHost: "unix:///tmp/atlas-test.sock", EnvDaemonID: testDaemonID},
			requireID: true,
			wantHost:  "unix:///tmp/atlas-test.sock",
			wantID:    testDaemonID,
		},
		{
			name:     "isolated tier passes through optional daemon ID",
			env:      map[string]string{EnvHost: "unix:///tmp/atlas-test.sock", EnvDaemonID: testDaemonID},
			wantHost: "unix:///tmp/atlas-test.sock",
			wantID:   testDaemonID,
		},
		{
			name:    "DOCKER_HOST is not a fallback",
			env:     map[string]string{"DOCKER_HOST": "unix:///var/run/docker.sock"},
			wantErr: EnvHost + " is not set",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			getenv := func(key string) string { return tt.env[key] }
			host, wantID, err := config(getenv, tt.requireID)

			if tt.wantErr != "" {
				if err == nil {
					t.Fatalf("config() = %q, %q, want error containing %q", host, wantID, tt.wantErr)
				}
				if !strings.Contains(err.Error(), tt.wantErr) || !strings.Contains(err.Error(), "refusing") {
					t.Fatalf("config() error = %q, want substrings %q and %q", err, tt.wantErr, "refusing")
				}
				return
			}
			if err != nil {
				t.Fatalf("config() error = %v", err)
			}
			if host != tt.wantHost || wantID != tt.wantID {
				t.Fatalf("config() = %q, %q, want %q, %q", host, wantID, tt.wantHost, tt.wantID)
			}
		})
	}
}

func TestDockerEnv(t *testing.T) {
	const host = "unix:///tmp/atlas-test.sock"
	const configDir = "/tmp/atlas-test-config"

	environ := []string{
		"PATH=/usr/bin",
		"DOCKER_HOST=unix:///var/run/docker.sock",
		"DOCKER_CONTEXT=desktop-linux",
		"DOCKER_CONTEXT=",
		"DOCKER_CONFIG=/home/user/.docker",
		"DOCKER_HOSTNAME_LIKE=keep",
		"HOME=/home/user",
	}

	env := dockerEnv(environ, host, configDir)

	var hosts, configs []string
	for _, kv := range env {
		key, value, _ := strings.Cut(kv, "=")
		switch key {
		case "DOCKER_CONTEXT":
			t.Fatalf("dockerEnv() kept %q", kv)
		case "DOCKER_HOST":
			hosts = append(hosts, value)
		case "DOCKER_CONFIG":
			configs = append(configs, value)
		}
	}
	if !slices.Equal(hosts, []string{host}) {
		t.Fatalf("DOCKER_HOST entries = %q, want exactly [%q]", hosts, host)
	}
	if !slices.Equal(configs, []string{configDir}) {
		t.Fatalf("DOCKER_CONFIG entries = %q, want exactly [%q]", configs, configDir)
	}
	for _, keep := range []string{"PATH=/usr/bin", "HOME=/home/user", "DOCKER_HOSTNAME_LIKE=keep"} {
		if !slices.Contains(env, keep) {
			t.Fatalf("dockerEnv() dropped %q: %q", keep, env)
		}
	}
	if !slices.Contains(environ, "DOCKER_CONTEXT=desktop-linux") {
		t.Fatal("dockerEnv() mutated its input")
	}
}

func TestDockerArgs(t *testing.T) {
	const host = "unix:///tmp/atlas-test.sock"

	got := dockerArgs(host, []string{"exec", "app", "cat", "/data/x"})
	want := []string{"--host", host, "exec", "app", "cat", "/data/x"}
	if !slices.Equal(got, want) {
		t.Fatalf("dockerArgs() = %q, want %q", got, want)
	}
}

func TestDaemonCommandIsPinned(t *testing.T) {
	t.Setenv("DOCKER_HOST", "unix:///var/run/docker.sock")
	t.Setenv("DOCKER_CONTEXT", "desktop-linux")

	d := &Daemon{Host: "unix:///tmp/atlas-test.sock", ID: testDaemonID}
	cmd := d.command(context.Background(), t, "ps")

	if !slices.Equal(cmd.Args[1:], []string{"--host", d.Host, "ps"}) {
		t.Fatalf("command args = %q", cmd.Args)
	}
	if slices.Contains(cmd.Env, "DOCKER_HOST=unix:///var/run/docker.sock") ||
		slices.Contains(cmd.Env, "DOCKER_CONTEXT=desktop-linux") {
		t.Fatalf("command env leaked caller Docker settings: %q", cmd.Env)
	}
	if !slices.Contains(cmd.Env, "DOCKER_HOST="+d.Host) {
		t.Fatalf("command env missing DOCKER_HOST=%s: %q", d.Host, cmd.Env)
	}
}

// TestRequireDisposableDaemonAcceptsMarkedUnixSocket exercises the full
// guard against a fake Engine listening on a private unix socket.
func TestRequireDisposableDaemonAcceptsMarkedUnixSocket(t *testing.T) {
	// Short directory: unix socket paths are limited to ~104 bytes on macOS.
	dir, err := os.MkdirTemp("", "atlas-testenv-")
	if err != nil {
		t.Fatalf("create socket dir: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	listener, err := net.Listen("unix", filepath.Join(dir, "engine.sock"))
	if err != nil {
		t.Fatalf("listen on unix socket: %v", err)
	}
	engine := &fakeInfoEngine{info: disposableInfo()}
	srv := httptest.NewUnstartedServer(engine)
	srv.Listener = listener
	srv.Start()
	t.Cleanup(srv.Close)

	host := "unix://" + listener.Addr().String()
	t.Setenv(EnvHost, host)
	t.Setenv(EnvDaemonID, testDaemonID)
	t.Setenv("DOCKER_HOST", "unix:///var/run/docker.sock")
	t.Setenv("DOCKER_CONTEXT", "desktop-linux")
	t.Setenv("DOCKER_API_VERSION", client.MaxAPIVersion)

	d := RequireDisposableDaemon(t, true)

	if d.Host != host || d.ID != testDaemonID || d.Name != "atlas-test-daemon" || d.Client == nil {
		t.Fatalf("RequireDisposableDaemon() = %+v", d)
	}
	if got := os.Getenv("DOCKER_HOST"); got != host {
		t.Fatalf("DOCKER_HOST = %q, want %q", got, host)
	}
	if got := os.Getenv("DOCKER_CONTEXT"); got != "" {
		t.Fatalf("DOCKER_CONTEXT = %q, want empty", got)
	}
	for _, req := range engine.log() {
		if req != "GET /info" && req != "GET /_ping" && req != "HEAD /_ping" {
			t.Fatalf("guard made request %q; log %v", req, engine.log())
		}
	}
	if !slices.Contains(engine.log(), "GET /info") {
		t.Fatalf("guard did not query /info; log %v", engine.log())
	}
}
