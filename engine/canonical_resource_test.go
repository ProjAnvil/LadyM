//go:build !enterprise

package engine

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/ProjAnvil/LadyM/operations"
	"github.com/ProjAnvil/LadyM/schema"
	"github.com/ProjAnvil/LadyM/storage"
)

type canonicalEmbedding struct{ storage.EmbeddingProvider }

func (e canonicalEmbedding) Embed(string) ([]float32, error) {
	v := make([]float32, e.Dim())
	v[0] = 1
	return v, nil
}

func TestCanonicalResourceNoFuzzyMergeRecall(t *testing.T) {
	eng := newTestEngine(t)
	eng.Provider = canonicalEmbedding{eng.Provider}
	sc := eng.Scope("canonical")
	ids := map[string]string{}
	for _, name := range []string{"a/main.go", "b/main.go", "A/main.go", "main.go", " main.go", "main.go "} {
		ep, err := sc.RecordOperation(OperationEvent{Agent: "codex", Action: "read",
			Resources: []string{name}, Metadata: map[string]any{"resource_identity": "path"}})
		if err != nil {
			t.Fatal(err)
		}
		ids[name] = ep.ID
	}
	for name, id := range ids {
		t.Run(name, func(t *testing.T) {
			got, err := sc.RecallOperations(OperationsQuery{Resource: name})
			if err != nil || got.Fallback || got.Resource == nil || got.Resource.Content != name ||
				len(got.Items) != 1 || got.Items[0].Memory.ID != id {
				t.Fatalf("exact path recall %q: %+v %v", name, got, err)
			}
			res, err := sc.resolveResourceForRead(name)
			if err != nil || res == nil || res.Content != name {
				t.Fatalf("exact structural lookup %q: %+v %v", name, res, err)
			}
		})
	}
	// Even poisoned aliases and identical vectors must not resolve an unknown path.
	res, err := sc.resolveResourceForRead("a/main.go")
	if err != nil {
		t.Fatal(err)
	}
	res.Metadata["aliases"] = []string{"unknown/main.go"}
	vec, _ := eng.Provider.Embed(res.Content)
	if err := eng.Store.PutMemory(res, vec); err != nil {
		t.Fatal(err)
	}
	if got, err := sc.resolveResourceForRead("unknown/main.go"); err != nil || got != nil {
		t.Fatalf("unknown path must not fuzzy/alias resolve: %+v %v", got, err)
	}
	for _, name := range []string{" main.go ", "main.go  ", "  main.go"} {
		t.Run(name, func(t *testing.T) {
			if got, err := sc.resolveResourceForRead(name); err != nil || got != nil {
				t.Fatalf("unknown spaced path %q must not resolve to another path: %+v %v", name, got, err)
			}
			got, err := sc.RecallOperations(OperationsQuery{Resource: name})
			if err != nil || got.Resource != nil || !got.Fallback {
				t.Fatalf("unknown spaced path %q must use marked fallback: %+v %v", name, got, err)
			}
		})
	}
}

// LadyM no longer indexes code, so "memory about code" is an operation
// recorded against an SCV node key with path identity, found again by that
// exact key. SCV puts the parameter list in a key, which makes a changed
// signature a different entity: it must fall back, never resolve to the old
// one by similarity.
func TestRecallOperationsResolvesSCVNodeKeys(t *testing.T) {
	eng := newTestEngine(t)
	sc := eng.Scope("scv")
	const (
		method           = `fn:engine.Engine#Recall(query string, topK int, workspace string)`
		changedSignature = `fn:engine.Engine#Recall(query string, topK int)`
		function         = `fn:operations#InferQueryTypes(query string)`
	)
	record := func(key string, path bool) *schema.Memory {
		t.Helper()
		meta := map[string]any{}
		if path {
			meta["resource_identity"] = "path"
		}
		ep, err := sc.RecordOperation(OperationEvent{Agent: "codex", Action: "refactor",
			Observation: "narrowed the signature", Outcome: "success", Resources: []string{key}, Metadata: meta})
		if err != nil {
			t.Fatal(err)
		}
		return ep
	}
	first := record(method, true)
	second := record(method, true)
	fn := record(function, true)
	record("ladym.db", false)

	for key, want := range map[string][]*schema.Memory{method: {first, second}, function: {fn}} {
		got, err := sc.RecallOperations(OperationsQuery{Resource: key})
		if err != nil || got.Fallback || got.Resource == nil || got.Resource.Type != schema.TypeResource ||
			got.Resource.MetaString("resource_identity") != "path" || got.Resource.Content != key {
			t.Fatalf("recall by SCV key %q: %+v %v", key, got, err)
		}
		if len(got.Items) != len(want) {
			t.Fatalf("recall by SCV key %q: %d items, want %d", key, len(got.Items), len(want))
		}
		for _, it := range got.Items {
			if !slices.ContainsFunc(want, func(m *schema.Memory) bool { return m.ID == it.Memory.ID }) {
				t.Errorf("recall by SCV key %q returned an operation of another entity: %s", key, it.Memory.ID)
			}
		}
	}

	for _, key := range []string{changedSignature, strings.ToUpper(method)} {
		got, err := sc.RecallOperations(OperationsQuery{Resource: key})
		if err != nil || !got.Fallback || got.Resource != nil {
			t.Errorf("unknown SCV key %q must fall back, got %+v %v", key, got, err)
		}
	}
}

func TestCanonicalRecallPreservesLegacyWhitespace(t *testing.T) {
	eng := newTestEngine(t)
	sc := eng.Scope("legacy-whitespace")
	ep, err := sc.RecordOperation(OperationEvent{Agent: "codex", Action: "read", Resources: []string{"database"}})
	if err != nil {
		t.Fatal(err)
	}

	eng.Provider = &scopeErrEmbedder{EmbeddingProvider: eng.Provider}
	got, err := sc.RecallOperations(OperationsQuery{Resource: " \tDATABASE \n"})
	if err != nil || got.Fallback || got.Resource == nil || got.Resource.Content != "database" ||
		len(got.Items) != 1 || got.Items[0].Memory.ID != ep.ID {
		t.Fatalf("ordinary recall must still trim queries: %+v %v", got, err)
	}
	res, err := sc.resolveResourceForRead(" \tDATABASE \n")
	if err != nil || res == nil || res.Content != "database" {
		t.Fatalf("ordinary resolution must trim after path lookup: %+v %v", res, err)
	}
	for _, name := range []string{"", " ", "\t\n"} {
		if _, err := sc.RecallOperations(OperationsQuery{Resource: name}); !errors.Is(err, ErrResourceRequired) {
			t.Errorf("blank resource %q: %v, want ErrResourceRequired", name, err)
		}
	}
}

func seedCrowdedPathResources(t *testing.T, eng *Engine) *schema.Memory {
	t.Helper()
	for i := range 50 {
		m := schema.NewMemory(schema.LayerSemantic, schema.TypeResource)
		m.ID, m.Workspace, m.Content = fmt.Sprintf("a-path-%03d", i), "crowded", fmt.Sprintf("dir/%d.go", i)
		m.Metadata["resource_identity"] = "path"
		vec, _ := eng.Provider.Embed(m.Content)
		if err := eng.Store.PutMemory(m, vec); err != nil {
			t.Fatal(err)
		}
	}
	m := schema.NewMemory(schema.LayerSemantic, schema.TypeResource)
	m.ID, m.Workspace, m.Content = "z-ordinary-resource", "crowded", "database"
	vec, _ := eng.Provider.Embed(m.Content)
	if err := eng.Store.PutMemory(m, vec); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestOrdinaryResourceResolutionBeforePathTop50(t *testing.T) {
	for _, mode := range []string{"read", "write"} {
		t.Run(mode, func(t *testing.T) {
			eng := newTestEngine(t)
			eng.Provider = canonicalEmbedding{eng.Provider}
			want := seedCrowdedPathResources(t, eng)
			var got *schema.Memory
			var err error
			if mode == "read" {
				got, err = eng.Scope("crowded").resolveResourceForRead("data store")
			} else {
				var created bool
				got, created, err = operations.ResolveResource(eng.Store, eng.Provider, eng.Config, "crowded", "data store")
				if created {
					t.Error("fuzzy resolution created a duplicate ordinary resource")
				}
			}
			if err != nil || got == nil || got.ID != want.ID {
				t.Fatalf("%s resolution starved by paths: got=%+v err=%v want=%s", mode, got, err, want.ID)
			}
		})
	}
}

type structuralMigrationEmbedding struct {
	canonicalEmbedding
	calls []string
}

func (e *structuralMigrationEmbedding) Embed(text string) ([]float32, error) {
	e.calls = append(e.calls, text)
	return e.canonicalEmbedding.Embed(text)
}

func TestReembedMigrationKeepsPathsStructuralOnly(t *testing.T) {
	for _, migration := range []string{"dimension", "tokenizer"} {
		t.Run(migration, func(t *testing.T) {
			eng := newTestEngine(t)
			eng.Provider = canonicalEmbedding{eng.Provider}
			ordinary := seedCrowdedPathResources(t, eng)
			probe := &structuralMigrationEmbedding{canonicalEmbedding: canonicalEmbedding{eng.Provider}}
			eng.Provider = probe
			eng.Config.EmbeddingAllowDimChange = true
			var err error
			if migration == "dimension" {
				if err := eng.Store.SetMeta("embedding_dim", "1"); err != nil {
					t.Fatal(err)
				}
				err = eng.enforceEmbeddingDim()
			} else {
				eng.Config.EmbeddingProvider = "hashing"
				if err := eng.Store.SetMeta("embedding_tokenizer", "old-tokenizer"); err != nil {
					t.Fatal(err)
				}
				err = eng.enforceEmbeddingTokenizer()
			}
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(probe.calls, []string{ordinary.Content}) {
				t.Errorf("migration embedded structural paths: %v", probe.calls)
			}
			vec, _ := probe.canonicalEmbedding.Embed("")
			hits, err := eng.Store.SearchMemories(vec, 100, storage.MemoryFilter{Workspace: "crowded"})
			if err != nil || len(hits) != 1 || hits[0].ID != ordinary.ID {
				t.Fatalf("migration retained old path vectors: %v %v", hits, err)
			}
			for i := range 50 {
				m, err := eng.Store.GetMemory(fmt.Sprintf("a-path-%03d", i))
				if err != nil || m == nil || m.MetaString("resource_identity") != "path" || m.Content != fmt.Sprintf("dir/%d.go", i) {
					t.Fatalf("migration lost path structure: %+v %v", m, err)
				}
			}
		})
	}
}
