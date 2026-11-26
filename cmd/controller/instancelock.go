package main

import (
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// The controller holds an exclusive lock on a lock file for its whole
// lifetime so that a second controller on the same host (or, for ad-hoc
// runs, for the same user) refuses to start. See
// docs/adr/0011-single-controller-lock.md.
const (
	instanceLockFile    = "controller.lock"
	hostServiceLockPath = "/run/atlas/" + instanceLockFile
)

// errControllerRunning reports that another controller holds the lock.
var errControllerRunning = errors.New("another Atlas controller is running")

// instanceLock is a held controller lock. The file stays open for the
// process lifetime; the kernel drops the lock when the process exits for
// any reason, so a lock can never be stale.
type instanceLock struct {
	f    *os.File
	path string
}

// lockTarget is the resolved lock file and how it may be opened.
type lockTarget struct {
	path string
	// create allows O_CREAT. It is false for the service's lock file
	// found at hostServiceLockPath, so a manual run never creates a file
	// the service cannot open.
	create bool
	// mkdir creates the parent directory (0700) and requires it to be
	// private to the effective user.
	mkdir bool
}

// instanceLockPath resolves the lock file. The first applicable rule wins
// and errors at the chosen path are fatal; there is no silent fallback.
//
//  1. RUNTIME_DIRECTORY (systemd RuntimeDirectory=atlas): its first
//     ':'-separated element, which must be absolute.
//  2. hostServiceLockPath, if it exists as a regular file (the service is
//     running): opened without O_CREAT.
//  3. $XDG_RUNTIME_DIR/atlas/controller.lock, if XDG_RUNTIME_DIR is
//     absolute.
//  4. <tempDir>/atlas-<uid>/controller.lock.
func instanceLockPath(lookup func(string) (string, bool), lstat func(string) (fs.FileInfo, error), uid int, tempDir string) (lockTarget, error) {
	// RUNTIME_DIRECTORY is trusted without the private-directory checks:
	// systemd creates it with RuntimeDirectoryMode.
	if dir, _ := lookup("RUNTIME_DIRECTORY"); dir != "" {
		dir, _, _ = strings.Cut(dir, ":")
		if !filepath.IsAbs(dir) {
			return lockTarget{}, errors.New("invalid RUNTIME_DIRECTORY: must be an absolute path")
		}
		return lockTarget{path: filepath.Join(dir, instanceLockFile), create: true}, nil
	}

	if fi, err := lstat(hostServiceLockPath); err == nil && fi.Mode().IsRegular() {
		return lockTarget{path: hostServiceLockPath}, nil
	}

	if dir, _ := lookup("XDG_RUNTIME_DIR"); dir != "" && filepath.IsAbs(dir) {
		return lockTarget{path: filepath.Join(dir, "atlas", instanceLockFile), create: true, mkdir: true}, nil
	}

	dir := filepath.Join(tempDir, "atlas-"+strconv.Itoa(uid))
	return lockTarget{path: filepath.Join(dir, instanceLockFile), create: true, mkdir: true}, nil
}

// heldError builds the refusal for a lock held by another process. content
// is the start of the lock file; the pid is informational and omitted if
// it does not parse.
func heldError(path string, content []byte) error {
	pid := ""
	if n, err := strconv.Atoi(strings.TrimSpace(string(content))); err == nil && n > 0 {
		pid = fmt.Sprintf(" (pid %d according to the lock file)", n)
	}
	return fmt.Errorf("%w: lock %s is held%s; stop it before starting another controller", errControllerRunning, path, pid)
}

// Release closes the lock file, which releases the lock. It never removes
// the file: unlinking would let two processes lock different inodes.
func (l *instanceLock) Release() {
	if l == nil || l.f == nil {
		return
	}
	if err := l.f.Close(); err != nil {
		log.Printf("controller lock: close %s: %v", l.path, err)
	}
	l.f = nil
}
