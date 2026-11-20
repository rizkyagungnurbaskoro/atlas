package docker

import (
	"archive/tar"
	"bytes"
	"context"
	"fmt"
	"io"

	"github.com/moby/moby/client"
)

const (
	atlasProxyContainer = "atlas-proxy"
	proxyCandidateName  = "atlas-routes.conf.candidate"
)

// StageProxyConfig generates application routes and copies
// them to a temporary file inside the Nginx proxy.
//
// It does not modify the active configuration or reload Nginx.
func (m *Manager) StageProxyConfig(ctx context.Context) error {
	routes, err := m.DiscoverProxyRoutes(ctx)
	if err != nil {
		return fmt.Errorf("discover proxy routes: %w", err)
	}

	config, err := generateNginxAppServers(routes, m.baseDomain())
	if err != nil {
		return fmt.Errorf("generate proxy config: %w", err)
	}

	return m.stageProxyContent(ctx, []byte(config))
}

// stageProxyContent copies content to the candidate file inside the
// proxy. It does not modify the active configuration or reload Nginx.
func (m *Manager) stageProxyContent(ctx context.Context, content []byte) error {
	// Docker's copy API requires a TAR archive.
	var archive bytes.Buffer
	writer := tar.NewWriter(&archive)

	header := &tar.Header{
		Name: proxyCandidateName,
		Mode: 0644,
		Size: int64(len(content)),
	}

	if err := writer.WriteHeader(header); err != nil {
		return fmt.Errorf("write TAR header: %w", err)
	}

	if _, err := writer.Write(content); err != nil {
		return fmt.Errorf("write TAR content: %w", err)
	}

	if err := writer.Close(); err != nil {
		return fmt.Errorf("close TAR archive: %w", err)
	}

	// Stage only. Do not overwrite the live Nginx config.
	_, err := m.client.CopyToContainer(
		ctx,
		atlasProxyContainer,
		client.CopyToContainerOptions{
			DestinationPath: "/tmp",
			Content:         bytes.NewReader(archive.Bytes()),
		},
	)
	if err != nil {
		return fmt.Errorf("stage proxy configuration: %w", err)
	}

	return nil
}

// ValidateStagedProxyConfig checks the candidate Nginx
// configuration without activating it.

// ValidateStagedProxyConfig checks the staged candidate
// without modifying the active Nginx configuration.
func (m *Manager) ValidateStagedProxyConfig(
	ctx context.Context,
) (string, error) {

	const command = `printf 'events {}\nhttp {\n include /etc/nginx/conf.d/default.conf;\n include /tmp/atlas-routes.conf.candidate;\n}\n' > /tmp/atlas-candidate-test.conf && nginx -t -c /tmp/atlas-candidate-test.conf`

	return m.execProxyCommand(ctx, command)
}

// execProxyCommand executes a shell command inside atlas-proxy.
// It captures output and verifies the actual process exit code.
//
// The hijacked output stream is not bound to ctx by the Docker client,
// so it is closed when ctx ends; the call then returns an error that
// wraps ctx.Err() (errors.Is works for context.DeadlineExceeded and
// context.Canceled). Closing the stream does NOT stop the process
// inside the container: a cancelled activation may still be running,
// including its rollback trap and an Nginx reload, after this returns.
func (m *Manager) execProxyCommand(
	ctx context.Context,
	command string,
) (string, error) {
	created, err := m.client.ExecCreate(
		ctx,
		atlasProxyContainer,
		client.ExecCreateOptions{
			Cmd:          []string{"sh", "-c", command},
			TTY:          true,
			AttachStdout: true,
			AttachStderr: true,
		},
	)
	if err != nil {
		return "", fmt.Errorf("create proxy command: %w", err)
	}

	attached, err := m.client.ExecAttach(
		ctx,
		created.ID,
		client.ExecAttachOptions{TTY: true},
	)
	if err != nil {
		return "", fmt.Errorf("attach proxy command: %w", err)
	}
	defer attached.Close()

	// Unblock the read below when ctx ends.
	stop := context.AfterFunc(ctx, attached.Close)
	defer stop()

	output, err := io.ReadAll(attached.Reader)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return "", fmt.Errorf("read proxy command output: %w", ctxErr)
		}
		return "", fmt.Errorf("read proxy command output: %w", err)
	}

	status, err := m.client.ExecInspect(
		ctx,
		created.ID,
		client.ExecInspectOptions{},
	)
	if err != nil {
		return "", fmt.Errorf("inspect proxy command: %w", err)
	}

	if status.Running {
		return "", fmt.Errorf("proxy command is still running")
	}

	if status.ExitCode != 0 {
		return string(output), fmt.Errorf(
			"proxy command failed (exit %d): %s",
			status.ExitCode,
			string(output),
		)
	}

	return string(output), nil
}

// ActivateStagedProxyConfig installs a staged Nginx
// configuration with best-effort rollback on failure.
func (m *Manager) ActivateStagedProxyConfig(
	ctx context.Context,
) (string, error) {

	// Validate the candidate before touching active files.
	if _, err := m.ValidateStagedProxyConfig(ctx); err != nil {
		return "", fmt.Errorf("proxy preflight validation: %w", err)
	}

	const command = `set -eu

 candidate=/tmp/atlas-routes.conf.candidate
 active=/etc/nginx/conf.d/atlas-routes.conf
 pending=/etc/nginx/conf.d/.atlas-routes.pending
 backup=/tmp/atlas-routes.conf.previous
 had_active=0

 # Ensure the staged candidate exists.
 test -f "$candidate"

 # Preserve the previous configuration.
 if [ -f "$active" ]; then
     cp "$active" "$backup"
     had_active=1
 fi

 # Restore the previous configuration if activation fails.
 rollback() {
     result=$?
     trap - EXIT

     if [ "$result" -ne 0 ]; then
         echo "Activation failed. Restoring previous routes." >&2

         if [ "$had_active" -eq 1 ]; then
             cp "$backup" "$pending" &&
                 mv -f "$pending" "$active" ||
                 echo "WARNING: configuration restore failed" >&2
         else
             rm -f "$active" ||
                 echo "WARNING: configuration cleanup failed" >&2
         fi

         nginx -t && nginx -s reload ||
             echo "WARNING: rollback reload failed" >&2
     fi

     rm -f "$pending"
     exit "$result"
 }

 trap 'rollback' EXIT

 # Write a non-included temporary file first.
 cp "$candidate" "$pending"


# Replace the managed configuration.
mv -f "$pending" "$active"

# Validate the complete live Nginx configuration.
nginx -t


 # Request a graceful reload.
 nginx -s reload

 echo "Proxy configuration installed; reload requested."
 `

	output, err := m.execProxyCommand(ctx, command)
	if err != nil {
		return output, fmt.Errorf("activate proxy configuration: %w", err)
	}

	return output, nil
}

// SyncProxyConfig regenerates and activates the proxy
// configuration from running Atlas applications.
func (m *Manager) SyncProxyConfig(
	ctx context.Context,
) (string, error) {

	// Step 1: Discover applications, generate routes,
	// and stage the candidate in the proxy container.
	if err := m.StageProxyConfig(ctx); err != nil {
		return "", fmt.Errorf(
			"stage proxy configuration: %w",
			err,
		)
	}

	// Step 2: ActivateStagedProxyConfig performs preflight
	// validation, backs up the previous configuration,
	// installs the candidate, and requests an Nginx reload.
	//
	// Its existing rollback handler protects against
	// failures during activation.
	output, err := m.ActivateStagedProxyConfig(ctx)
	if err != nil {
		return output, fmt.Errorf(
			"sync proxy configuration: %w",
			err,
		)
	}

	return output, nil
}
