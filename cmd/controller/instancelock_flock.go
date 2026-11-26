//go:build linux || darwin

package main

import (
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
)

// acquireInstanceLock opens target and takes an exclusive, non-blocking
// flock(2) on it. flock locks belong to the open file description, so two
// opens conflict even within one process, and the lock is released only
// when the last descriptor closes or the process exits. fcntl locks are
// not used: they never conflict within a process and are dropped when any
// descriptor of the file is closed.
func acquireInstanceLock(target lockTarget) (*instanceLock, error) {
	if target.mkdir {
		dir := filepath.Dir(target.path)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, fmt.Errorf("create controller lock directory: %w", err)
		}
		if err := checkPrivateDir(dir, os.Lstat, os.Geteuid()); err != nil {
			return nil, err
		}
	}

	flags := os.O_RDWR | syscall.O_CLOEXEC | syscall.O_NOFOLLOW
	if target.create {
		flags |= os.O_CREATE
	}
	f, err := os.OpenFile(target.path, flags, 0o600)
	if err != nil {
		// Without create the target is the service's lock file (rule 2),
		// which may exist whether or not the service is running.
		if !target.create && errors.Is(err, fs.ErrPermission) {
			return nil, fmt.Errorf("cannot open controller lock %s: permission denied; it belongs to the Atlas service user; run the controller as that user, or as root after systemctl stop atlas-controller; other users cannot run a controller on this host until reboot while the service's lock file exists", target.path)
		}
		return nil, fmt.Errorf("open controller lock: %w", err)
	}

	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, fmt.Errorf("stat controller lock %s: %w", target.path, err)
	}
	if !fi.Mode().IsRegular() {
		f.Close()
		return nil, fmt.Errorf("controller lock %s is not a regular file", target.path)
	}

	if err := flock(f); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) {
			buf := make([]byte, 32)
			n, _ := f.ReadAt(buf, 0) // best effort; io.EOF is expected
			f.Close()
			return nil, heldError(target.path, buf[:n])
		}
		f.Close()
		return nil, fmt.Errorf("lock controller lock %s: %w", target.path, err)
	}

	// The pid is informational only: the lock, not the content, decides.
	if err := writePID(f); err != nil {
		log.Printf("controller lock: write pid to %s: %v", target.path, err)
	}

	return &instanceLock{f: f, path: target.path}, nil
}

// flock takes an exclusive non-blocking lock, retrying on EINTR.
func flock(f *os.File) error {
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if !errors.Is(err, syscall.EINTR) {
			return err
		}
	}
}

func writePID(f *os.File) error {
	if err := f.Truncate(0); err != nil {
		return err
	}
	_, err := f.WriteAt([]byte(strconv.Itoa(os.Getpid())+"\n"), 0)
	return err
}

// checkPrivateDir requires dir to be a real directory (not a symlink)
// owned by euid with no group or other access, so no other user can
// replace or pre-lock the lock file.
func checkPrivateDir(dir string, lstat func(string) (fs.FileInfo, error), euid int) error {
	notPrivate := fmt.Errorf("controller lock directory %s is not private (want a directory owned by uid %d with no group or other access)", dir, euid)
	fi, err := lstat(dir)
	if err != nil {
		return fmt.Errorf("controller lock directory: %w", err)
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !fi.IsDir() || !ok || int(st.Uid) != euid || fi.Mode().Perm()&0o077 != 0 {
		return notPrivate
	}
	return nil
}
