package docker

import (
	"context"
	"reflect"
	"testing"
	"time"
)

// TestDeploySuccessProgressEvents pins every field of the progress events
// a successful deploy emits, in order, so splitting the deploy into
// prepare and create/start steps cannot change what NDJSON clients see.
// Runs against the fake Engine API; never touches a real daemon.
func TestDeploySuccessProgressEvents(t *testing.T) {
	progress := func(stage, message string) DeployEvent {
		return DeployEvent{Type: "progress", Stage: stage, Message: message}
	}

	tests := []struct {
		name    string
		volumes []VolumeSpec
		want    []DeployEvent
	}{
		{
			name: "without volumes",
			want: []DeployEvent{
				progress("image", "Checking image: nginx:stable-alpine"),
				progress("image", "Using cached image: nginx:stable-alpine"),
				progress("container", "Creating container: cleanup-demo"),
				progress("container", "Container created: cleanup-demo"),
				progress("container", "Starting container: cleanup-demo"),
				progress("container", "Container started: cleanup-demo"),
			},
		},
		{
			name: "with a repeated volume",
			volumes: []VolumeSpec{
				{Name: "data", ContainerPath: "/var/lib/data"},
				{Name: "data", ContainerPath: "/srv/data", ReadOnly: true},
			},
			want: []DeployEvent{
				progress("image", "Checking image: nginx:stable-alpine"),
				progress("image", "Using cached image: nginx:stable-alpine"),
				progress("volume", "Preparing volume: data"),
				progress("container", "Creating container: cleanup-demo"),
				progress("container", "Container created: cleanup-demo"),
				progress("container", "Starting container: cleanup-demo"),
				progress("container", "Container started: cleanup-demo"),
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			engine := &fakeEngine{volumes: newVolumeStore(t).serve}
			m := newFakeEngineManager(t, engine)

			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()

			var got []DeployEvent
			id, err := m.DeployFromSpecWithProgress(ctx, volumeTestSpec(tt.volumes...), func(e DeployEvent) {
				got = append(got, e)
			})
			if err != nil {
				t.Fatalf("deploy error = %v, want nil", err)
			}
			if id != fakeContainerID {
				t.Errorf("deploy ID = %q, want %q", id, fakeContainerID)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("progress events:\n got %+v\nwant %+v", got, tt.want)
			}
		})
	}
}
