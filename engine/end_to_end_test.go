//go:build !enterprise

package engine

// Port of main:tests/integration/test_end_to_end.py — the full memory
// lifecycle: encode, consolidate, proceduralize, recall across tiers and
// workspaces, and decay.

import (
	"fmt"
	"strings"
	"testing"

	"github.com/ProjAnvil/LadyM/config"
	"github.com/ProjAnvil/LadyM/schema"
)

// ----------------------------------------------------------------------------
// Full cognitive lifecycle: encode → consolidate → proceduralize → recall → decay
// ----------------------------------------------------------------------------

func TestFullMemoryLifecycle(t *testing.T) {
	eng := newTestEngine(t)

	// 1. encode a bunch of episodes (some succeed, some fail)
	for i := range 4 {
		if _, err := eng.RecordEvent("claude", "deploy to prod",
			fmt.Sprintf("ran deploy.sh release %d", i), "success", nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := eng.RecordEvent("claude", "deploy to prod",
		"ran deploy.sh broken", "failure", nil, nil); err != nil {
		t.Fatal(err)
	}

	// 2. consolidate episodes → semantic facts
	cReport, err := eng.Consolidate("", 0)
	if err != nil {
		t.Fatal(err)
	}
	if cReport.PromotedToSemantic < 1 {
		t.Errorf("promoted_to_semantic = %d, want >= 1", cReport.PromotedToSemantic)
	}

	// 3. proceduralize successful clusters → playbook
	pReport, err := eng.Proceduralize("", 3)
	if err != nil {
		t.Fatal(err)
	}
	if pReport.PlaybooksCreated < 1 {
		t.Errorf("playbooks_created = %d, want >= 1", pReport.PlaybooksCreated)
	}

	// 4. recall pulls from multiple layers in one query
	resp, err := eng.Recall("deploy to prod", "", 0, nil, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	layersSeen := map[schema.Layer]bool{}
	for _, r := range resp.Results {
		layersSeen[r.Memory.Layer] = true
	}
	if !layersSeen[schema.LayerSemantic] && !layersSeen[schema.LayerProcedural] && !layersSeen[schema.LayerEpisodic] {
		t.Error("recall saw none of the episodic/semantic/procedural layers")
	}

	// 5. decay does not touch the promoted semantic/procedural items
	old := schema.Now() - 100*365*24*3600
	backdoorExec(t, eng.Config.DBPath,
		"UPDATE memories SET last_access_at = ? WHERE layer = ?", old, string(schema.LayerEpisodic))
	if _, err := eng.Decay("", false, 1.0, 0.9); err != nil {
		t.Fatal(err)
	}
	// Only episodic items decayed; semantic + procedural untouched.
	remaining, err := eng.Store.IterMemories("", "", "")
	if err != nil {
		t.Fatal(err)
	}
	remainingLayers := map[schema.Layer]bool{}
	for _, m := range remaining {
		remainingLayers[m.Layer] = true
	}
	if !remainingLayers[schema.LayerSemantic] {
		t.Error("semantic memories must survive decay")
	}
	if !remainingLayers[schema.LayerProcedural] {
		t.Error("procedural memories must survive decay")
	}
}

// ----------------------------------------------------------------------------
// Two-tier retrieval (HyMem cognitive economy)
// ----------------------------------------------------------------------------

func TestTier2TriggeredWhenAnchorLinksExist(t *testing.T) {
	eng := newTestEngine(t)
	a, err := eng.Semantic.PutFact("obscure anchor fact about xyzzy", "", nil, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	b, err := eng.Semantic.PutFact("xyzzy neighbour that elaborates the anchor meaningfully", "", nil, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eng.Link(a.ID, b.ID, "elaborates"); err != nil {
		t.Fatal(err)
	}
	resp, err := eng.Recall("xyzzy", "", 0, nil, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, r := range resp.Results {
		if r.Memory.ID == a.ID {
			found = true
			break
		}
	}
	if !found {
		t.Error("anchor memory not in recall results")
	}
}

// ----------------------------------------------------------------------------
// Multi-workspace isolation
// ----------------------------------------------------------------------------

func TestWorkspaceIsolation(t *testing.T) {
	dir := t.TempDir()
	cfg1 := config.ForTesting(dir)
	cfg1.Workspace = "team_a"
	engA, err := New(cfg1)
	if err != nil {
		t.Fatal(err)
	}
	defer engA.Close()
	if _, err := engA.Semantic.PutFact("team A secret: deploy key abc", "", nil, nil, ""); err != nil {
		t.Fatal(err)
	}

	cfg2 := config.ForTesting(dir) // same db file, different workspace
	cfg2.Workspace = "team_b"
	engB, err := New(cfg2)
	if err != nil {
		t.Fatal(err)
	}
	defer engB.Close()

	respA, err := engA.Recall("deploy key", "", 0, nil, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, r := range respA.Results {
		if strings.Contains(r.Memory.Content, "team A secret") {
			found = true
		}
	}
	if !found {
		t.Error("team_a recall should return the team A secret")
	}

	respB, err := engB.Recall("deploy key", "", 0, nil, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range respB.Results {
		if strings.Contains(r.Memory.Content, "team A secret") {
			t.Error("team_b recall must not leak the team A secret")
		}
	}
}
