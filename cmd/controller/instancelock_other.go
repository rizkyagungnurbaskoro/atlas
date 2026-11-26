//go:build !(linux || darwin)

package main

import (
	"log"
	"runtime"
)

// acquireInstanceLock is a no-op where flock(2) is not available. The
// controller is supported on Linux; other platforms only build.
func acquireInstanceLock(target lockTarget) (*instanceLock, error) {
	log.Printf("controller lock: not supported on %s; run only one controller", runtime.GOOS)
	return &instanceLock{path: target.path}, nil
}
