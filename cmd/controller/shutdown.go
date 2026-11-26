package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"sync"
	"time"
)

// Shutdown budget. The worst case is the sum, about 85s; an init system
// must allow longer before it kills the process (see ADR-0005).
const (
	// shutdownDrainTimeout bounds the graceful drain: the listener is
	// closed and in-flight requests may finish.
	shutdownDrainTimeout = 60 * time.Second

	// handlerExitTimeout bounds the wait for handlers to return after the
	// drain timed out and every connection was closed. Canceled deploys
	// run their detached cleanup in this window.
	handlerExitTimeout = 15 * time.Second

	// syncerStopTimeout bounds the wait for the background proxy syncer
	// to return after its base context is canceled.
	syncerStopTimeout = 10 * time.Second
)

// errControllerShutdown is the cancellation cause of a redeploy that the
// controller's shutdown canceled before it committed.
var errControllerShutdown = errors.New("controller shutting down")

// shutdownTimeouts bounds each shutdown phase. Tests shrink them.
type shutdownTimeouts struct {
	drain       time.Duration
	handlerExit time.Duration
	syncerStop  time.Duration
}

func defaultShutdownTimeouts() shutdownTimeouts {
	return shutdownTimeouts{
		drain:       shutdownDrainTimeout,
		handlerExit: handlerExitTimeout,
		syncerStop:  syncerStopTimeout,
	}
}

// runServer runs syncer in the background and serves server on ln until
// ctx is done or serving fails. It then shuts down in this order:
//
//  1. stop accepting connections and drain in-flight requests for up to
//     timeouts.drain (Shutdown runs the hook newServer registers, which
//     cancels redeploys that have not committed, so they roll back now);
//  2. if the drain times out, close every connection, which cancels the
//     remaining request contexts, and wait up to timeouts.handlerExit for
//     their handlers (and any detached cleanup they run) to return;
//  3. cancel the syncer with stopSync, which must cancel the syncer's base
//     context, and wait up to timeouts.syncerStop for it to return.
//
// The syncer is stopped last so proxy syncs triggered by requests that
// finish during the drain still run. runServer returns nil after a
// shutdown requested through ctx, or the serve error otherwise. It never
// closes the Docker manager; the caller does that after it returns.
func runServer(
	ctx context.Context,
	ln net.Listener,
	server *http.Server,
	syncer *proxySyncer,
	stopSync context.CancelFunc,
	timeouts shutdownTimeouts,
) error {
	// Track handlers so a forced close can still wait for them: Close
	// does not wait, and the process exits once runServer returns.
	handlers := newHandlerTracker()
	server.Handler = handlers.wrap(server.Handler)

	syncDone := make(chan struct{})
	go func() {
		defer close(syncDone)
		syncer.Run(syncer.base)
	}()

	serveErr := make(chan error, 1)
	go func() {
		serveErr <- server.Serve(ln)
	}()

	var err error
	select {
	case <-ctx.Done():
		log.Printf("shutting down: draining in-flight requests for up to %s", timeouts.drain)
		drainServer(server, handlers, timeouts)
		// Serve returns ErrServerClosed as soon as Shutdown starts. Keep
		// any other error: it may have raced with the signal.
		if e := <-serveErr; e != nil && !errors.Is(e, http.ErrServerClosed) {
			err = fmt.Errorf("serve: %w", e)
		}

	case e := <-serveErr:
		err = fmt.Errorf("serve: %w", e)
		log.Printf("shutting down: %v", err)
		if closeErr := server.Close(); closeErr != nil {
			log.Printf("close server: %v", closeErr)
		}
		handlers.wait(timeouts.handlerExit)
	}

	// Stopping the syncer also cancels attempts started by Trigger from a
	// handler that outlived the forced close, so wait for those handlers
	// too, within the same bound.
	stopSync()
	stopDeadline := time.After(timeouts.syncerStop)
	select {
	case <-syncDone:
	case <-stopDeadline:
		log.Printf("proxy syncer did not stop within %s", timeouts.syncerStop)
	}
	select {
	case <-handlers.idleChan():
	case <-stopDeadline:
		log.Printf("request handlers still running after the proxy syncer stopped")
	}

	log.Printf("HTTP server stopped")
	return err
}

// drainServer shuts server down gracefully, and forcibly once the drain
// timeout passes.
func drainServer(server *http.Server, handlers *handlerTracker, timeouts shutdownTimeouts) {
	drainCtx, cancel := context.WithTimeout(context.Background(), timeouts.drain)
	defer cancel()

	err := server.Shutdown(drainCtx)
	if err == nil {
		return
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		log.Printf("graceful shutdown: %v", err)
	} else {
		log.Printf("drain timed out after %s: closing remaining connections", timeouts.drain)
	}

	// Closing the connections cancels the remaining request contexts, so
	// in-flight deploys abort and clean up on their own contexts.
	if err := server.Close(); err != nil {
		log.Printf("close server: %v", err)
	}
	handlers.wait(timeouts.handlerExit)
}

// handlerTracker counts running handlers. Unlike sync.WaitGroup it
// allows a handler to start while another goroutine waits.
type handlerTracker struct {
	mu     sync.Mutex
	active int
	idle   chan struct{} // closed while active == 0
}

func newHandlerTracker() *handlerTracker {
	idle := make(chan struct{})
	close(idle)
	return &handlerTracker{idle: idle}
}

// wrap counts every request served by next.
func (t *handlerTracker) wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.start()
		defer t.finish()
		next.ServeHTTP(w, r)
	})
}

func (t *handlerTracker) start() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.active == 0 {
		t.idle = make(chan struct{})
	}
	t.active++
}

func (t *handlerTracker) finish() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.active--
	if t.active == 0 {
		close(t.idle)
	}
}

// wait waits up to timeout for every running handler to return.
// idleChan returns a channel that is closed when no handler is running.
func (t *handlerTracker) idleChan() <-chan struct{} {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.idle
}

func (t *handlerTracker) wait(timeout time.Duration) {
	t.mu.Lock()
	idle := t.idle
	t.mu.Unlock()

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case <-idle:
	case <-timer.C:
		log.Printf("in-flight requests did not finish within %s after the connections closed", timeout)
	}
}
