package docker

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
)

// Start and restart must never run two versions of one application
// (docs/adr/0009-redeploy-rollback.md, I1): <app>_previous may not run
// while <app> exists, and <app> may not run while an Atlas-managed
// <app>_previous is running. These use the stateful fake Engine and never
// touch a real daemon.

func versionContainer(name string, state container.ContainerState, managed bool) rdContainer {
	labels := map[string]string{labelManaged: "true", labelApp: "web"}
	if !managed {
		labels = map[string]string{"other": "label"}
	}
	return rdContainer{Name: name, Image: "nginx:stable-alpine", Labels: labels, State: state}
}

func TestStartRefusesSecondRunningVersion(t *testing.T) {
	ops := []struct {
		name string
		call func(*Manager, context.Context, string) error
	}{
		{"start", (*Manager).StartApp},
		{"restart", (*Manager).RestartApp},
	}

	tests := []struct {
		name       string
		containers []rdContainer
		ref        string
		wantRefuse bool
		// foreignRunning marks a running container that is not an Atlas
		// version; the fake still counts it for I1 by its name.
		foreignRunning bool
	}{
		{
			name: "previous while current is stopped",
			containers: []rdContainer{
				versionContainer("web", container.StateExited, true),
				versionContainer("web_previous", container.StateExited, true),
			},
			ref:        "web_previous",
			wantRefuse: true,
		},
		{
			name: "previous while current is running",
			containers: []rdContainer{
				versionContainer("web", container.StateRunning, true),
				versionContainer("web_previous", container.StateExited, true),
			},
			ref:        "web_previous",
			wantRefuse: true,
		},
		{
			name: "previous while an unmanaged container holds the name",
			containers: []rdContainer{
				versionContainer("web", container.StateExited, false),
				versionContainer("web_previous", container.StateExited, true),
			},
			ref:        "web_previous",
			wantRefuse: true,
		},
		{
			name: "previous without a current container",
			containers: []rdContainer{
				versionContainer("web_previous", container.StateExited, true),
			},
			ref: "web_previous",
		},
		{
			// Every fake ID starts with "abc", so inspecting "abc" resolves
			// web_previous itself by ID prefix; that is not a current
			// version.
			name: "ID prefix match is not a current version",
			containers: []rdContainer{
				versionContainer("abc_previous", container.StateExited, true),
			},
			ref: "abc_previous",
		},
		{
			name: "current while managed previous is running",
			containers: []rdContainer{
				versionContainer("web", container.StateExited, true),
				versionContainer("web_previous", container.StateRunning, true),
			},
			ref:        "web",
			wantRefuse: true,
		},
		{
			name: "current while managed previous is stopped",
			containers: []rdContainer{
				versionContainer("web", container.StateExited, true),
				versionContainer("web_previous", container.StateExited, true),
			},
			ref: "web",
		},
		{
			name: "current while unmanaged previous is running",
			containers: []rdContainer{
				versionContainer("web", container.StateExited, true),
				versionContainer("web_previous", container.StateRunning, false),
			},
			ref:            "web",
			foreignRunning: true,
		},
		{
			name: "current without a previous version",
			containers: []rdContainer{
				versionContainer("web", container.StateExited, true),
			},
			ref: "web",
		},
	}

	for _, op := range ops {
		for _, tt := range tests {
			t.Run(op.name+"/"+tt.name, func(t *testing.T) {
				re := newRedeployEngine(t)
				for _, c := range tt.containers {
					re.add(c)
				}
				engine := &fakeEngine{handle: re.handle}
				m := newFakeEngineManager(t, engine)

				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()

				err := op.call(m, ctx, tt.ref)

				var mutations []string
				for _, req := range engine.log() {
					if req.Method == http.MethodPost && strings.HasPrefix(req.Path, "/containers/") {
						mutations = append(mutations, req.String())
					}
				}

				if tt.wantRefuse {
					if !errors.Is(err, ErrTwoVersions) || !errors.Is(err, ErrConflict) {
						t.Fatalf("%s(%s) error = %v, want ErrTwoVersions and ErrConflict", op.name, tt.ref, err)
					}
					if len(mutations) != 0 {
						t.Errorf("mutations = %q, want none", mutations)
					}
				} else {
					if err != nil {
						t.Fatalf("%s(%s) error = %v, want nil", op.name, tt.ref, err)
					}
					if len(mutations) != 1 {
						t.Errorf("mutations = %q, want exactly one", mutations)
					}
				}

				if !tt.foreignRunning {
					for _, v := range re.violationLog() {
						t.Errorf("%s", v)
					}
				}
			})
		}
	}
}
