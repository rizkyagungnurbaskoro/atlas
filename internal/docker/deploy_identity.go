package docker

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/client"
	"github.com/rizkyagungnurbaskoro/atlas/internal/appaddr"
)

// Container label schema v1 for application containers created by
// DeployFromSpecWithProgress (see docs/adr/0003-deployment-identity.md).
//
// Labels are persisted state: never rename or repurpose a key. Bump
// appLabelSchemaVersion on any breaking change. Readers must tolerate
// missing labels, because containers created before M7 carry only
// atlas.managed and the route labels.
const (
	labelManaged       = "atlas.managed"
	labelSchema        = "atlas.schema"
	labelApp           = "atlas.app"
	labelDeployID      = "atlas.deploy.id"
	labelRouteHostname = "atlas.route.hostname"
	labelRoutePort     = "atlas.route.port"

	appLabelSchemaVersion = "1"
)

// createCleanupTimeout bounds the detached inspect/remove that runs when
// ContainerCreate fails after the daemon may already have created it.
const createCleanupTimeout = 10 * time.Second

// newDeployID returns a 128-bit random deployment identifier encoded as
// 32 lowercase hex characters. One is generated per deploy call.
func newDeployID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("generate deployment id: %w", err)
	}

	return hex.EncodeToString(b[:]), nil
}

// appContainerLabels returns the schema v1 labels for an application
// container routed under baseDomain. A fresh map is returned on every
// call.
func appContainerLabels(spec DeploySpec, deployID, baseDomain string) map[string]string {
	return map[string]string{
		labelManaged:       "true",
		labelSchema:        appLabelSchemaVersion,
		labelApp:           spec.Name,
		labelDeployID:      deployID,
		labelRouteHostname: appaddr.Hostname(spec.Name, baseDomain),
		labelRoutePort:     fmt.Sprintf("%d", spec.ContainerPort),
	}
}

// removeInFlightContainer handles a failed ContainerCreate whose request
// may still have created the container (for example when the deploy
// context was canceled while the daemon was working). It inspects name
// with a detached, bounded context and force-removes the container by
// its inspected ID only if it is Atlas-managed and carries this deploy's
// identifier. A container that merely shares the name is never touched.
//
// It reports the removed container ID ("" when nothing was removed) and
// any error encountered while checking or removing.
func (m *Manager) removeInFlightContainer(
	ctx context.Context,
	name string,
	deployID string,
) (string, error) {
	if deployID == "" {
		return "", nil
	}

	cleanupCtx, cancel := context.WithTimeout(
		context.WithoutCancel(ctx),
		createCleanupTimeout,
	)
	defer cancel()

	result, err := m.client.ContainerInspect(
		cleanupCtx,
		name,
		client.ContainerInspectOptions{},
	)
	if err != nil {
		if errdefs.IsNotFound(err) {
			return "", nil
		}

		return "", fmt.Errorf("inspect container %q: %w", name, err)
	}

	c := result.Container
	if c.ID == "" ||
		c.Config == nil ||
		c.Config.Labels[labelManaged] != "true" ||
		c.Config.Labels[labelDeployID] != deployID {
		return "", nil
	}

	if _, err := m.client.ContainerRemove(
		cleanupCtx,
		c.ID,
		client.ContainerRemoveOptions{Force: true},
	); err != nil {
		if errdefs.IsNotFound(err) {
			// Already gone (removed concurrently): nothing left to clean.
			return "", nil
		}

		return "", fmt.Errorf("remove container %s: %w", c.ID, err)
	}

	return c.ID, nil
}
