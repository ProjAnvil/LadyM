package storage

// Postgres error branch with no SQLite twin: SweepDanglingEdges on a closed
// pool. The code-index purge's error branches run on both backends from the
// shared suite (TestSuiteRetireCodeIndexFailureLeavesMarkerUnset). Pattern
// mirrors store_postgres_scan_errors_test.go: run only when LADYM_TEST_PG_DSN
// is set.

import "testing"

// TestPostgresSweepDanglingEdgesOnClosedPool: the DELETE fails on a closed
// pool and the error surfaces (covers SweepDanglingEdges' Exec error branch).
func TestPostgresSweepDanglingEdgesOnClosedPool(t *testing.T) {
	s := newPGStoreOrSkip(t, suiteDim)
	s.Close()
	if _, err := s.SweepDanglingEdges(); err == nil {
		t.Error("SweepDanglingEdges on closed pool: expected error")
	}
}
