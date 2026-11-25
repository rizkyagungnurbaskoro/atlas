package docker

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"
)

// Image pull progress against the fake Engine API; never a real daemon.

const pullTestImage = "nginx:stable-alpine"

// pullEngine serves a missing image and answers the pull with status
// (and the body lines when status is 200).
func pullEngine(t *testing.T, status int, lines ...string) *fakeEngine {
	t.Helper()
	return &fakeEngine{
		handle: func(w http.ResponseWriter, r *http.Request, path string, _ []byte) bool {
			switch {
			case r.Method == http.MethodGet && path == "/images/"+pullTestImage+"/json":
				writeEngineError(w, http.StatusNotFound)
			case r.Method == http.MethodPost && path == "/images/create":
				if status != http.StatusOK {
					writeEngineError(w, status)
					return true
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(strings.Join(lines, "\n") + "\n"))
			default:
				t.Errorf("fake engine: unexpected request %s %s", r.Method, path)
				writeEngineError(w, http.StatusNotImplemented)
			}
			return true
		},
	}
}

// TestEnsureImageWithProgressReportsNewStatuses is a regression test for
// the inverted filter that reported empty and repeated statuses and
// dropped new ones.
func TestEnsureImageWithProgressReportsNewStatuses(t *testing.T) {
	engine := pullEngine(t, http.StatusOK,
		`{"status":"Pulling from library/nginx","id":"stable-alpine"}`,
		`{"status":"Pulling fs layer","id":"aaa"}`,
		`{"status":"Pulling fs layer","id":"aaa"}`,
		`{"status":"Pulling fs layer","id":"bbb"}`,
		`{"id":"aaa","progressDetail":{}}`,
		`{"status":"Downloading","id":"aaa","progressDetail":{"current":1,"total":2}}`,
		`{"status":"Downloading","id":"aaa","progressDetail":{"current":2,"total":2}}`,
		`{"status":"Download complete","id":"aaa"}`,
		`{"status":"Digest: sha256:0123"}`,
		`{"status":"Status: Downloaded newer image for nginx:stable-alpine"}`,
	)
	m := newFakeEngineManager(t, engine)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var got []string
	err := m.ensureImageWithProgress(ctx, pullTestImage, func(e DeployEvent) {
		if e.Type != "progress" || e.Stage != "image" {
			t.Errorf("event = %+v, want an image progress event", e)
		}
		got = append(got, e.Message)
	})
	if err != nil {
		t.Fatalf("ensureImageWithProgress: %v", err)
	}

	want := []string{
		"Checking image: " + pullTestImage,
		"Layer stable-alpine: Pulling from library/nginx",
		"Layer aaa: Pulling fs layer",
		"Layer bbb: Pulling fs layer",
		"Layer aaa: Downloading",
		"Layer aaa: Download complete",
		"Digest: sha256:0123",
		"Status: Downloaded newer image for nginx:stable-alpine",
		"Image ready: " + pullTestImage,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("progress:\n got %q\nwant %q", got, want)
	}
}

func TestEnsureImageWithProgressClassifiesErrors(t *testing.T) {
	tests := []struct {
		name   string
		status int
		lines  []string
		want   error
	}{
		{name: "pull request not found", status: http.StatusNotFound, want: ErrImageNotFound},
		{name: "pull request failed", status: http.StatusInternalServerError, want: ErrImagePullFailed},
		{
			name: "stream error not found", status: http.StatusOK,
			lines: []string{`{"errorDetail":{"code":404,"message":"manifest unknown"},"error":"manifest unknown"}`},
			want:  ErrImageNotFound,
		},
		{
			name: "stream error", status: http.StatusOK,
			lines: []string{
				`{"status":"Pulling fs layer","id":"aaa"}`,
				`{"errorDetail":{"message":"unexpected EOF"},"error":"unexpected EOF"}`,
			},
			want: ErrImagePullFailed,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newFakeEngineManager(t, pullEngine(t, tt.status, tt.lines...))

			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()

			var messages []string
			err := m.ensureImageWithProgress(ctx, pullTestImage, func(e DeployEvent) {
				messages = append(messages, e.Message)
			})
			if !errors.Is(err, tt.want) {
				t.Fatalf("error = %v, want %v", err, tt.want)
			}
			for _, msg := range messages {
				if strings.HasPrefix(msg, "Image ready") {
					t.Errorf("failed pull reported %q", msg)
				}
			}
		})
	}
}

func TestClassifyImagePullError(t *testing.T) {
	if err := classifyImagePullError(pullTestImage, context.DeadlineExceeded); !errors.Is(err, ErrImagePullFailed) ||
		!errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("deadline: error = %v, want ErrImagePullFailed wrapping the cause", err)
	}
	if err := classifyImagePullError(pullTestImage, errors.New("boom")); errors.Is(err, ErrImageNotFound) {
		t.Errorf("generic error classified as not found: %v", err)
	}
}
