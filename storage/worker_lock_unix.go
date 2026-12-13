//go:build !windows && !enterprise

package storage

import (
	"os"

	"golang.org/x/sys/unix"
)

// acquireWorkerLock takes a non-blocking exclusive flock on <db>.worker.lock.
func acquireWorkerLock(dbPath string) (func(), error) {
	return flockPath(workerLockPath(dbPath), ErrWorkerLockHeld)
}

// flockPath takes a non-blocking exclusive flock on p. The lock is per open
// file description and is released automatically on process exit (including
// crashes), so it cannot deadlock across processes. Contention fails fast
// with the given held sentinel — callers do not queue.
func flockPath(p string, held error) (func(), error) {
	f, err := os.OpenFile(p, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		_ = f.Close()
		return nil, held
	}
	// Closing the fd drops the flock; no explicit LOCK_UN needed.
	return func() { _ = f.Close() }, nil
}
