package docker

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// TestNotFoundErrorsQuoteTheReference: a lifecycle reference comes from
// the request path, so it may hold CR, LF or ESC. The controller logs
// the manager's error with %v, so the error must carry the reference
// quoted, never raw, or a request could forge log lines.
func TestNotFoundErrorsQuoteTheReference(t *testing.T) {
	const ref = "web\nforged log line\r\x1b[31m"

	ops := []struct {
		name string
		call func(*Manager, context.Context) error
	}{
		{"inspect", func(m *Manager, ctx context.Context) error { _, err := m.InspectApp(ctx, ref); return err }},
		{"logs", func(m *Manager, ctx context.Context) error { _, err := m.GetAppLogs(ctx, ref); return err }},
		{"stop", func(m *Manager, ctx context.Context) error { return m.StopApp(ctx, ref) }},
		{"start", func(m *Manager, ctx context.Context) error { return m.StartApp(ctx, ref) }},
		{"restart", func(m *Manager, ctx context.Context) error { return m.RestartApp(ctx, ref) }},
		{"delete", func(m *Manager, ctx context.Context) error { return m.DeleteApp(ctx, ref) }},
		{"rollback", func(m *Manager, ctx context.Context) error { _, err := m.RollbackApp(ctx, ref); return err }},
	}

	for _, op := range ops {
		t.Run(op.name, func(t *testing.T) {
			re := newRedeployEngine(t) // no containers: every inspect is 404
			m := newFakeEngineManager(t, &fakeEngine{handle: re.handle})
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()

			err := op.call(m, ctx)
			if err == nil {
				t.Fatal("error = nil, want not found")
			}
			if !errors.Is(err, ErrNotFound) && !errors.Is(err, ErrNoPreviousVersion) {
				t.Errorf("error = %v, want ErrNotFound or ErrNoPreviousVersion", err)
			}
			if strings.ContainsAny(err.Error(), "\n\r\x1b") {
				t.Errorf("error %q contains a raw control character from the reference", err.Error())
			}
		})
	}
}
