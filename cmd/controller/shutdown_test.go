package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	atlasdocker "github.com/rizkyagungnurbaskoro/atlas/internal/docker"
)

// Shutdown tests serve on real loopback listeners (127.0.0.1:0) and use
// fake managers; none of them touches Docker.

// testWait bounds every wait in these tests.
const testWait = 5 * time.Second

// gracefulTimeouts never expire in a passing test.
var gracefulTimeouts = shutdownTimeouts{drain: testWait, handlerExit: testWait, syncerStop: testWait}

// forcedTimeouts make the drain expire almost at once.
var forcedTimeouts = shutdownTimeouts{drain: 100 * time.Millisecond, handlerExit: testWait, syncerStop: testWait}

// closeNotifyListener reports when the server closes its listener, which
// is the first step of Shutdown.
type closeNotifyListener struct {
	net.Listener
	once   sync.Once
	closed chan struct{}
}

func (l *closeNotifyListener) Close() error {
	err := l.Listener.Close()
	l.once.Do(func() { close(l.closed) })
	return err
}

// blockingManager blocks StopApp and the streaming deploy until release
// is closed or the request context ends. After a cancellation it runs a
// "cleanup" that waits for cleanup (if non-nil), like the manager's
// detached removal of a half-created container.
type blockingManager struct {
	AppManager

	started  chan struct{} // closed when the blocking call starts
	release  chan struct{} // closed by the test to let the call succeed
	cleanup  chan struct{} // if non-nil, cleanup after cancel waits for it
	canceled chan error    // receives ctx.Err() when the call is canceled
	returned chan struct{} // closed when the blocking call returns
}

var _ ProgressAppManager = (*blockingManager)(nil)

func newBlockingManager() *blockingManager {
	return &blockingManager{
		started:  make(chan struct{}),
		release:  make(chan struct{}),
		canceled: make(chan error, 1),
		returned: make(chan struct{}),
	}
}

func (m *blockingManager) block(ctx context.Context) error {
	defer close(m.returned)
	close(m.started)

	select {
	case <-m.release:
		return nil
	case <-ctx.Done():
		m.canceled <- ctx.Err()
		if m.cleanup != nil {
			<-m.cleanup
		}
		return ctx.Err()
	}
}

func (m *blockingManager) StopApp(ctx context.Context, id string) error {
	return m.block(ctx)
}

func (m *blockingManager) DeployFromSpecWithProgress(
	ctx context.Context,
	spec atlasdocker.DeploySpec,
	reporter atlasdocker.ProgressReporter,
) (string, error) {
	reporter(atlasdocker.DeployEvent{Type: "progress", Stage: "container", Message: "Container created"})
	if err := m.block(ctx); err != nil {
		return "", err
	}
	return "cid-" + spec.Name, nil
}

// reconcilingBlockingManager is a blockingManager whose proxy syncs are
// recorded by a fakeReconciler.
type reconcilingBlockingManager struct {
	*fakeReconciler
	blocking *blockingManager
}

func (m *reconcilingBlockingManager) StopApp(ctx context.Context, id string) error {
	return m.blocking.StopApp(ctx, id)
}

var _ ProxyReconciler = (*reconcilingBlockingManager)(nil)

// runningServer is a runServer call in progress.
type runningServer struct {
	url      string
	addr     string
	lnClosed <-chan struct{}
	syncer   *proxySyncer
	shutdown context.CancelFunc // simulates SIGTERM
	finished chan struct{}      // closed when runServer returns
	err      error              // runServer's result, set before finished closes
}

// startRunServer runs runServer for manager with a test syncer whose base
// context runServer cancels. configure, if non-nil, adjusts the syncer.
func startRunServer(t *testing.T, manager AppManager, timeouts shutdownTimeouts, configure func(*proxySyncer)) *runningServer {
	t.Helper()

	inner, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	ln := &closeNotifyListener{Listener: inner, closed: make(chan struct{})}

	syncCtx, stopSync := context.WithCancel(context.Background())
	syncer := newTestSyncer(manager)
	syncer.base = syncCtx
	syncer.interval = time.Hour
	if configure != nil {
		configure(syncer)
	}

	ctx, shutdown := context.WithCancel(context.Background())
	server := newServer(defaultListenAddr(), 0, manager, authDisabled(), syncer)
	// runServer's own wait for handlers is bounded, so a test that lets it
	// give up could leave a handler running, and logging, after the test
	// returns. Track handlers here too, so cleanup can wait for them.
	handlers := newHandlerTracker()
	server.Handler = handlers.wrap(server.Handler)

	rs := &runningServer{
		url:      "http://" + inner.Addr().String(),
		addr:     inner.Addr().String(),
		lnClosed: ln.closed,
		syncer:   syncer,
		shutdown: shutdown,
		finished: make(chan struct{}),
	}
	go func() {
		defer close(rs.finished)
		rs.err = runServer(ctx, ln, server, syncer, stopSync, timeouts)
	}()

	// Cleanups run in reverse order: a test that blocks a handler must
	// register its release after calling startRunServer, so the release
	// runs before this wait.
	t.Cleanup(func() {
		shutdown()
		select {
		case <-rs.finished:
		case <-time.After(2 * testWait):
			t.Errorf("runServer did not return during cleanup")
		}
		select {
		case <-handlers.idleChan():
		case <-time.After(2 * testWait):
			t.Errorf("request handlers still running during cleanup")
		}
	})

	return rs
}

// waitReturn waits for runServer to return and returns its error.
func (rs *runningServer) waitReturn(t *testing.T) error {
	t.Helper()
	select {
	case <-rs.finished:
		return rs.err
	case <-time.After(2 * testWait):
		t.Fatal("runServer did not return")
		return nil
	}
}

func waitClosed(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(testWait):
		t.Fatalf("timed out waiting for %s", what)
	}
}

type clientResult struct {
	status int
	body   string
	err    error
}

// sendAsync sends one request on its own connection and reads the whole
// response.
func sendAsync(t *testing.T, method, url, body string) <-chan clientResult {
	t.Helper()

	transport := &http.Transport{DisableKeepAlives: true}
	t.Cleanup(transport.CloseIdleConnections)
	client := &http.Client{Transport: transport, Timeout: 2 * testWait}

	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, url, reader)
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}

	results := make(chan clientResult, 1)
	go func() {
		resp, err := client.Do(req)
		if err != nil {
			results <- clientResult{err: err}
			return
		}
		defer resp.Body.Close()
		data, err := io.ReadAll(resp.Body)
		results <- clientResult{status: resp.StatusCode, body: string(data), err: err}
	}()
	return results
}

func receiveResult(t *testing.T, ch <-chan clientResult) clientResult {
	t.Helper()
	select {
	case res := <-ch:
		return res
	case <-time.After(2 * testWait):
		t.Fatal("client did not receive a response")
		return clientResult{}
	}
}

// assertRefused fails unless a new connection to addr is refused.
func assertRefused(t *testing.T, addr string) {
	t.Helper()
	conn, err := net.DialTimeout("tcp", addr, testWait)
	if err == nil {
		conn.Close()
		t.Fatalf("new connection to %s accepted during shutdown", addr)
	}
}

func TestRunServerDrainsInFlightRequest(t *testing.T) {
	m := newBlockingManager()
	rs := startRunServer(t, m, gracefulTimeouts, nil)

	result := sendAsync(t, http.MethodPost, rs.url+"/apps/demo/stop", "")
	waitClosed(t, m.started, "the stop request to reach the manager")

	rs.shutdown()
	waitClosed(t, rs.lnClosed, "the listener to close")

	close(m.release)

	res := receiveResult(t, result)
	if res.err != nil {
		t.Fatalf("in-flight request failed during drain: %v", res.err)
	}
	if res.status != http.StatusOK || !strings.Contains(res.body, `"status":"stopped"`) {
		t.Fatalf("in-flight response = %d %s, want 200 stopped", res.status, res.body)
	}

	if err := rs.waitReturn(t); err != nil {
		t.Fatalf("runServer = %v, want nil after a requested shutdown", err)
	}
	select {
	case err := <-m.canceled:
		t.Fatalf("drained request was canceled: %v", err)
	default:
	}
}

func TestRunServerRefusesNewConnectionsDuringDrain(t *testing.T) {
	m := newBlockingManager()
	rs := startRunServer(t, m, gracefulTimeouts, nil)

	// Before shutdown, the server accepts connections.
	if res := receiveResult(t, sendAsync(t, http.MethodGet, rs.url+"/health", "")); res.err != nil || res.status != http.StatusOK {
		t.Fatalf("health before shutdown = %d %v", res.status, res.err)
	}

	// Keep the drain running with a blocked request.
	result := sendAsync(t, http.MethodPost, rs.url+"/apps/demo/stop", "")
	waitClosed(t, m.started, "the stop request to reach the manager")

	rs.shutdown()
	waitClosed(t, rs.lnClosed, "the listener to close")

	assertRefused(t, rs.addr)

	close(m.release)
	if res := receiveResult(t, result); res.err != nil || res.status != http.StatusOK {
		t.Fatalf("in-flight response = %d %v, want 200", res.status, res.err)
	}
	if err := rs.waitReturn(t); err != nil {
		t.Fatalf("runServer = %v, want nil", err)
	}
	assertRefused(t, rs.addr)
}

func TestRunServerDrainTimeoutCancelsRequests(t *testing.T) {
	m := newBlockingManager()
	m.cleanup = make(chan struct{})
	rs := startRunServer(t, m, forcedTimeouts, nil)

	result := sendAsync(t, http.MethodPost, rs.url+"/apps/demo/stop", "")
	waitClosed(t, m.started, "the stop request to reach the manager")

	rs.shutdown() // m.release is never closed

	select {
	case err := <-m.canceled:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("manager saw %v, want context.Canceled from the forced close", err)
		}
	case <-time.After(testWait):
		t.Fatal("forced close did not cancel the in-flight request")
	}

	// runServer waits for the handler, which is still cleaning up.
	select {
	case <-rs.finished:
		t.Fatalf("runServer returned %v before the handler finished its cleanup", rs.err)
	case <-time.After(50 * time.Millisecond):
	}

	close(m.cleanup)
	if err := rs.waitReturn(t); err != nil {
		t.Fatalf("runServer = %v, want nil", err)
	}
	waitClosed(t, m.returned, "the manager call to return")

	if res := receiveResult(t, result); res.err == nil {
		t.Fatalf("client got %d %s, want the connection closed", res.status, res.body)
	}
}

func TestRunServerHandlerExitWaitIsBounded(t *testing.T) {
	m := newBlockingManager()
	m.cleanup = make(chan struct{}) // never released by the server
	rs := startRunServer(t, m, shutdownTimeouts{
		drain:       50 * time.Millisecond,
		handlerExit: 50 * time.Millisecond,
		syncerStop:  testWait,
	}, nil)
	// Registered after startRunServer so it runs first: the handler that
	// outlived runServer then returns, and startRunServer's cleanup waits
	// for it before the test ends.
	t.Cleanup(func() { close(m.cleanup) })

	result := sendAsync(t, http.MethodPost, rs.url+"/apps/demo/stop", "")
	waitClosed(t, m.started, "the stop request to reach the manager")

	rs.shutdown()
	if err := rs.waitReturn(t); err != nil {
		t.Fatalf("runServer = %v, want nil", err)
	}
	if res := receiveResult(t, result); res.err == nil {
		t.Fatalf("client got %d %s, want the connection closed", res.status, res.body)
	}
}

func TestRunServerForcedCloseCancelsStreamingDeploy(t *testing.T) {
	m := newBlockingManager()
	rs := startRunServer(t, m, forcedTimeouts, nil)

	ctx, cancel := context.WithTimeout(context.Background(), 2*testWait)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, rs.url+"/deploy/stream", strings.NewReader(securityValidSpec))
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/x-ndjson")

	transport := &http.Transport{DisableKeepAlives: true}
	defer transport.CloseIdleConnections()
	resp, err := (&http.Client{Transport: transport}).Do(req)
	if err != nil {
		t.Fatalf("deploy stream: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("deploy stream status = %d, want 200", resp.StatusCode)
	}

	waitClosed(t, m.started, "the deploy to reach the manager")

	reader := bufio.NewReader(resp.Body)
	var events []atlasdocker.DeployEvent
	readEvent := func() error {
		line, err := reader.ReadBytes('\n')
		if err != nil {
			return err
		}
		var event atlasdocker.DeployEvent
		if err := json.Unmarshal(line, &event); err != nil {
			t.Fatalf("decode event %q: %v", line, err)
		}
		events = append(events, event)
		return nil
	}
	for range 2 { // "Deployment accepted", "Container created"
		if err := readEvent(); err != nil {
			t.Fatalf("read progress event: %v", err)
		}
	}

	rs.shutdown()

	select {
	case err := <-m.canceled:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("manager saw %v, want context.Canceled", err)
		}
	case <-time.After(testWait):
		t.Fatal("forced close did not cancel the streaming deploy")
	}

	// The stream ends without a success event: the connection closes.
	var streamErr error
	for streamErr == nil {
		streamErr = readEvent()
	}
	for _, event := range events {
		if event.Type == "success" {
			t.Fatalf("stream reported success after a forced close: %+v", events)
		}
	}

	if err := rs.waitReturn(t); err != nil {
		t.Fatalf("runServer = %v, want nil", err)
	}
	waitClosed(t, m.returned, "the deploy to return")
}

func TestRunServerStopsSyncerAfterServer(t *testing.T) {
	m := &reconcilingBlockingManager{
		fakeReconciler: newFakeReconciler(),
		blocking:       newBlockingManager(),
	}
	// A long lock wait keeps the triggered sync from being deferred
	// behind the tail of the startup sync.
	rs := startRunServer(t, m, gracefulTimeouts, func(s *proxySyncer) { s.lockWait = testWait })
	waitStarted(t, m.fakeReconciler, 1) // startup sync

	result := sendAsync(t, http.MethodPost, rs.url+"/apps/demo/stop", "")
	waitClosed(t, m.blocking.started, "the stop request to reach the manager")

	rs.shutdown()
	waitClosed(t, rs.lnClosed, "the listener to close")
	close(m.blocking.release)

	// The lifecycle sync triggered during the drain still runs.
	waitStarted(t, m.fakeReconciler, 2)
	res := receiveResult(t, result)
	if res.err != nil || res.status != http.StatusOK || !strings.Contains(res.body, `"proxy_sync":"synced"`) {
		t.Fatalf("in-flight response = %d %q %v, want 200 with proxy_sync synced", res.status, res.body, res.err)
	}

	if err := rs.waitReturn(t); err != nil {
		t.Fatalf("runServer = %v, want nil", err)
	}

	if rs.syncer.base.Err() == nil {
		t.Fatal("syncer base context not canceled after runServer returned")
	}
	if got := rs.syncer.Trigger(context.Background(), "stop"); got != proxySyncDeferred {
		t.Errorf("Trigger after shutdown = %q, want %q", got, proxySyncDeferred)
	}
	if got := m.fakeReconciler.Calls(); got != 2 {
		t.Errorf("reconcile calls = %d, want 2 (startup and the drained stop)", got)
	}
}

// inFlightCalls reports how many ReconcileProxyConfig calls are running.
func (f *fakeReconciler) inFlightCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.inFlight
}

func TestRunServerWaitsForSyncer(t *testing.T) {
	never := make(chan struct{})
	t.Cleanup(func() { close(never) })

	// The startup sync blocks until its context is canceled, so Run
	// returns only after runServer cancels the syncer.
	f := newFakeReconciler(fakeStep{hold: never})
	rs := startRunServer(t, f, gracefulTimeouts, nil)
	waitStarted(t, f, 1)

	rs.shutdown()
	if err := rs.waitReturn(t); err != nil {
		t.Fatalf("runServer = %v, want nil", err)
	}
	if n := f.inFlightCalls(); n != 0 {
		t.Fatalf("runServer returned with %d proxy sync attempts still running", n)
	}
}

// stubbornReconciler ignores cancellation until released.
type stubbornReconciler struct {
	*recordingManager
	started chan struct{}
	release chan struct{}
}

func (r *stubbornReconciler) ReconcileProxyConfig(ctx context.Context) (atlasdocker.ProxyReconcileResult, error) {
	close(r.started)
	<-r.release
	return atlasdocker.ProxyReconcileResult{}, nil
}

func TestRunServerSyncerStopIsBounded(t *testing.T) {
	r := &stubbornReconciler{
		recordingManager: &recordingManager{},
		started:          make(chan struct{}),
		release:          make(chan struct{}),
	}
	t.Cleanup(func() { close(r.release) })

	rs := startRunServer(t, r, shutdownTimeouts{drain: testWait, handlerExit: testWait, syncerStop: 50 * time.Millisecond}, nil)
	waitClosed(t, r.started, "the startup sync to start")

	rs.shutdown()
	if err := rs.waitReturn(t); err != nil {
		t.Fatalf("runServer = %v, want nil", err)
	}
}

func TestRunServerServeErrorStopsSyncer(t *testing.T) {
	never := make(chan struct{})
	t.Cleanup(func() { close(never) })
	f := newFakeReconciler(fakeStep{hold: never})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	ln.Close() // Serve fails at once

	syncCtx, stopSync := context.WithCancel(context.Background())
	defer stopSync()
	syncer := newTestSyncer(f)
	syncer.base = syncCtx

	// ctx is never canceled: only the serve error ends runServer.
	done := make(chan error, 1)
	go func() {
		done <- runServer(context.Background(), ln, newServer(defaultListenAddr(), 0, f, authDisabled(), syncer), syncer, stopSync, gracefulTimeouts)
	}()

	select {
	case err := <-done:
		if err == nil || !errors.Is(err, net.ErrClosed) {
			t.Fatalf("runServer = %v, want a serve error wrapping net.ErrClosed", err)
		}
	case <-time.After(2 * testWait):
		t.Fatal("runServer did not return after a serve error")
	}

	if syncCtx.Err() == nil {
		t.Fatal("syncer base context not canceled after a serve error")
	}
	if n := f.inFlightCalls(); n != 0 {
		t.Fatalf("runServer returned with %d proxy sync attempts still running", n)
	}
}

func TestNewServerTimeouts(t *testing.T) {
	m := &recordingManager{}
	server := newServer(defaultListenAddr(), 0, m, authDisabled(), newProxySyncer(context.Background(), m))

	if server.Addr != "127.0.0.1:9000" {
		t.Errorf("Addr = %q, want loopback 127.0.0.1:9000", server.Addr)
	}
	if server.ReadHeaderTimeout != 5*time.Second {
		t.Errorf("ReadHeaderTimeout = %v, want 5s", server.ReadHeaderTimeout)
	}
	if server.ReadTimeout != 30*time.Second {
		t.Errorf("ReadTimeout = %v, want 30s", server.ReadTimeout)
	}
	if server.IdleTimeout != 120*time.Second {
		t.Errorf("IdleTimeout = %v, want 120s", server.IdleTimeout)
	}
	if server.WriteTimeout != 0 {
		t.Errorf("WriteTimeout = %v, want none: deploy streams run for minutes", server.WriteTimeout)
	}
}

func TestDefaultShutdownTimeouts(t *testing.T) {
	got := defaultShutdownTimeouts()
	if got.drain != 60*time.Second || got.handlerExit != 15*time.Second || got.syncerStop != 10*time.Second {
		t.Errorf("defaultShutdownTimeouts() = %+v, want drain 60s, handler exit 15s, syncer stop 10s", got)
	}
	// systemd's TimeoutStopSec is documented as at least 90s.
	if total := got.drain + got.handlerExit + got.syncerStop; total >= 90*time.Second {
		t.Errorf("shutdown budget %v must stay below the documented 90s stop timeout", total)
	}
}

// TestRunServerContextCanceledBeforeServe covers a signal that arrives
// before Serve starts: runServer must return nil promptly, release the
// listener and stop the syncer.
func TestRunServerContextCanceledBeforeServe(t *testing.T) {
	f := newFakeReconciler()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := ln.Addr().String()

	syncCtx, stopSync := context.WithCancel(context.Background())
	defer stopSync()
	syncer := newTestSyncer(f)
	syncer.base = syncCtx

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	done := make(chan error, 1)
	go func() {
		done <- runServer(ctx, ln, newServer(defaultListenAddr(), 0, f, authDisabled(), syncer), syncer, stopSync, gracefulTimeouts)
	}()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("runServer = %v, want nil for a signal before Serve", err)
		}
	case <-time.After(2 * testWait):
		t.Fatal("runServer did not return for a context canceled before Serve")
	}

	if syncCtx.Err() == nil {
		t.Fatal("syncer base context not canceled")
	}
	if conn, err := net.DialTimeout("tcp", addr, testWait); err == nil {
		conn.Close()
		t.Fatal("listener still accepting connections after runServer returned")
	}
}
