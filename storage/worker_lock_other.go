//go:build windows && !enterprise

package storage

import (
	"os"
	"sync"
)

// Windows has no flock(2); fall back to a process-local set of held locks.
// NOTE: cross-process exclusion (two ladym processes) is NOT provided on
// Windows — LadyM targets macOS/Linux. Contention within one process still
// fails fast with ErrWorkerLockHeld.
var (
	pathLocksMu sync.Mutex
	pathLocks   = map[string]bool{}
)

func acquireWorkerLock(dbPath string) (func(), error) {
	return acquirePathLock(workerLockPath(dbPath), ErrWorkerLockHeld)
}

// acquirePathLock records p in the process-local held set and still creates
// the lock file for name parity with the Unix path.
func acquirePathLock(p string, held error) (func(), error) {
	pathLocksMu.Lock()
	if pathLocks[p] {
		pathLocksMu.Unlock()
		return nil, held
	}
	pathLocks[p] = true
	pathLocksMu.Unlock()

	f, err := os.OpenFile(p, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		pathLocksMu.Lock()
		delete(pathLocks, p)
		pathLocksMu.Unlock()
		return nil, err
	}
	return func() {
		_ = f.Close()
		pathLocksMu.Lock()
		delete(pathLocks, p)
		pathLocksMu.Unlock()
	}, nil
}
