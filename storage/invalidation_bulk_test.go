package storage

import (
	"slices"
	"testing"

	"github.com/ProjAnvil/LadyM/schema"
)

func TestBulkDeletePreservesAllDeletedSources(t *testing.T) {
	runStoreBackends(t, func(t *testing.T, s Store) {
		child := schema.NewMemory(schema.LayerSemantic, schema.TypeFact)
		suitePutMemory(t, s, child, nil)
		var ids []string
		for range 2 {
			source := schema.NewMemory(schema.LayerSemantic, schema.TypeCodeSymbol)
			source.Source = "shared.go"
			suitePutMemory(t, s, source, nil)
			ids = append(ids, source.ID)
			if err := s.PutEdge(schema.NewEdge(child.ID, "produced_from", source.ID)); err != nil {
				t.Fatal(err)
			}
		}
		if n, err := repurgeCodeIndex(t, s); err != nil || n != 2 {
			t.Fatalf("purge deleted %d, %v; want 2", n, err)
		}
		got, err := s.GetMemory(child.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, id := range ids {
			if !slices.Contains(legacySources(got), id) {
				t.Fatal("bulk deletion lost one of the shared source IDs")
			}
		}
	})
}
