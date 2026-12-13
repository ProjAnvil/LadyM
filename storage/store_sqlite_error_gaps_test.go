//go:build !enterprise

package storage

// Remaining error branches of the SQLite store's construction and write
// paths: NewStore's WAL-enable failure and embedding-migration failure on a
// read-only database, SweepDanglingEdges on a closed connection, and the
// code-index purge's per-statement error branches (marker read, candidates
// query, row scan, memories delete) induced by dropping or shadowing the
// underlying tables behind the store's back — the same "break the schema"
// pattern as store_errors_test.go, applied per branch.

import (
	"strings"
	"testing"

	"github.com/ProjAnvil/LadyM/schema"
)

// TestNewStoreReadOnlyWALEnabledFails: a file: URI with mode=ro opens the
// database read-only, so the two connection-local PRAGMAs (busy_timeout,
// foreign_keys) succeed while journal_mode=WAL fails: SQLite cannot convert a
// read-only file to WAL. Covers the enableWAL error branch of NewStore.
func TestNewStoreReadOnlyWALEnabledFails(t *testing.T) {
	// The file: URI makes filepath.Dir a relative "file:…" path, so run in a
	// throwaway cwd: MkdirAll lands in the temp dir instead of the package.
	t.Chdir(t.TempDir())
	dbPath := t.TempDir() + "/ro.db"
	s, err := NewStore(dbPath, 8, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	_, err = NewStore("file:"+dbPath+"?mode=ro", 8, false, true)
	if err == nil {
		t.Fatal("NewStore(mode=ro, enableWAL) should fail at PRAGMA journal_mode = WAL")
	}
	if !strings.Contains(err.Error(), "readonly") {
		t.Errorf("err = %v, want the read-only-database failure", err)
	}
}

// TestNewStoreReadOnlyMigrationFails: a legacy database without the embedding
// column reopened read-only — the schema statements are no-ops and
// PRAGMA table_info runs fine, but the ALTER TABLE migration cannot write to
// the read-only file. Covers NewStore's embedding-migration error branch.
func TestNewStoreReadOnlyMigrationFails(t *testing.T) {
	t.Chdir(t.TempDir())
	dbPath := t.TempDir() + "/legacy.db"
	s, err := NewStore(dbPath, 8, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec("DROP TRIGGER memories_vector_update; DROP TRIGGER embedding_freeze_update; ALTER TABLE memories DROP COLUMN embedding"); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	_, err = NewStore("file:"+dbPath+"?mode=ro", 8, false, false)
	if err == nil {
		t.Fatal("NewStore(mode=ro) on a no-embedding db should fail at the ALTER migration")
	}
	if !strings.Contains(err.Error(), "readonly") {
		t.Errorf("err = %v, want the read-only-database failure", err)
	}
}

// TestSweepDanglingEdgesOnClosedDB: the DELETE fails on a closed connection
// and the error surfaces (covers SweepDanglingEdges' Exec error branch).
func TestSweepDanglingEdgesOnClosedDB(t *testing.T) {
	s := closedDBStore(t)
	if _, err := s.SweepDanglingEdges(); err == nil {
		t.Error("SweepDanglingEdges on closed DB: expected error")
	}
}

// ---- retireCodeIndex per-statement error branches ----

// TestRetireCodeIndexMarkerReadFails: without the meta table the marker
// lookup fails, and the purge reports it instead of assuming "not purged".
func TestRetireCodeIndexMarkerReadFails(t *testing.T) {
	s := openTestStore(t)
	if _, err := s.db.Exec("DROP TABLE meta"); err != nil {
		t.Fatal(err)
	}
	_, err := s.retireCodeIndex()
	if err == nil || !strings.Contains(err.Error(), "meta") {
		t.Fatalf("err = %v, want meta lookup failure", err)
	}
}

// TestRetireCodeIndexCandidatesQueryFails: the memories table is gone, so
// the candidate query fails.
func TestRetireCodeIndexCandidatesQueryFails(t *testing.T) {
	s := openTestStore(t)
	if _, err := s.db.Exec("DROP TABLE memories"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec("DELETE FROM meta WHERE key=?", codeIndexRetiredKey); err != nil {
		t.Fatal(err)
	}
	_, err := s.retireCodeIndex()
	if err == nil || !strings.Contains(err.Error(), "memories") {
		t.Fatalf("err = %v, want memories query failure", err)
	}
}

// TestRetireCodeIndexCandidatesScanFails: a view named memories whose id
// column is NULL makes the candidate query return a row whose id fails to
// scan into a string (the PRIMARY KEY column itself cannot be NULL, so the
// view simulates externally corrupted data).
func TestRetireCodeIndexCandidatesScanFails(t *testing.T) {
	s := openTestStore(t)
	if err := s.PutMemory(schema.NewMemory(schema.LayerSemantic, schema.TypeCodeSymbol), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec("ALTER TABLE memories RENAME TO memories_real"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`CREATE VIEW memories AS SELECT
		NULL AS id, layer, type, content, summary, tags, metadata, source, workspace,
		created_at, updated_at, last_access_at, access_count, activation, content_hash
		FROM memories_real`); err != nil {
		t.Fatal(err)
	}
	_, err := repurgeCodeIndex(t, s)
	if err == nil || !strings.Contains(err.Error(), "NULL") {
		t.Fatalf("err = %v, want a NULL-to-string scan failure", err)
	}
}

// TestRetireCodeIndexMemoriesDeleteFails rejects the delete and proves the
// marker is rolled back with it, so the next open retries and succeeds.
func TestRetireCodeIndexMemoriesDeleteFails(t *testing.T) {
	s := openTestStore(t)
	m := schema.NewMemory(schema.LayerSemantic, schema.TypeCodeSymbol)
	if err := s.PutMemory(m, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`CREATE TRIGGER fail_source_delete BEFORE DELETE ON memories
		BEGIN SELECT RAISE(ABORT,'memories delete failure'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := repurgeCodeIndex(t, s); err == nil || !strings.Contains(err.Error(), "memories delete failure") {
		t.Fatalf("err = %v, want memories delete failure", err)
	}
	if got, _ := s.GetMemory(m.ID); got == nil {
		t.Fatal("failed purge removed the memory")
	}
	if marked, _ := s.GetMeta(codeIndexRetiredKey); marked != "" {
		t.Fatalf("marker = %q after a failed purge, want unset", marked)
	}
	if _, err := s.db.Exec("DROP TRIGGER fail_source_delete"); err != nil {
		t.Fatal(err)
	}
	if n, err := s.retireCodeIndex(); err != nil || n != 1 {
		t.Fatalf("retry after failure deleted %d, %v; want 1", n, err)
	}
}
