package storage

import (
	"log"
	"strconv"
)

// codeIndexRetiredKey marks a database as purged of the removed code
// indexer's memories. The value is the number deleted.
const codeIndexRetiredKey = "code_index_retired"

// purgeCodeIndex deletes the memories the code indexer wrote (types
// code_symbol / code_file) and records the count, once per database.
//
// The indexer was their only writer and LadyM no longer ships it — code
// structure comes from SCV — so the rows were derived data nothing could
// refresh. They go through deleteRoots, the same path as forgetting them one
// by one: edges and code_symbols projection rows cascade with their memories,
// and a memory that cited one as evidence is marked stale by the usual rule.
// code_refs and index_state are left alone in databases that have them.
//
// The marker is read under the writer lock, so processes opening one database
// at the same time purge at most once. candidates selects the rows to delete.
func purgeCodeIndex(tx memoryTransaction, candidates string, args ...any) (int, error) {
	m := tx.(migrationTransaction)
	var marked string
	if err := m.scan("SELECT COALESCE((SELECT value FROM meta WHERE key=?),'')", []any{codeIndexRetiredKey}, &marked); err != nil {
		return 0, err
	}
	if marked != "" {
		return 0, m.commit()
	}
	memories, err := tx.queryMemories(candidates, args...)
	if err != nil {
		return 0, err
	}
	if err := deleteRoots(tx, memories); err != nil {
		return 0, err
	}
	if err := m.exec("INSERT INTO meta(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value",
		codeIndexRetiredKey, strconv.Itoa(len(memories))); err != nil {
		return 0, err
	}
	return len(memories), m.commit()
}

// reportCodeIndexPurge says what the one-time purge removed. A database that
// never held code memories only gets the marker.
func reportCodeIndexPurge(n int) {
	if n > 0 {
		log.Printf("[ladym.storage] removed code-index memories: %d. LadyM no longer indexes code; code structure comes from SCV", n)
	}
}
