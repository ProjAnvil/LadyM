//go:build !enterprise

package storage

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestTryAcquireWorkerLockBadPath(t *testing.T) {
	s := &SQLiteStore{DBPath: filepath.Join(t.TempDir(), "no", "such", "dir", "db.sqlite")}
	release, err := s.TryAcquireWorkerLock()
	if err == nil {
		release()
		t.Fatal("expected error opening lock file in missing directory")
	}
	if errors.Is(err, ErrWorkerLockHeld) {
		t.Errorf("err = %v, want a plain open error, not ErrWorkerLockHeld", err)
	}
}

// Two stores on one database exclude each other exactly like two worker
// replicas would: the second acquire fails fast with ErrWorkerLockHeld while
// the first holds the lock, and succeeds after release.
func TestTryAcquireWorkerLockConflict(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "test.db")
	s1, err := NewStore(dbPath, 8, false, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s1.Close() })
	s2, err := NewStore(dbPath, 8, false, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s2.Close() })

	release, err := s1.TryAcquireWorkerLock()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s2.TryAcquireWorkerLock(); !errors.Is(err, ErrWorkerLockHeld) {
		t.Errorf("second store acquire err = %v, want ErrWorkerLockHeld", err)
	}
	if _, statErr := os.Stat(dbPath + ".worker.lock"); statErr != nil {
		t.Errorf("lock file %q missing: %v", dbPath+".worker.lock", statErr)
	}

	release()
	release2, err := s2.TryAcquireWorkerLock()
	if err != nil {
		t.Fatalf("acquire after release: %v", err)
	}
	release2()
}
