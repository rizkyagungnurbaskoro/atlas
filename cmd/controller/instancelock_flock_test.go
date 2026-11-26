//go:build linux || darwin

package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/rizkyagungnurbaskoro/atlas/internal/apiauth"
	"github.com/rizkyagungnurbaskoro/atlas/internal/appaddr"
	"github.com/rizkyagungnurbaskoro/atlas/internal/controladdr"
)

// testLockTarget is a creatable lock file in a fresh private directory.
func testLockTarget(t *testing.T) lockTarget {
	t.Helper()
	return lockTarget{path: filepath.Join(t.TempDir(), "atlas", instanceLockFile), create: true, mkdir: true}
}

func mustAcquire(t *testing.T, target lockTarget) *instanceLock {
	t.Helper()
	lock, err := acquireInstanceLock(target)
	if err != nil {
		t.Fatalf("acquireInstanceLock(%s) = %v", target.path, err)
	}
	t.Cleanup(lock.Release)
	return lock
}

func TestInstanceLockSecondAcquireRefused(t *testing.T) {
	target := testLockTarget(t)
	mustAcquire(t, target)

	second, err := acquireInstanceLock(target)
	if err == nil {
		second.Release()
		t.Fatal("second acquireInstanceLock succeeded, want refusal")
	}
	if !errors.Is(err, errControllerRunning) {
		t.Errorf("error = %v, want errControllerRunning", err)
	}
	want := fmt.Sprintf("another Atlas controller is running: lock %s is held (pid %d according to the lock file); stop it before starting another controller", target.path, os.Getpid())
	if err.Error() != want {
		t.Errorf("error = %q, want %q", err, want)
	}
}

func TestInstanceLockReleaseAllowsReacquire(t *testing.T) {
	target := testLockTarget(t)
	first, err := acquireInstanceLock(target)
	if err != nil {
		t.Fatal(err)
	}
	first.Release()
	first.Release() // idempotent

	mustAcquire(t, target)
	if _, err := os.Stat(target.path); err != nil {
		t.Errorf("lock file after release: %v, want it kept", err)
	}
}

func TestInstanceLockStaleFileIsNotLocked(t *testing.T) {
	target := testLockTarget(t)
	if err := os.MkdirAll(filepath.Dir(target.path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target.path, []byte("99999999 left over from a crashed controller\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	mustAcquire(t, target)
	got, err := os.ReadFile(target.path)
	if err != nil {
		t.Fatal(err)
	}
	if want := strconv.Itoa(os.Getpid()) + "\n"; string(got) != want {
		t.Errorf("lock file content = %q, want %q", got, want)
	}
}

// fakeOwnerInfo reports a different owner than the real file.
type fakeOwnerInfo struct {
	fs.FileInfo
	uid uint32
}

func (fi fakeOwnerInfo) Sys() any {
	st := *fi.FileInfo.Sys().(*syscall.Stat_t)
	st.Uid = fi.uid
	return &st
}

func TestInstanceLockRejectsInsecureDir(t *testing.T) {
	euid := os.Geteuid()

	t.Run("group and other access", func(t *testing.T) {
		target := testLockTarget(t)
		dir := filepath.Dir(target.path)
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		_, err := acquireInstanceLock(target)
		want := fmt.Sprintf("controller lock directory %s is not private (want a directory owned by uid %d with no group or other access)", dir, euid)
		if err == nil || err.Error() != want {
			t.Fatalf("acquireInstanceLock() = %v, want %q", err, want)
		}
		if _, err := os.Lstat(target.path); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("lock file created in an insecure directory (lstat err %v)", err)
		}
	})

	t.Run("owned by another uid", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.Chmod(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		lstat := func(name string) (fs.FileInfo, error) {
			fi, err := os.Lstat(name)
			if err != nil {
				return nil, err
			}
			return fakeOwnerInfo{FileInfo: fi, uid: uint32(euid + 1)}, nil
		}
		if err := checkPrivateDir(dir, lstat, euid); err == nil || !strings.Contains(err.Error(), "is not private") {
			t.Fatalf("checkPrivateDir(other owner) = %v, want not private", err)
		}
		if err := checkPrivateDir(dir, os.Lstat, euid); err != nil {
			t.Fatalf("checkPrivateDir(own 0700 dir) = %v, want nil", err)
		}
	})
}

func TestInstanceLockRejectsSymlink(t *testing.T) {
	t.Run("lock file", func(t *testing.T) {
		target := testLockTarget(t)
		dir := filepath.Dir(target.path)
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		victim := filepath.Join(t.TempDir(), "victim")
		if err := os.WriteFile(victim, []byte("keep"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(victim, target.path); err != nil {
			t.Fatal(err)
		}
		if lock, err := acquireInstanceLock(target); err == nil {
			lock.Release()
			t.Fatal("acquireInstanceLock through a symlink succeeded, want error")
		}
		if got, _ := os.ReadFile(victim); string(got) != "keep" {
			t.Errorf("symlink target content = %q, want it untouched", got)
		}
	})

	t.Run("lock directory", func(t *testing.T) {
		realDir := t.TempDir()
		if err := os.Chmod(realDir, 0o700); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(t.TempDir(), "atlas")
		if err := os.Symlink(realDir, link); err != nil {
			t.Fatal(err)
		}
		target := lockTarget{path: filepath.Join(link, instanceLockFile), create: true, mkdir: true}
		_, err := acquireInstanceLock(target)
		if err == nil || !strings.Contains(err.Error(), "is not private") {
			t.Fatalf("acquireInstanceLock(symlinked dir) = %v, want not private", err)
		}
	})
}

func TestInstanceLockPermissions(t *testing.T) {
	for _, mask := range []int{0, 0o077} {
		t.Run(fmt.Sprintf("umask %04o", mask), func(t *testing.T) {
			old := syscall.Umask(mask)
			defer syscall.Umask(old)

			target := testLockTarget(t)
			mustAcquire(t, target)

			fi, err := os.Stat(target.path)
			if err != nil {
				t.Fatal(err)
			}
			if got := fi.Mode().Perm(); got != 0o600 {
				t.Errorf("lock file mode = %04o, want 0600", got)
			}
			di, err := os.Stat(filepath.Dir(target.path))
			if err != nil {
				t.Fatal(err)
			}
			if got := di.Mode().Perm(); got != 0o700 {
				t.Errorf("lock directory mode = %04o, want 0700", got)
			}
		})
	}
}

func TestInstanceLockServiceFileNotCreated(t *testing.T) {
	path := filepath.Join(t.TempDir(), instanceLockFile)
	_, err := acquireInstanceLock(lockTarget{path: path})
	if err == nil {
		t.Fatal("acquireInstanceLock without create on a missing file succeeded")
	}
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("lock file created without create (lstat err %v)", err)
	}
}

func TestInstanceLockServiceFilePermissionDenied(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root bypasses file permissions")
	}
	path := filepath.Join(t.TempDir(), instanceLockFile)
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	_, err := acquireInstanceLock(lockTarget{path: path})
	want := "cannot open controller lock " + path + ": permission denied; it belongs to the Atlas service user; run the controller as that user, or as root after systemctl stop atlas-controller; other users cannot run a controller on this host until reboot while the service's lock file exists"
	if err == nil || err.Error() != want {
		t.Fatalf("acquireInstanceLock() = %v, want %q", err, want)
	}
}

// TestRunRefusesSecondControllerBeforeDocker checks that run refuses to
// start while another controller holds the lock, before it creates a
// Docker client or listens. The listen address is occupied as a backstop
// so that run cannot serve if the lock check ever passed.
func TestRunRefusesSecondControllerBeforeDocker(t *testing.T) {
	if _, err := os.Lstat(hostServiceLockPath); err == nil {
		t.Skipf("%s exists on this host; it would take precedence", hostServiceLockPath)
	}
	t.Setenv("RUNTIME_DIRECTORY", "")
	os.Unsetenv("RUNTIME_DIRECTORY")
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	t.Setenv(envAuthMode, "")
	os.Unsetenv(envAuthMode)
	t.Setenv(apiauth.EnvToken, randomTestToken(t))
	t.Setenv(appaddr.EnvBaseDomain, "")
	os.Unsetenv(appaddr.EnvBaseDomain)
	t.Setenv("DOCKER_HOST", "unix:///nonexistent/atlas-test.sock")

	backstop, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer backstop.Close()
	t.Setenv(controladdr.EnvAddr, backstop.Addr().String())

	target, err := instanceLockPath(os.LookupEnv, os.Lstat, os.Geteuid(), os.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	mustAcquire(t, target)

	logs := captureLog(t)
	err = run()
	if !errors.Is(err, errControllerRunning) {
		t.Fatalf("run() = %v, want errControllerRunning", err)
	}
	if !strings.Contains(err.Error(), target.path) {
		t.Errorf("run() = %q, want the lock path %s", err, target.path)
	}
	for _, unwanted := range []string{"listening", "controller lock: holding", "Docker"} {
		if strings.Contains(logs.String(), unwanted) {
			t.Errorf("log contains %q, want refusal before it:\n%s", unwanted, logs.String())
		}
	}
}

const (
	envLockHelper     = "ATLAS_TEST_LOCK_HELPER"
	envLockHelperMode = "ATLAS_TEST_LOCK_HELPER_MODE"
)

// TestInstanceLockHelper is not a test: it is the child process of the
// subprocess tests. It acquires the lock at $ATLAS_TEST_LOCK_HELPER,
// prints "locked" and waits on stdin. In "crash" mode it exits with status
// 2 after one line of input without releasing; otherwise it blocks until
// stdin closes, so it never outlives its parent.
func TestInstanceLockHelper(t *testing.T) {
	path := os.Getenv(envLockHelper)
	if path == "" {
		t.Skip("helper process for the subprocess lock tests")
	}
	if _, err := acquireInstanceLock(lockTarget{path: path, create: true}); err != nil {
		fmt.Println("error:", err)
		os.Exit(3)
	}
	fmt.Println("locked")

	in := bufio.NewReader(os.Stdin)
	if os.Getenv(envLockHelperMode) == "crash" {
		in.ReadString('\n')
		os.Exit(2)
	}
	io.Copy(io.Discard, in)
	os.Exit(0)
}

type lockHelper struct {
	cmd   *exec.Cmd
	stdin io.WriteCloser
}

// startLockHelper starts the helper and waits until it holds the lock.
func startLockHelper(t *testing.T, path, mode string) *lockHelper {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)

	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestInstanceLockHelper$", "-test.count=1")
	cmd.Env = append(os.Environ(), envLockHelper+"="+path, envLockHelperMode+"="+mode)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	h := &lockHelper{cmd: cmd, stdin: stdin}
	t.Cleanup(func() {
		stdin.Close()
		if cmd.ProcessState == nil {
			cmd.Process.Kill()
			cmd.Wait()
		}
	})

	line, err := bufio.NewReader(stdout).ReadString('\n')
	if strings.TrimSpace(line) != "locked" {
		t.Fatalf("helper output = %q (err %v), want locked", line, err)
	}
	// Keep draining so the helper never blocks on a full pipe.
	go io.Copy(io.Discard, stdout)
	return h
}

// assertHeldByHelper checks that the lock is refused and names the
// helper's pid.
func assertHeldByHelper(t *testing.T, target lockTarget, h *lockHelper) {
	t.Helper()
	lock, err := acquireInstanceLock(target)
	if err == nil {
		lock.Release()
		t.Fatal("acquireInstanceLock while the helper holds it succeeded")
	}
	if !errors.Is(err, errControllerRunning) {
		t.Fatalf("error = %v, want errControllerRunning", err)
	}
	if want := fmt.Sprintf("(pid %d according", h.cmd.Process.Pid); !strings.Contains(err.Error(), want) {
		t.Errorf("error = %q, want it to contain %q", err, want)
	}
}

func TestInstanceLockReleasedOnSIGKILL(t *testing.T) {
	target := testLockTarget(t)
	if err := os.MkdirAll(filepath.Dir(target.path), 0o700); err != nil {
		t.Fatal(err)
	}
	h := startLockHelper(t, target.path, "block")
	assertHeldByHelper(t, target, h)

	if err := h.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	h.cmd.Wait()

	mustAcquire(t, target)
}

func TestInstanceLockReleasedOnCrash(t *testing.T) {
	target := testLockTarget(t)
	if err := os.MkdirAll(filepath.Dir(target.path), 0o700); err != nil {
		t.Fatal(err)
	}
	h := startLockHelper(t, target.path, "crash")
	assertHeldByHelper(t, target, h)

	if _, err := io.WriteString(h.stdin, "exit\n"); err != nil {
		t.Fatal(err)
	}
	err := h.cmd.Wait()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 2 {
		t.Fatalf("helper exit = %v, want status 2", err)
	}

	mustAcquire(t, target)
}
