---
name: ladym-recall
description: Use when you need to recall project memory — earlier decisions, playbooks, what happened before — instead of re-deriving it. Trigger phrases include "what do we know about X", "what did we decide about X", "remind me about", "recall", or whenever a task resembles one this workspace has done before.
---

# LadyM Recall Skill

LadyM is a layered memory system. This skill pulls earlier decisions, playbooks and
episodes into your context with one keyword. LadyM does not index code: to read source,
use `Read`/`Grep` as usual.

## When to use

- When the user asks "what did we decide about X" / "what do we know about X".
- When a task resembles one this workspace has done before (deploy, debug, migrate).
- When you want a previously stored playbook for a recurring task.

## How to use

The CLI is the simplest entry point — no MCP wiring required.

### Recall (free-form query)

```bash
ladym recall "how do we deploy" --top-k 5
ladym recall "auth decisions" --json       # for programmatic consumption
```

### Store a new memory

```bash
ladym remember "auth uses JWT with 24h expiry" --tags auth,security
```

### Stats

```bash
ladym stats
```

## Output format

`ladym recall` prints a ranked table: `score | layer | type | summary | source`. Use the
`summary` column to decide whether the retrieved memory is already enough, or whether a
narrower follow-up query is worth it.

For tier information: `tier=1` means the cheap vector+activation pass answered the query
(HyMem cognitive economy — ~70% of queries land here); `tier=2` means the deep graph
expansion ran because tier-1 self-reflection found coverage insufficient.

## When NOT to use

- The user explicitly wants you to read a specific file in full.
- You need the source code itself — LadyM stores memory about the work, not the code.

## Persistence

Memories live in `./ladym.db` (or `$LADYM_DB`). Each project gets its own DB by default.
Set `LADYM_WORKSPACE=yourteam` to isolate memories within a shared DB.
