package main

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// M8 readiness output: the success block gains a Readiness line and a
// warning for not_ready/unknown; older controllers (no field) print
// exactly the pre-M8 output.

func TestReadDeploymentStreamReadiness(t *testing.T) {
	payload := []byte(`{"name":"demo"}`)
	head := "\nApplication deployed successfully!\nName:         demo\nStatus:       deployed\n"
	tail := "Container ID: abc123\nURL:          http://demo.localhost:8080\n"

	tests := []struct {
		name    string
		fields  string
		want    string
		wantErr string
	}{
		{name: "older controller", fields: ``, want: head + tail},
		{name: "ready", fields: `,"readiness":"ready"`, want: head + "Readiness:    ready\n" + tail},
		{
			name:   "not ready",
			fields: `,"readiness":"not_ready","readiness_reason":"exited"`,
			want: head + "Readiness:    not_ready\n" + tail +
				"Warning: application is not ready (exited); check: atlas apps logs demo\n",
		},
		{
			name:   "unknown",
			fields: `,"readiness":"unknown","readiness_reason":"proxy_unavailable"`,
			want: head + "Readiness:    unknown\n" + tail +
				"Warning: application readiness is unknown (proxy_unavailable); check: atlas apps logs demo\n",
		},
		{
			name:   "unknown without reason",
			fields: `,"readiness":"unknown"`,
			want: head + "Readiness:    unknown\n" + tail +
				"Warning: application readiness is unknown; check: atlas apps logs demo\n",
		},
		{
			name:   "future status prints without a warning",
			fields: `,"readiness":"degraded"`,
			want:   head + "Readiness:    degraded\n" + tail,
		},
		{
			name:   "hostile values are not printed",
			fields: `,"readiness":"ready\u001b[2J","readiness_reason":"x\nForged: yes"`,
			want:   head + tail,
		},
		{
			name:   "hostile reason on not ready",
			fields: `,"readiness":"not_ready","readiness_reason":"x\nForged: yes"`,
			want: head + "Readiness:    not_ready\n" + tail +
				"Warning: application is not ready; check: atlas apps logs demo\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stream := `{"type":"progress","stage":"readiness","message":"Application is ready"}` + "\n" +
				`{"type":"success","message":"Application deployed","container_id":"abc123"` + tt.fields + "}\n"

			var out bytes.Buffer
			if err := readDeploymentStream(&out, strings.NewReader(stream), payload, defaultReach); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			want := "[READINESS] Application is ready\n" + tt.want
			if got := out.String(); got != want {
				t.Fatalf("output:\n got %q\nwant %q", got, want)
			}
		})
	}
}

// TestReadDeploymentStreamStillRejectsUnknownTypes pins that readiness
// did not loosen the event type check.
func TestReadDeploymentStreamStillRejectsUnknownTypes(t *testing.T) {
	err := readDeploymentStream(&bytes.Buffer{},
		strings.NewReader(`{"type":"readiness","message":"x"}`+"\n"),
		[]byte(`{"name":"demo"}`), defaultReach)
	if err == nil || !strings.Contains(err.Error(), "unknown deployment event type") {
		t.Fatalf("err = %v, want unknown event type", err)
	}
}

func TestAppActionReadinessOutput(t *testing.T) {
	tests := []struct {
		name   string
		action string
		body   string
		want   string
	}{
		{
			name:   "older controller",
			action: "start",
			body:   `{"status":"running","container_id":"demo"}`,
			want:   "Application: demo\nStatus:      running\n",
		},
		{
			name:   "ready",
			action: "start",
			body:   `{"status":"running","container_id":"demo","proxy_sync":"synced","readiness":"ready","readiness_reason":""}`,
			want:   "Application: demo\nStatus:      running\nReadiness:   ready\nProxy sync:  synced\n",
		},
		{
			name:   "not ready after restart",
			action: "restart",
			body:   `{"status":"restarted","container_id":"demo","readiness":"not_ready","readiness_reason":"restarting"}`,
			want: "Application: demo\nStatus:      restarted\nReadiness:   not_ready\n" +
				"Warning: application is not ready (restarting); check: atlas apps logs demo\n",
		},
		{
			name:   "unknown",
			action: "start",
			body:   `{"status":"running","container_id":"demo","readiness":"unknown","readiness_reason":"canceled"}`,
			want: "Application: demo\nStatus:      running\nReadiness:   unknown\n" +
				"Warning: application readiness is unknown (canceled); check: atlas apps logs demo\n",
		},
		{
			name:   "stop",
			action: "stop",
			body:   `{"status":"stopped","container_id":"demo","proxy_sync":"synced"}`,
			want:   "Application: demo\nStatus:      stopped\nProxy sync:  synced\n",
		},
		{
			name:   "stop with failed proxy sync",
			action: "stop",
			body:   `{"status":"stopped","container_id":"demo","proxy_sync":"failed"}`,
			want:   "Application: demo\nStatus:      stopped\nProxy sync:  failed\n",
		},
		{
			name:   "delete with deferred proxy sync",
			action: "delete",
			body:   `{"status":"deleted","container_id":"demo","proxy_sync":"deferred"}`,
			want:   "Application: demo\nStatus:      deleted\nProxy sync:  deferred\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, tt.body)
			}))
			defer server.Close()

			var out bytes.Buffer
			if err := appActionTo(&out, server.URL, "demo", tt.action); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got := out.String(); got != tt.want {
				t.Fatalf("output:\n got %q\nwant %q", got, tt.want)
			}
		})
	}
}

func TestPrintAppDetail(t *testing.T) {
	base := "Application Details\n-------------------\nID:      cid\nName:    demo\nImage:   nginx\nState:   running\nRunning: true\n"
	restarts := 2

	tests := []struct {
		name string
		app  AppDetail
		want string
	}{
		{name: "older controller", app: AppDetail{ID: "cid", Name: "/demo", Image: "nginx", State: "running", Running: true}, want: base},
		{
			name: "restarts without health",
			app:  AppDetail{ID: "cid", Name: "/demo", Image: "nginx", State: "running", Running: true, RestartCount: &restarts},
			want: base + "Restarts: 2\n",
		},
		{
			name: "restarts and health",
			app:  AppDetail{ID: "cid", Name: "/demo", Image: "nginx", State: "running", Running: true, RestartCount: &restarts, Health: "healthy"},
			want: base + "Restarts: 2\nHealth:  healthy\n",
		},
		{
			name: "hardening gaps",
			app: AppDetail{ID: "cid", Name: "/demo", Image: "nginx", State: "running", Running: true, RestartCount: &restarts, Health: "healthy",
				HardeningGaps: []string{"capabilities not dropped", "pids limit\x1b"}},
			want: base + "Restarts: 2\nHealth:  healthy\nHardening gaps: capabilities not dropped, pids limit\\x1b (redeploy to apply)\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer
			printAppDetail(&out, tt.app)
			if got := out.String(); got != tt.want {
				t.Fatalf("output:\n got %q\nwant %q", got, tt.want)
			}
		})
	}
}

func TestLifecycleTimeoutCoversReadiness(t *testing.T) {
	// restart 30s + readiness 10s (+5s slack) + lock 10s + 2x60s sync.
	const worstCase = 30 + 15 + 10 + 120 // seconds
	if lifecycleTimeout.Seconds() <= worstCase {
		t.Fatalf("lifecycleTimeout = %s, want more than %ds", lifecycleTimeout, worstCase)
	}
}
