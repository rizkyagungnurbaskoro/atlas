package docker

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/api/types/volume"
)

// Volume ownership tests run DeployFromSpecWithProgress against the fake
// Engine API from deploy_cleanup_test.go. They never touch a real daemon.

const (
	reqVolumeCreate = "POST /volumes/create"
	foreignApp      = "other-app"
)

func reqVolumeInspect(name string) string {
	return "GET /volumes/" + name
}

func ownedVolume(name, app string) volume.Volume {
	return volume.Volume{
		Name:   name,
		Driver: "local",
		Labels: map[string]string{"atlas.managed": "true", "atlas.app": app},
	}
}

// volumeStore is a stateful fake of the Engine volume endpoints. Like
// Docker, creating a name that already exists returns the stored volume
// unchanged (201) without applying the requested labels.
type volumeStore struct {
	t *testing.T

	mu      sync.Mutex
	volumes map[string]volume.Volume

	inspectStatus  int            // non-zero: every inspect fails with it
	createStatus   int            // non-zero: every create fails with it
	conflictVolume *volume.Volume // stored when create fails with 409
	createResponse *volume.Volume // returned by a 201 create instead of state

	// barrierN > 0 holds the first barrierN inspects until all have
	// arrived, forcing concurrent deploys to race on create.
	barrierN int
	inspects int
	barrier  chan struct{}

	createRequests []volume.CreateRequest
}

func newVolumeStore(t *testing.T, existing ...volume.Volume) *volumeStore {
	s := &volumeStore{
		t:       t,
		volumes: make(map[string]volume.Volume),
		barrier: make(chan struct{}),
	}
	for _, v := range existing {
		s.volumes[v.Name] = v
	}
	return s
}

func (s *volumeStore) waitBarrier() {
	s.mu.Lock()
	s.inspects++
	n := s.inspects
	if s.barrierN > 0 && n == s.barrierN {
		close(s.barrier)
	}
	s.mu.Unlock()

	if s.barrierN == 0 || n > s.barrierN {
		return
	}

	select {
	case <-s.barrier:
	case <-time.After(5 * time.Second):
		s.t.Errorf("volume inspect barrier: only %d of %d inspects arrived", n, s.barrierN)
	}
}

func (s *volumeStore) serve(w http.ResponseWriter, r *http.Request, path string, body []byte) {
	switch {
	case r.Method == http.MethodGet && strings.HasPrefix(path, "/volumes/"):
		s.waitBarrier()

		name := strings.TrimPrefix(path, "/volumes/")
		s.mu.Lock()
		v, ok := s.volumes[name]
		s.mu.Unlock()

		switch {
		case s.inspectStatus != 0:
			writeEngineError(w, s.inspectStatus)
		case !ok:
			writeEngineError(w, http.StatusNotFound)
		default:
			writeEngineJSON(w, http.StatusOK, v)
		}

	case r.Method == http.MethodPost && path == "/volumes/create":
		var req volume.CreateRequest
		if err := json.Unmarshal(body, &req); err != nil {
			s.t.Errorf("decode volume create body: %v", err)
		}

		s.mu.Lock()
		defer s.mu.Unlock()
		s.createRequests = append(s.createRequests, req)

		if s.createStatus != 0 {
			if s.createStatus == http.StatusConflict && s.conflictVolume != nil {
				s.volumes[req.Name] = *s.conflictVolume
			}
			writeEngineError(w, s.createStatus)
			return
		}
		if s.createResponse != nil {
			writeEngineJSON(w, http.StatusCreated, *s.createResponse)
			return
		}
		if existing, ok := s.volumes[req.Name]; ok {
			writeEngineJSON(w, http.StatusCreated, existing)
			return
		}

		driver := req.Driver
		if driver == "" {
			driver = "local"
		}
		created := volume.Volume{Name: req.Name, Driver: driver, Labels: req.Labels}
		s.volumes[req.Name] = created
		writeEngineJSON(w, http.StatusCreated, created)

	default:
		s.t.Errorf("fake engine: unexpected volume request %s %s", r.Method, path)
		writeEngineError(w, http.StatusNotImplemented)
	}
}

func (s *volumeStore) creates() []volume.CreateRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]volume.CreateRequest(nil), s.createRequests...)
}

func (s *volumeStore) stored(name string) (volume.Volume, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.volumes[name]
	return v, ok
}

func volumeTestSpec(volumes ...VolumeSpec) DeploySpec {
	spec := cleanupTestSpec()
	spec.Volumes = volumes
	return spec
}

// createMounts decodes HostConfig.Mounts from a POST /containers/create body.
func createMounts(t *testing.T, body []byte) []mount.Mount {
	t.Helper()

	var req struct {
		HostConfig struct {
			Mounts []mount.Mount
		}
	}
	if err := json.Unmarshal(body, &req); err != nil {
		t.Fatalf("decode container create body: %v", err)
	}
	return req.HostConfig.Mounts
}

func TestVolumeOwnedBy(t *testing.T) {
	tests := []struct {
		name string
		v    volume.Volume
		want bool
	}{
		{name: "owned local volume", v: ownedVolume("data", "app"), want: true},
		{name: "nil labels", v: volume.Volume{Name: "data", Driver: "local"}},
		{name: "other app", v: ownedVolume("data", foreignApp)},
		{name: "managed false", v: volume.Volume{Name: "data", Driver: "local",
			Labels: map[string]string{"atlas.managed": "false", "atlas.app": "app"}}},
		{name: "missing app label", v: volume.Volume{Name: "data", Driver: "local",
			Labels: map[string]string{"atlas.managed": "true"}}},
		{name: "missing managed label", v: volume.Volume{Name: "data", Driver: "local",
			Labels: map[string]string{"atlas.app": "app"}}},
		{name: "non-local driver", v: func() volume.Volume {
			v := ownedVolume("data", "app")
			v.Driver = "nfs"
			return v
		}()},
		{name: "empty driver", v: func() volume.Volume {
			v := ownedVolume("data", "app")
			v.Driver = ""
			return v
		}()},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := volumeOwnedBy(tt.v, "app"); got != tt.want {
				t.Errorf("volumeOwnedBy = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestDeployVolumeOwnershipFakeEngine(t *testing.T) {
	dataRW := VolumeSpec{Name: "data", ContainerPath: "/var/lib/data"}
	dataRO := VolumeSpec{Name: "data", ContainerPath: "/srv/data", ReadOnly: true}
	cache := VolumeSpec{Name: "cache", ContainerPath: "/var/cache/app"}

	foreign := ownedVolume("data", foreignApp)
	unmanaged := volume.Volume{Name: "data", Driver: "local"}
	nfs := ownedVolume("data", "cleanup-demo")
	nfs.Driver = "nfs"

	preCreate := []string{reqContainerInspect, reqPreviousInspect, reqImageInspect, reqNetworkInspect}
	order := func(steps ...string) []string {
		return append(append([]string(nil), preCreate...), steps...)
	}
	events := func(volumes ...string) []string {
		out := append([]string(nil), eventsBeforeCreate...)
		for _, v := range volumes {
			out = append(out, "Preparing volume: "+v)
		}
		return out
	}
	successEvents := func(volumes ...string) []string {
		return append(events(volumes...), eventsSuccess[len(eventsBeforeCreate):]...)
	}

	tests := []struct {
		name    string
		store   func(*volumeStore)
		volumes []VolumeSpec

		wantErr      string // substring; "" means success
		wantNotOwned bool
		wantOrder    []string
		wantEvents   []string
		// wantCreated lists volumes that must have been created with
		// owner labels and driver local, in order.
		wantCreated []string
		// wantStored is checked after the deploy: volume name -> owner.
		wantStored map[string]string
	}{
		{
			name:        "missing volume is created with owner labels",
			volumes:     []VolumeSpec{dataRW},
			wantOrder:   order(reqVolumeInspect("data"), reqVolumeCreate, reqContainerCreate, reqContainerStart),
			wantEvents:  successEvents("data"),
			wantCreated: []string{"data"},
			wantStored:  map[string]string{"data": "cleanup-demo"},
		},
		{
			name:       "existing same-app volume is reused",
			store:      func(s *volumeStore) { s.volumes["data"] = ownedVolume("data", "cleanup-demo") },
			volumes:    []VolumeSpec{dataRW},
			wantOrder:  order(reqVolumeInspect("data"), reqContainerCreate, reqContainerStart),
			wantEvents: successEvents("data"),
		},
		{
			name:         "unmanaged volume is rejected",
			store:        func(s *volumeStore) { s.volumes["data"] = unmanaged },
			volumes:      []VolumeSpec{dataRW},
			wantErr:      "volume data",
			wantNotOwned: true,
			wantOrder:    order(reqVolumeInspect("data")),
			wantEvents:   events("data"),
		},
		{
			name:         "volume owned by another app is rejected",
			store:        func(s *volumeStore) { s.volumes["data"] = foreign },
			volumes:      []VolumeSpec{dataRW},
			wantErr:      "volume data",
			wantNotOwned: true,
			wantOrder:    order(reqVolumeInspect("data")),
			wantEvents:   events("data"),
			wantStored:   map[string]string{"data": foreignApp},
		},
		{
			name: "read-only mount of foreign volume is rejected",
			store: func(s *volumeStore) {
				s.volumes["data"] = foreign
			},
			volumes:      []VolumeSpec{dataRO},
			wantErr:      "volume data",
			wantNotOwned: true,
			wantOrder:    order(reqVolumeInspect("data")),
			wantEvents:   events("data"),
		},
		{
			name: "atlas.managed=false is rejected",
			store: func(s *volumeStore) {
				s.volumes["data"] = volume.Volume{Name: "data", Driver: "local",
					Labels: map[string]string{"atlas.managed": "false", "atlas.app": "cleanup-demo"}}
			},
			volumes:      []VolumeSpec{dataRW},
			wantErr:      "volume data",
			wantNotOwned: true,
			wantOrder:    order(reqVolumeInspect("data")),
			wantEvents:   events("data"),
		},
		{
			name: "missing atlas.app is rejected",
			store: func(s *volumeStore) {
				s.volumes["data"] = volume.Volume{Name: "data", Driver: "local",
					Labels: map[string]string{"atlas.managed": "true"}}
			},
			volumes:      []VolumeSpec{dataRW},
			wantErr:      "volume data",
			wantNotOwned: true,
			wantOrder:    order(reqVolumeInspect("data")),
			wantEvents:   events("data"),
		},
		{
			name:         "same app with non-local driver is rejected",
			store:        func(s *volumeStore) { s.volumes["data"] = nfs },
			volumes:      []VolumeSpec{dataRW},
			wantErr:      "volume data",
			wantNotOwned: true,
			wantOrder:    order(reqVolumeInspect("data")),
			wantEvents:   events("data"),
		},
		{
			name:       "volume inspect failure is not an ownership error",
			store:      func(s *volumeStore) { s.inspectStatus = http.StatusInternalServerError },
			volumes:    []VolumeSpec{dataRW},
			wantErr:    "prepare volume: inspect volume data",
			wantOrder:  order(reqVolumeInspect("data")),
			wantEvents: events("data"),
		},
		{
			name:        "volume create failure stops deploy",
			store:       func(s *volumeStore) { s.createStatus = http.StatusInternalServerError },
			volumes:     []VolumeSpec{dataRW},
			wantErr:     "prepare volume: create volume data",
			wantOrder:   order(reqVolumeInspect("data"), reqVolumeCreate),
			wantEvents:  events("data"),
			wantCreated: []string{"data"},
		},
		{
			name: "create conflict then foreign owner is rejected",
			store: func(s *volumeStore) {
				s.createStatus = http.StatusConflict
				s.conflictVolume = &foreign
			},
			volumes:      []VolumeSpec{dataRW},
			wantErr:      "volume data",
			wantNotOwned: true,
			wantOrder:    order(reqVolumeInspect("data"), reqVolumeCreate, reqVolumeInspect("data")),
			wantEvents:   events("data"),
			wantCreated:  []string{"data"},
		},
		{
			name: "create conflict then same-app owner is reused",
			store: func(s *volumeStore) {
				s.createStatus = http.StatusConflict
				v := ownedVolume("data", "cleanup-demo")
				s.conflictVolume = &v
			},
			volumes: []VolumeSpec{dataRW},
			wantOrder: order(reqVolumeInspect("data"), reqVolumeCreate, reqVolumeInspect("data"),
				reqContainerCreate, reqContainerStart),
			wantEvents:  successEvents("data"),
			wantCreated: []string{"data"},
		},
		{
			name: "create conflict then re-inspect failure is not an ownership error",
			store: func(s *volumeStore) {
				s.createStatus = http.StatusConflict
			},
			volumes:     []VolumeSpec{dataRW},
			wantErr:     "prepare volume: inspect volume data",
			wantOrder:   order(reqVolumeInspect("data"), reqVolumeCreate, reqVolumeInspect("data")),
			wantEvents:  events("data"),
			wantCreated: []string{"data"},
		},
		{
			name:         "create returning foreign volume is rejected",
			store:        func(s *volumeStore) { s.createResponse = &foreign },
			volumes:      []VolumeSpec{dataRW},
			wantErr:      "volume data",
			wantNotOwned: true,
			wantOrder:    order(reqVolumeInspect("data"), reqVolumeCreate),
			wantEvents:   events("data"),
			wantCreated:  []string{"data"},
		},
		{
			name:        "duplicate volume name is prepared once",
			volumes:     []VolumeSpec{dataRW, dataRO},
			wantOrder:   order(reqVolumeInspect("data"), reqVolumeCreate, reqContainerCreate, reqContainerStart),
			wantEvents:  successEvents("data"),
			wantCreated: []string{"data"},
		},
		{
			name:         "second volume foreign leaves first in place and creates no container",
			store:        func(s *volumeStore) { s.volumes["data"] = foreign },
			volumes:      []VolumeSpec{cache, dataRW},
			wantErr:      "volume data",
			wantNotOwned: true,
			wantOrder: order(reqVolumeInspect("cache"), reqVolumeCreate,
				reqVolumeInspect("data")),
			wantEvents:  events("cache", "data"),
			wantCreated: []string{"cache"},
			wantStored:  map[string]string{"cache": "cleanup-demo", "data": foreignApp},
		},
		{
			name:    "success path prepares volumes after network and before container",
			store:   func(s *volumeStore) { s.volumes["cache"] = ownedVolume("cache", "cleanup-demo") },
			volumes: []VolumeSpec{cache, dataRW},
			wantOrder: order(reqVolumeInspect("cache"), reqVolumeInspect("data"), reqVolumeCreate,
				reqContainerCreate, reqContainerStart),
			wantEvents:  successEvents("cache", "data"),
			wantCreated: []string{"data"},
			wantStored:  map[string]string{"cache": "cleanup-demo", "data": "cleanup-demo"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := newVolumeStore(t)
			if tt.store != nil {
				tt.store(store)
			}
			engine := &fakeEngine{volumes: store.serve}
			m := newFakeEngineManager(t, engine)

			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()

			var gotEvents []string
			reporter := func(event DeployEvent) {
				gotEvents = append(gotEvents, event.Message)
				if strings.HasPrefix(event.Message, "Preparing volume: ") &&
					(event.Type != "progress" || event.Stage != "volume") {
					t.Errorf("volume event = %+v, want type progress, stage volume", event)
				}
			}

			spec := volumeTestSpec(tt.volumes...)
			id, err := m.DeployFromSpecWithProgress(ctx, spec, reporter)

			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("deploy error = %v, want nil", err)
				}
				if id != fakeContainerID {
					t.Errorf("deploy ID = %q, want %q", id, fakeContainerID)
				}
			} else {
				if err == nil {
					t.Fatalf("deploy error = nil, want error containing %q", tt.wantErr)
				}
				if !strings.Contains(err.Error(), tt.wantErr) {
					t.Errorf("deploy error = %q, want substring %q", err, tt.wantErr)
				}
				if id != "" {
					t.Errorf("deploy ID = %q, want empty", id)
				}
				if strings.Contains(err.Error(), foreignApp) {
					t.Errorf("deploy error %q leaks foreign label value", err)
				}
			}
			if got := errors.Is(err, ErrVolumeNotOwned); got != tt.wantNotOwned {
				t.Errorf("errors.Is(%v, ErrVolumeNotOwned) = %v, want %v", err, got, tt.wantNotOwned)
			}

			requests := engine.log()
			gotOrder := make([]string, 0, len(requests))
			for _, req := range requests {
				gotOrder = append(gotOrder, req.String())
				if req.Method == http.MethodDelete || req.Method == http.MethodPut {
					t.Errorf("unexpected mutating request %s", req)
				}
			}
			if !reflect.DeepEqual(gotOrder, tt.wantOrder) {
				t.Errorf("request order:\n got %q\nwant %q", gotOrder, tt.wantOrder)
			}
			if !reflect.DeepEqual(gotEvents, tt.wantEvents) {
				t.Errorf("progress events:\n got %q\nwant %q", gotEvents, tt.wantEvents)
			}

			creates := store.creates()
			if len(creates) != len(tt.wantCreated) {
				t.Errorf("volume creates = %d, want %d", len(creates), len(tt.wantCreated))
			}
			for i, req := range creates {
				if i < len(tt.wantCreated) && req.Name != tt.wantCreated[i] {
					t.Errorf("volume create[%d] name = %q, want %q", i, req.Name, tt.wantCreated[i])
				}
				if req.Driver != "local" {
					t.Errorf("volume create %s driver = %q, want local", req.Name, req.Driver)
				}
				wantLabels := map[string]string{"atlas.managed": "true", "atlas.app": "cleanup-demo"}
				if !reflect.DeepEqual(req.Labels, wantLabels) {
					t.Errorf("volume create %s labels = %v, want %v", req.Name, req.Labels, wantLabels)
				}
			}

			for name, owner := range tt.wantStored {
				v, ok := store.stored(name)
				if !ok {
					t.Errorf("volume %s missing after deploy", name)
					continue
				}
				if v.Labels["atlas.app"] != owner {
					t.Errorf("volume %s owner = %q, want %q (never relabeled)", name, v.Labels["atlas.app"], owner)
				}
			}

			// On success the container must mount exactly the spec
			// volumes, unchanged, with owner labels for auto-create.
			for _, req := range requests {
				if req.String() != reqContainerCreate {
					continue
				}
				mounts := createMounts(t, req.Body)
				if len(mounts) != len(tt.volumes) {
					t.Fatalf("container mounts = %d, want %d", len(mounts), len(tt.volumes))
				}
				for i, mnt := range mounts {
					want := tt.volumes[i]
					if mnt.Type != mount.TypeVolume || mnt.Source != want.Name ||
						mnt.Target != want.ContainerPath || mnt.ReadOnly != want.ReadOnly {
						t.Errorf("mount[%d] = %+v, want volume %s -> %s ro=%v",
							i, mnt, want.Name, want.ContainerPath, want.ReadOnly)
					}
					wantLabels := map[string]string{"atlas.managed": "true", "atlas.app": "cleanup-demo"}
					if mnt.VolumeOptions == nil || !reflect.DeepEqual(mnt.VolumeOptions.Labels, wantLabels) {
						t.Errorf("mount[%d] VolumeOptions = %+v, want labels %v", i, mnt.VolumeOptions, wantLabels)
					}
				}
			}
		})
	}
}

// TestDeployWithoutVolumesMakesNoVolumeRequests guards the existing
// deploy path: a spec without volumes must not touch /volumes.
func TestDeployWithoutVolumesMakesNoVolumeRequests(t *testing.T) {
	// No volume hook: any /volumes request fails the test in the fake.
	engine := &fakeEngine{}
	m := newFakeEngineManager(t, engine)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var events []string
	id, err := m.DeployFromSpecWithProgress(ctx, cleanupTestSpec(), func(e DeployEvent) {
		events = append(events, e.Message)
	})
	if err != nil {
		t.Fatalf("deploy error = %v, want nil", err)
	}
	if id != fakeContainerID {
		t.Errorf("deploy ID = %q, want %q", id, fakeContainerID)
	}

	var gotOrder []string
	for _, req := range engine.log() {
		gotOrder = append(gotOrder, req.String())
		if strings.HasPrefix(req.Path, "/volumes") {
			t.Errorf("unexpected volume request %s", req)
		}
		if req.String() == reqContainerCreate {
			if mounts := createMounts(t, req.Body); len(mounts) != 0 {
				t.Errorf("container mounts = %+v, want none", mounts)
			}
		}
	}
	wantOrder := []string{
		reqContainerInspect, reqPreviousInspect, reqImageInspect, reqNetworkInspect,
		reqContainerCreate, reqContainerStart,
	}
	if !reflect.DeepEqual(gotOrder, wantOrder) {
		t.Errorf("request order:\n got %q\nwant %q", gotOrder, wantOrder)
	}
	if !reflect.DeepEqual(events, eventsSuccess) {
		t.Errorf("progress events:\n got %q\nwant %q", events, eventsSuccess)
	}
}

// TestDeployVolumeOwnershipConcurrent forces two deploys to both see the
// volume as missing and race on create against Docker-like semantics
// (create of an existing name returns it unchanged).
func TestDeployVolumeOwnershipConcurrent(t *testing.T) {
	tests := []struct {
		name         string
		apps         [2]string
		wantSuccess  int
		wantNotOwned int
	}{
		{
			name:         "different apps: first create wins, other rejected",
			apps:         [2]string{"race-a", "race-b"},
			wantSuccess:  1,
			wantNotOwned: 1,
		},
		{
			// Distinct deployments of one app (same atlas.app label) are
			// modeled as identical specs; the fake does not track
			// container names, so both pass the volume step.
			name:        "same app: both pass the volume step",
			apps:        [2]string{"race-a", "race-a"},
			wantSuccess: 2,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := newVolumeStore(t)
			store.barrierN = 2
			engine := &fakeEngine{volumes: store.serve}
			m := newFakeEngineManager(t, engine)

			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()

			var wg sync.WaitGroup
			errs := make([]error, len(tt.apps))
			for i, app := range tt.apps {
				wg.Add(1)
				go func() {
					defer wg.Done()
					spec := volumeTestSpec(VolumeSpec{Name: "shared", ContainerPath: "/data"})
					spec.Name = app
					_, errs[i] = m.DeployFromSpecWithProgress(ctx, spec, nil)
				}()
			}
			wg.Wait()

			success, notOwned := 0, 0
			winner := ""
			for i, err := range errs {
				switch {
				case err == nil:
					success++
					winner = tt.apps[i]
				case errors.Is(err, ErrVolumeNotOwned):
					notOwned++
				default:
					t.Errorf("deploy %s error = %v, want nil or ErrVolumeNotOwned", tt.apps[i], err)
				}
			}
			if success != tt.wantSuccess || notOwned != tt.wantNotOwned {
				t.Fatalf("success=%d notOwned=%d, want %d and %d (errs %v)",
					success, notOwned, tt.wantSuccess, tt.wantNotOwned, errs)
			}

			if got := len(store.creates()); got != 2 {
				t.Errorf("volume creates = %d, want 2 (both saw the volume missing)", got)
			}
			v, ok := store.stored("shared")
			if !ok || v.Labels["atlas.app"] != winner {
				t.Errorf("stored volume = %+v, want owner %q", v, winner)
			}

			containerCreates := 0
			for _, req := range engine.log() {
				if req.Method == http.MethodDelete {
					t.Errorf("unexpected DELETE %s", req)
				}
				if req.String() != reqContainerCreate {
					continue
				}
				containerCreates++
				if got := req.Query.Get("name"); got != winner {
					t.Errorf("container created for %q, want only %q", got, winner)
				}
			}
			if containerCreates != tt.wantSuccess {
				t.Errorf("container creates = %d, want %d", containerCreates, tt.wantSuccess)
			}
		})
	}
}
