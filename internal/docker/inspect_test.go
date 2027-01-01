package docker

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/moby/moby/api/types/container"
)

// TestInspectAppReadinessFields checks the additive M8 inspect fields
// against a fake Engine and pins the JSON keys.
func TestInspectAppReadinessFields(t *testing.T) {
	tests := []struct {
		name     string
		modify   func(*container.InspectResponse)
		want     AppDetail
		wantJSON string
	}{
		{
			name: "running without health check",
			want: AppDetail{ID: readyAppID, Name: "/demo", State: "running", Running: true},
			wantJSON: `{"id":"` + readyAppID + `","name":"/demo","image":"","state":"running","running":true,` +
				`"restart_count":0,"exit_code":0}`,
		},
		{
			name: "exited after restarts with health",
			modify: func(c *container.InspectResponse) {
				c.RestartCount = 4
				c.State.Status = container.StateExited
				c.State.Running = false
				c.State.ExitCode = 2
				c.State.Health = &container.Health{Status: container.Unhealthy}
			},
			want: AppDetail{ID: readyAppID, Name: "/demo", State: "exited", RestartCount: 4, Health: "unhealthy", ExitCode: 2},
			wantJSON: `{"id":"` + readyAppID + `","name":"/demo","image":"","state":"exited","running":false,` +
				`"restart_count":4,"health":"unhealthy","exit_code":2}`,
		},
		{
			name: "created before hardening",
			modify: func(c *container.InspectResponse) {
				c.HostConfig = &container.HostConfig{}
			},
			want: AppDetail{ID: readyAppID, Name: "/demo", State: "running", Running: true,
				HardeningGaps: []string{"capabilities not dropped", "capability allow-list", "no-new-privileges", "pids limit"}},
			wantJSON: `{"id":"` + readyAppID + `","name":"/demo","image":"","state":"running","running":true,` +
				`"restart_count":0,"exit_code":0,` +
				`"hardening_gaps":["capabilities not dropped","capability allow-list","no-new-privileges","pids limit"]}`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newReadinessEngine(t)
			e.app = func(int) *container.InspectResponse {
				c := readyInspect()
				if tt.modify != nil {
					tt.modify(c)
				}
				return c
			}
			manager, _, _ := newReadinessManager(t, e)

			got, err := manager.InspectApp(context.Background(), readyAppID)
			if err != nil {
				t.Fatalf("InspectApp: %v", err)
			}
			if !reflect.DeepEqual(*got, tt.want) {
				t.Errorf("InspectApp = %+v, want %+v", *got, tt.want)
			}
			encoded, err := json.Marshal(got)
			if err != nil {
				t.Fatal(err)
			}
			if string(encoded) != tt.wantJSON {
				t.Errorf("JSON = %s, want %s", encoded, tt.wantJSON)
			}
		})
	}
}
