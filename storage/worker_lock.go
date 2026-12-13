package storage

import "errors"

// ErrWorkerLockHeld is returned by TryAcquireWorkerLock when another process
// already holds the System2 worker lock for this store's database. Callers
// treat it as "standby": skip the cycle, do not report a failure.
var ErrWorkerLockHeld = errors.New("a system2 worker cycle is already running")
