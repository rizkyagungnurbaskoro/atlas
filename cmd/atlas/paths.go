package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// atlasHome resolves the directory used to store
// Atlas runtime configuration.
//
// ATLAS_HOME takes precedence. Otherwise, the current
// working directory is used for development.
func atlasHome() (string, error) {
	home := strings.TrimSpace(os.Getenv("ATLAS_HOME"))

	if home == "" {
		var err error
		home, err = os.Getwd()
		if err != nil {
			return "", fmt.Errorf(
				"determine current directory: %w",
				err,
			)
		}
	}

	absolute, err := filepath.Abs(home)
	if err != nil {
		return "", fmt.Errorf(
			"resolve Atlas home directory: %w",
			err,
		)
	}

	return absolute, nil
}

// atlasNginxConfigPath returns the local Nginx
// default configuration path.
func atlasNginxConfigPath() (string, error) {
	home, err := atlasHome()
	if err != nil {
		return "", err
	}

	return filepath.Join(
		home,
		".atlas-local",
		"nginx",
		"default.conf",
	), nil
}
