//go:build !enterprise

package storage

import (
	"context"
	"fmt"
	"testing"
)

func contractTransaction(s Store) (memoryTransaction, error) {
	if sqlite, ok := s.(*SQLiteStore); ok {
		return sqlite.beginMemoryTransaction()
	}
	return s.(*PostgresStore).beginMemoryTransaction(MemoryBatch{})
}

// repurgeCodeIndex clears the one-time marker and runs the code-index purge
// again, as if a build without the indexer were opening this database for
// the first time.
func repurgeCodeIndex(t *testing.T, s Store) (int, error) {
	t.Helper()
	if sqlite, ok := s.(*SQLiteStore); ok {
		if _, err := sqlite.db.Exec("DELETE FROM meta WHERE key=?", codeIndexRetiredKey); err != nil {
			t.Fatal(err)
		}
		return sqlite.retireCodeIndex()
	}
	pg := s.(*PostgresStore)
	if _, err := pg.pool.Exec(context.Background(), "DELETE FROM meta WHERE key=$1", codeIndexRetiredKey); err != nil {
		t.Fatal(err)
	}
	return pg.retireCodeIndex()
}

func failDescendantWrite(t *testing.T, s Store, id string) {
	t.Helper()
	if sqlite, ok := s.(*SQLiteStore); ok {
		if _, err := sqlite.db.Exec(fmt.Sprintf(`CREATE TRIGGER fail_invalidation BEFORE UPDATE ON memories
			WHEN OLD.id='%s' BEGIN SELECT RAISE(ABORT,'invalidation failure'); END`, id)); err != nil {
			t.Fatal(err)
		}
		return
	}
	failPGDescendantWrite(t, s.(*PostgresStore), id)
}
