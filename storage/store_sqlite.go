//go:build !enterprise

package storage

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/ProjAnvil/LadyM/schema"
	_ "modernc.org/sqlite"
)

const schemaSQL = `
CREATE TABLE IF NOT EXISTS memories (
    id              TEXT PRIMARY KEY,
    layer           TEXT NOT NULL,
    type            TEXT NOT NULL,
    content         TEXT NOT NULL,
    summary         TEXT NOT NULL DEFAULT '',
    tags            TEXT NOT NULL DEFAULT '[]',
    metadata        TEXT NOT NULL DEFAULT '{}',
    source          TEXT NOT NULL DEFAULT '',
    workspace       TEXT NOT NULL DEFAULT 'default',
    created_at      REAL NOT NULL,
    updated_at      REAL NOT NULL,
    last_access_at  REAL NOT NULL,
    access_count    INTEGER NOT NULL DEFAULT 0,
    activation      REAL NOT NULL DEFAULT 0.0,
    content_hash    TEXT NOT NULL DEFAULT '',
    embedding       BLOB
);
CREATE INDEX IF NOT EXISTS idx_mem_layer_ws ON memories(layer, workspace);
CREATE INDEX IF NOT EXISTS idx_mem_type_ws ON memories(type, workspace);
CREATE INDEX IF NOT EXISTS idx_mem_ws ON memories(workspace);
CREATE INDEX IF NOT EXISTS idx_mem_source ON memories(source);
CREATE INDEX IF NOT EXISTS idx_mem_hash ON memories(content_hash);

CREATE TABLE IF NOT EXISTS edges (
    id          TEXT PRIMARY KEY,
    src_id      TEXT NOT NULL,
    relation    TEXT NOT NULL,
    dst_id      TEXT NOT NULL,
    weight      REAL NOT NULL DEFAULT 1.0,
    valid_from  REAL NOT NULL,
    valid_to    REAL,
    metadata    TEXT NOT NULL DEFAULT '{}',
    FOREIGN KEY (src_id) REFERENCES memories(id) ON DELETE CASCADE,
    FOREIGN KEY (dst_id) REFERENCES memories(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_edge_src ON edges(src_id);
CREATE INDEX IF NOT EXISTS idx_edge_dst ON edges(dst_id);

CREATE TABLE IF NOT EXISTS meta (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS users (
    username      TEXT PRIMARY KEY,
    password_hash TEXT NOT NULL DEFAULT '',
    workspace     TEXT NOT NULL DEFAULT '',
    admin         INTEGER NOT NULL DEFAULT 0,
    created_at    REAL NOT NULL
);
`

func encodeVec(vec []float32) []byte {
	buf := make([]byte, len(vec)*4)
	for i, v := range vec {
		binary.LittleEndian.PutUint32(buf[i*4:], math.Float32bits(v))
	}
	return buf
}

func decodeVec(b []byte) []float32 {
	n := len(b) / 4
	out := make([]float32, n)
	for i := range out {
		out[i] = math.Float32frombits(binary.LittleEndian.Uint32(b[i*4:]))
	}
	return out
}

// SQLiteStore is the single persistence layer for LadyM. It owns the SQLite
// connection and the (in-memory) vector index.
//
// The vector index is warm-loaded lazily: it is either cold (nothing read from
// the database yet) or hot (it covers every stored embedding). Writes may land
// at any time in either state. The first search warms it; later vector
// generations rebuild it from a consistent snapshot. The hook pays NewStore once per tool
// call, so an eager O(n) warm is an O(n) tax on every event.
type SQLiteStore struct {
	*embeddingMigrations
	DBPath string
	Dim    int
	db     *contextDB
	*sqliteIndexState
}

type sqliteIndexState struct {
	vectorIndex VectorIndex
	usingVec    bool

	indexMu          sync.RWMutex
	indexWarm        bool
	indexGeneration  int64
	indexRebuilds    uint64
	indexRefreshHook func()
}

var _ Store = (*SQLiteStore)(nil)

// busyTimeoutMS makes contending writers wait (up to 10s) instead of failing
// immediately with "database is locked" when multiple processes share one db.
const busyTimeoutMS = 10000

// NewStore opens (or creates) a SQLite store at dbPath.
//
// NOTE: the Python port used the sqlite-vec loadable extension for persistent
// ANN search. The Go port always uses the pure-Go InMemoryVectorIndex (the
// sqlite-vec C extension has no Go binding); embeddings are still persisted as
// BLOBs and warmed into the index on reopen, so behaviour is identical. The
// preferSQLiteVec flag is accepted for config parity but has no effect.
func NewStore(dbPath string, dim int, preferSQLiteVec bool, enableWAL bool) (*SQLiteStore, error) {
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", sqliteContextDSN(dbPath))
	if err != nil {
		return nil, err
	}
	// A single connection keeps PRAGMA state (foreign_keys, WAL) stable and
	// avoids SQLITE_BUSY on concurrent writes within one engine. A separate
	// Engine (worker) opens its own connection; WAL lets the two coexist.
	db.SetMaxOpenConns(1)
	// Set unconditionally (not only in WAL mode): any cross-process writer
	// contention should block briefly rather than error out.
	if _, err := db.Exec(fmt.Sprintf("PRAGMA busy_timeout = %d", busyTimeoutMS)); err != nil {
		db.Close()
		return nil, err
	}
	if _, err := db.Exec("PRAGMA foreign_keys = ON"); err != nil {
		db.Close()
		return nil, err
	}
	if enableWAL {
		if _, err := db.Exec("PRAGMA journal_mode = WAL"); err != nil {
			db.Close()
			return nil, err
		}
	}
	if _, err := db.Exec(schemaSQL); err != nil {
		db.Close()
		return nil, err
	}
	// migrate: add embedding column to pre-existing DBs (idempotent)
	cols, _ := db.Query("PRAGMA table_info(memories)")
	hasEmbedding := false
	if cols != nil {
		for cols.Next() {
			var cid int
			var name, ctype string
			var notnull, pk int
			var dflt sql.NullString
			if err := cols.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err == nil && name == "embedding" {
				hasEmbedding = true
			}
		}
		cols.Close()
	}
	if !hasEmbedding {
		if _, err := db.Exec("ALTER TABLE memories ADD COLUMN embedding BLOB"); err != nil {
			db.Close()
			return nil, err
		}
	}
	if _, err := db.Exec(vectorGenerationSQL); err != nil {
		db.Close()
		return nil, err
	}
	if err := installLegacyEvidenceIndex(db); err != nil {
		db.Close()
		return nil, err
	}
	if err := installSQLiteMigration(db); err != nil {
		db.Close()
		return nil, err
	}

	s := &SQLiteStore{DBPath: dbPath, Dim: dim, db: &contextDB{DB: db}, sqliteIndexState: &sqliteIndexState{vectorIndex: NewInMemoryVectorIndex(dim)}}
	s.embeddingMigrations = &embeddingMigrations{begin: s.beginMigration}
	n, err := s.retireCodeIndex()
	if err != nil {
		db.Close()
		return nil, err
	}
	reportCodeIndexPurge(n)
	return s, nil
}

// retireCodeIndex purges the removed code indexer's memories the first time
// this database is opened without the indexer. The vector index is still
// cold here, so the next search warms it from the rows that survived the
// purge.
func (s *SQLiteStore) retireCodeIndex() (int, error) {
	done, err := s.GetMeta(codeIndexRetiredKey)
	if err != nil || done != "" {
		return 0, err
	}
	tx, err := s.beginMemoryTransaction()
	if err != nil {
		return 0, err
	}
	defer tx.rollback()
	return purgeCodeIndex(tx, "SELECT "+memoryReadCols+" FROM memories WHERE type IN (?,?) ORDER BY id",
		string(schema.TypeCodeSymbol), string(schema.TypeCodeFile))
}

// UsingSQLiteVec always returns false (see NewStore).
func (s *SQLiteStore) UsingSQLiteVec() bool { return s.usingVec }

// ensureIndex refreshes under the same cache lock used by search and writes.
func (s *SQLiteStore) ensureIndex() error {
	s.indexMu.Lock()
	defer s.indexMu.Unlock()
	return s.warmIndexFromBlobs()
}

// warmIndexFromBlobs samples generation and embeddings in one read snapshot.
// A failed refresh leaves the cached generation unchanged so the next read retries.
func (s *SQLiteStore) warmIndexFromBlobs() error {
	tx, err := s.db.BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var generation int64
	if err := tx.QueryRow("SELECT generation FROM memory_vector_generation WHERE id=1").Scan(&generation); err != nil {
		return err
	}
	if err := s.refreshIndex(tx, generation); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *SQLiteStore) refreshIndex(tx *contextSQLTx, generation int64) error {
	if s.indexWarm && s.indexGeneration == generation {
		return nil
	}
	rows, err := tx.Query("SELECT id, embedding FROM memories WHERE embedding IS NOT NULL")
	if err != nil {
		return err
	}
	defer rows.Close()
	dim := s.Dim
	var stored string
	if err := tx.QueryRow("SELECT COALESCE((SELECT value FROM meta WHERE key='embedding_dim'),'')").Scan(&stored); err != nil {
		return err
	}
	if stored != "" {
		if _, err := fmt.Sscan(stored, &dim); err != nil {
			return err
		}
	}
	index := NewInMemoryVectorIndex(dim)
	for rows.Next() {
		var id string
		var blob []byte
		if err := rows.Scan(&id, &blob); err != nil {
			return err
		}
		if len(blob)%4 != 0 {
			return fmt.Errorf("invalid embedding blob for %s", id)
		}
		vec := decodeVec(blob)
		if len(vec) == dim {
			if err := index.Upsert(id, vec); err != nil {
				return err
			}
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	s.vectorIndex = index
	s.indexGeneration = generation
	s.indexWarm = true
	s.indexRebuilds++
	return nil
}

// Close commits and closes the underlying connection.
func (s *SQLiteStore) Close() error {
	return s.db.Close()
}

// RebuildVectorIndex resets the index at a new dim (used on dim change). The
// index goes cold again: the next VectorSearch reloads at the new dim.
func (s *SQLiteStore) RebuildVectorIndex(newDim int) {
	s.indexMu.Lock()
	s.Dim = newDim
	s.vectorIndex = NewInMemoryVectorIndex(newDim)
	s.indexWarm = false
	s.indexMu.Unlock()
}

// VectorSearch runs a cosine top-k search over the in-memory vector index,
// warming it from the database on first use.
func (s *SQLiteStore) VectorSearch(queryVec []float32, topK int) []SearchHit {
	hits, err := s.SearchMemories(queryVec, topK, MemoryFilter{})
	if err != nil {
		log.Printf("storage VectorSearch: %v", err)
	}
	return hits
}

// workerLockPath names the System2 worker lock file <db>.worker.lock.
func workerLockPath(dbPath string) string { return dbPath + ".worker.lock" }

// TryAcquireWorkerLock takes the cross-process System2 worker-cycle lock on
// <db>.worker.lock and returns the release function. Contention fails fast
// with ErrWorkerLockHeld — callers skip the cycle instead of queueing.
func (s *SQLiteStore) TryAcquireWorkerLock() (func(), error) {
	return acquireWorkerLock(s.DBPath)
}

// ---- memory CRUD ----

func (s *SQLiteStore) PutMemory(mem *schema.Memory, vector []float32) error {
	batch := MemoryBatch{Writes: []MemoryWrite{{Memory: mem, Vector: vector}}}
	dim, err := s.embeddingDimension()
	if err != nil {
		return err
	}
	if err := validateBatch(batch, dim); err != nil {
		return err
	}
	tx, err := s.beginMemoryTransaction()
	if err != nil {
		return err
	}
	if err := applyMemoryBatch(tx, batch, false); err != nil {
		return err
	}
	return s.updateLocalVector(mem.ID, vector)
}

func (s *SQLiteStore) scanMemory(row interface{ Scan(...any) error }) (*schema.Memory, error) {
	var (
		id, layer, typ, content, summary, tagsJSON, metaJSON, source, workspace string
		createdAt, updatedAt, lastAccessAt, activation                          float64
		accessCount                                                             int
		contentHash                                                             string
		embedding                                                               []byte
	)
	if err := row.Scan(&id, &layer, &typ, &content, &summary, &tagsJSON, &metaJSON, &source,
		&workspace, &createdAt, &updatedAt, &lastAccessAt, &accessCount, &activation,
		&contentHash, &embedding); err != nil {
		return nil, err
	}
	var tags []string
	var meta map[string]any
	_ = json.Unmarshal([]byte(tagsJSON), &tags)
	_ = json.Unmarshal([]byte(metaJSON), &meta)
	if tags == nil {
		tags = []string{}
	}
	if meta == nil {
		meta = map[string]any{}
	}
	return &schema.Memory{
		ID: id, Layer: schema.Layer(layer), Type: schema.MemoryType(typ),
		Content: content, Summary: summary, Tags: tags, Metadata: meta, Source: source,
		Workspace: workspace, CreatedAt: createdAt, UpdatedAt: updatedAt,
		LastAccessAt: lastAccessAt, AccessCount: accessCount, Activation: activation,
		ContentHash: contentHash,
	}, nil
}

const memoryCols = "id, layer, type, content, summary, tags, metadata, source, workspace, created_at, updated_at, last_access_at, access_count, activation, content_hash, embedding"

// GetMemory returns the memory with the given id, or nil.
func (s *SQLiteStore) GetMemory(id string) (*schema.Memory, error) {
	rows, err := s.db.Query("SELECT "+memoryCols+" FROM memories WHERE id = ?", id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	if !rows.Next() {
		return nil, nil
	}
	return s.scanMemory(rows)
}

// DeleteMemory deletes a memory and its vector entry.
func (s *SQLiteStore) DeleteMemory(id string) error {
	_, _, err := s.DeleteMemorySafely(id, 0)
	return err
}

// UpdateMemoryContent patches content/summary/tags/updated_at in place. A nil
// vector leaves the embedding column and content_hash alone (unlike the
// PutMemory upsert, which would NULL them); a non-nil vector rewrites the
// embedding, recomputes content_hash and re-indexes the vector. A missing id
// is a no-op.
func (s *SQLiteStore) UpdateMemoryContent(id, content, summary string, tags []string, vector []float32, now float64) error {
	if vector != nil {
		dim, err := s.embeddingDimension()
		if err != nil {
			return err
		}
		if err := validateVector(vector, dim); err != nil {
			return err
		}
	}
	now = cmp.Or(now, schema.Now())
	tx, err := s.beginMemoryTransaction()
	if err != nil {
		return err
	}
	if err := updateMemoryContent(tx, id, content, summary, tags, vector, now); err != nil {
		return err
	}
	if vector != nil {
		s.indexMu.Lock()
		s.indexWarm = false
		s.indexMu.Unlock()
	}
	return nil
}

func (s *SQLiteStore) InvalidateDependants(id string) (int, error) {
	tx, err := s.beginMemoryTransaction()
	if err != nil {
		return 0, err
	}
	return invalidateRoot(tx, id)
}

// TouchMemories bumps access_count / last_access_at for every listed id in a
// single UPDATE (recall's access bookkeeping used to issue one UPDATE per id).
// An empty slice is a no-op.
func (s *SQLiteStore) TouchMemories(ids []string, now float64) error {
	if len(ids) == 0 {
		return nil
	}
	q := "UPDATE memories SET last_access_at = ?, access_count = access_count + 1 WHERE id IN (" +
		strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",") + ")"
	args := make([]any, 0, len(ids)+1)
	args = append(args, now)
	for _, id := range ids {
		args = append(args, id)
	}
	_, err := s.db.Exec(q, args...)
	return err
}

// Ping checks storage connectivity (health probe).
func (s *SQLiteStore) Ping() error {
	var one int
	return s.db.QueryRow("SELECT 1").Scan(&one)
}

// IterMemories returns memories matching the optional filters.
func (s *SQLiteStore) IterMemories(workspace, layer, typ string) ([]*schema.Memory, error) {
	q := "SELECT " + memoryCols + " FROM memories WHERE 1=1"
	var args []any
	if workspace != "" {
		q += " AND workspace = ?"
		args = append(args, workspace)
	}
	if layer != "" {
		q += " AND layer = ?"
		args = append(args, layer)
	}
	if typ != "" {
		q += " AND type = ?"
		args = append(args, typ)
	}
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*schema.Memory
	for rows.Next() {
		m, err := s.scanMemory(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// FindByHash returns the memory with the given content hash (optionally
// scoped to workspace), or nil.
func (s *SQLiteStore) FindByHash(contentHash, workspace string) (*schema.Memory, error) {
	q := "SELECT " + memoryCols + " FROM memories WHERE content_hash = ?"
	var args []any = []any{contentHash}
	if workspace != "" {
		q += " AND workspace = ?"
		args = append(args, workspace)
	}
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	if !rows.Next() {
		return nil, nil
	}
	return s.scanMemory(rows)
}

// EpisodicContentsSince returns the content strings of episodic events in
// workspace created at or after since (used by the attention gate's
// recent-duplicate scan; pushes the time-window cut into SQL).
func (s *SQLiteStore) EpisodicContentsSince(workspace string, since float64) ([]string, error) {
	rows, err := s.db.Query(
		"SELECT content FROM memories WHERE workspace = ? AND layer = ? AND created_at >= ?",
		workspace, string(schema.LayerEpisodic), since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// Count returns a "layer/type" → count map (optionally scoped to workspace).
func (s *SQLiteStore) Count(workspace string) (map[string]int, error) {
	q := "SELECT layer, type, COUNT(*) FROM memories"
	var args []any
	if workspace != "" {
		q += " WHERE workspace = ?"
		args = append(args, workspace)
	}
	q += " GROUP BY layer, type"
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var layer, typ string
		var n int
		if err := rows.Scan(&layer, &typ, &n); err != nil {
			return nil, err
		}
		out[fmt.Sprintf("%s/%s", layer, typ)] = n
	}
	return out, rows.Err()
}

// ---- edge CRUD ----

// PutEdge inserts or updates an edge.
func (s *SQLiteStore) PutEdge(e *schema.Edge) error {
	return s.ApplyMemoryBatch(MemoryBatch{Edges: []*schema.Edge{e}})
}

func (s *SQLiteStore) scanEdge(row interface{ Scan(...any) error }) (*schema.Edge, error) {
	var (
		id, srcID, relation, dstID string
		weight, validFrom          float64
		validTo                    sql.NullFloat64
		metaJSON                   string
	)
	if err := row.Scan(&id, &srcID, &relation, &dstID, &weight, &validFrom, &validTo, &metaJSON); err != nil {
		return nil, err
	}
	var meta map[string]any
	_ = json.Unmarshal([]byte(metaJSON), &meta)
	if meta == nil {
		meta = map[string]any{}
	}
	var vt *float64
	if validTo.Valid {
		vt = &validTo.Float64
	}
	return &schema.Edge{
		ID: id, SrcID: srcID, Relation: relation, DstID: dstID,
		Weight: weight, ValidFrom: validFrom, ValidTo: vt, Metadata: meta,
	}, nil
}

const edgeCols = "id, src_id, relation, dst_id, weight, valid_from, valid_to, metadata"

// Neighbors returns valid (valid_to IS NULL) edges touching memID.
func (s *SQLiteStore) Neighbors(memID, relation string) ([]*schema.Edge, error) {
	q := "SELECT " + edgeCols + " FROM edges WHERE (src_id = ? OR dst_id = ?)"
	args := []any{memID, memID}
	if relation != "" {
		q += " AND relation = ?"
		args = append(args, relation)
	}
	q += " AND valid_to IS NULL"
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*schema.Edge
	for rows.Next() {
		e, err := s.scanEdge(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// CountEdges returns the number of edges.
func (s *SQLiteStore) CountEdges() (int, error) {
	var n int
	err := s.db.QueryRow("SELECT COUNT(*) FROM edges").Scan(&n)
	return n, err
}

// NeighborCounts returns {memory_id: neighbour_count} for spreading activation.
func (s *SQLiteStore) NeighborCounts() (map[string]int, error) {
	rows, err := s.db.Query(
		"SELECT src_id AS id FROM edges e WHERE e.valid_to IS NULL " +
			"AND EXISTS (SELECT 1 FROM memories m WHERE m.id = e.src_id) " +
			"AND EXISTS (SELECT 1 FROM memories m WHERE m.id = e.dst_id) UNION ALL " +
			"SELECT dst_id AS id FROM edges e WHERE e.valid_to IS NULL " +
			"AND EXISTS (SELECT 1 FROM memories m WHERE m.id = e.src_id) " +
			"AND EXISTS (SELECT 1 FROM memories m WHERE m.id = e.dst_id)")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	counts := map[string]int{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		counts[id]++
	}
	return counts, rows.Err()
}

// InvalidateEdge marks an edge no longer current (sets valid_to).
func (s *SQLiteStore) InvalidateEdge(edgeID string, t float64) error {
	_, err := s.db.Exec("UPDATE edges SET valid_to = ? WHERE id = ?", t, edgeID)
	return err
}

// SweepDanglingEdges deletes valid edges whose endpoint memories no longer
// exist (legacy pre-FK databases keep them around) and returns the count.
// Edges are not part of the vector index, so no index maintenance is needed.
func (s *SQLiteStore) SweepDanglingEdges() (int, error) {
	res, err := s.db.Exec(
		`DELETE FROM edges WHERE valid_to IS NULL
		 AND (src_id NOT IN (SELECT id FROM memories)
		  OR dst_id NOT IN (SELECT id FROM memories))`)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	return int(n), err
}

// Workspaces lists distinct workspaces.
func (s *SQLiteStore) Workspaces() ([]string, error) {
	rows, err := s.db.Query("SELECT DISTINCT workspace FROM memories ORDER BY workspace")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var w string
		if err := rows.Scan(&w); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// GetMeta returns the value for a meta key, or "".
func (s *SQLiteStore) GetMeta(key string) (string, error) {
	var v string
	err := s.db.QueryRow("SELECT value FROM meta WHERE key = ?", key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

// SetMeta upserts a meta key/value.
func (s *SQLiteStore) SetMeta(key, value string) error {
	_, err := s.db.Exec(
		"INSERT INTO meta (key, value) VALUES (?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value",
		key, value)
	return err
}

// ---- users (HTTP data-plane Basic auth accounts) ----

// PutUser inserts or updates a user (upsert by username).
func (s *SQLiteStore) PutUser(u *schema.User) error {
	_, err := s.db.Exec(
		`INSERT INTO users (username, password_hash, workspace, admin, created_at)
		 VALUES (?,?,?,?,?)
		 ON CONFLICT(username) DO UPDATE SET
		   password_hash=excluded.password_hash, workspace=excluded.workspace,
		   admin=excluded.admin, created_at=excluded.created_at`,
		u.Username, u.PasswordHash, u.Workspace, u.Admin, u.CreatedAt)
	return err
}

// GetUser returns the user with the given username, or nil.
func (s *SQLiteStore) GetUser(username string) (*schema.User, error) {
	rows, err := s.db.Query(
		"SELECT username, password_hash, workspace, admin, created_at FROM users WHERE username = ?", username)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	if !rows.Next() {
		return nil, nil
	}
	var u schema.User
	if err := rows.Scan(&u.Username, &u.PasswordHash, &u.Workspace, &u.Admin, &u.CreatedAt); err != nil {
		return nil, err
	}
	return &u, nil
}

// DeleteUser deletes a user; a missing username is a no-op.
func (s *SQLiteStore) DeleteUser(username string) error {
	_, err := s.db.Exec("DELETE FROM users WHERE username = ?", username)
	return err
}

// ListUsers returns all users sorted by username.
func (s *SQLiteStore) ListUsers() ([]*schema.User, error) {
	rows, err := s.db.Query(
		"SELECT username, password_hash, workspace, admin, created_at FROM users ORDER BY username")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*schema.User
	for rows.Next() {
		var u schema.User
		if err := rows.Scan(&u.Username, &u.PasswordHash, &u.Workspace, &u.Admin, &u.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, &u)
	}
	return out, rows.Err()
}
