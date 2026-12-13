//go:build !enterprise

package storage

import (
	"path/filepath"
	"testing"
)

func openTestStore(t *testing.T) *SQLiteStore {
	t.Helper()
	s, err := NewStore(filepath.Join(t.TempDir(), "test.db"), 8, false, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestBusyTimeoutPragma(t *testing.T) {
	// Contending writers from other processes must wait instead of failing
	// immediately with "database is locked".
	s := openTestStore(t)
	var ms int
	if err := s.db.QueryRow("PRAGMA busy_timeout").Scan(&ms); err != nil {
		t.Fatal(err)
	}
	if ms != 10000 {
		t.Errorf("busy_timeout = %d, want 10000", ms)
	}
}
