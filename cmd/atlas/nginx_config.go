package main

import (
	"fmt"
	"os"
	"path/filepath"
)

const defaultNginxConfig = `server {
    listen 80 default_server;
    server_name _;
    return 404;
}
`

// ensureNginxConfig creates the default Nginx configuration
// only when the file does not already exist.
func ensureNginxConfig() (string, error) {
	configPath, err := atlasNginxConfigPath()
	if err != nil {
		return "", err
	}

	configDir := filepath.Dir(configPath)

	if err := os.MkdirAll(configDir, 0755); err != nil {
		return "", fmt.Errorf(
			"create Nginx configuration directory: %w",
			err,
		)
	}

	file, err := os.OpenFile(
		configPath,
		os.O_WRONLY|os.O_CREATE|os.O_EXCL,
		0644,
	)

	if os.IsExist(err) {
		info, statErr := os.Stat(configPath)
		if statErr != nil {
			return "", fmt.Errorf(
				"inspect existing Nginx configuration: %w",
				statErr,
			)
		}

		if !info.Mode().IsRegular() {
			return "", fmt.Errorf(
				"Nginx configuration path is not a regular file: %s",
				configPath,
			)
		}

		return configPath, nil
	}

	if err != nil {
		return "", fmt.Errorf(
			"create Nginx configuration: %w",
			err,
		)
	}
	defer file.Close()

	// Defeat a restrictive umask: the hardened proxy has no
	// DAC_OVERRIDE and reads this bind-mounted file as "other". It
	// holds no secrets.
	if err := file.Chmod(0644); err != nil {
		return "", fmt.Errorf(
			"set Nginx configuration permissions: %w",
			err,
		)
	}

	if _, err := file.WriteString(defaultNginxConfig); err != nil {
		return "", fmt.Errorf(
			"write Nginx configuration: %w",
			err,
		)
	}

	return configPath, nil
}
