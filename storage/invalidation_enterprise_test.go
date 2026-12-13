//go:build enterprise

package storage

import (
	"context"
	"testing"
)

func contractTransaction(s Store) (memoryTransaction, error) {
	return s.(*PostgresStore).beginMemoryTransaction(MemoryBatch{})
}

// repurgeCodeIndex clears the one-time marker and runs the code-index purge
// again, as if a build without the indexer were opening this database for
// the first time.
func repurgeCodeIndex(t *testing.T, s Store) (int, error) {
	t.Helper()
	pg := s.(*PostgresStore)
	if _, err := pg.pool.Exec(context.Background(), "DELETE FROM meta WHERE key=$1", codeIndexRetiredKey); err != nil {
		t.Fatal(err)
	}
	return pg.retireCodeIndex()
}

func failDescendantWrite(t *testing.T, s Store, id string) {
	t.Helper()
	failPGDescendantWrite(t, s.(*PostgresStore), id)
}
