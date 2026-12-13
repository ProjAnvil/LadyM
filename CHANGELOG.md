# Changelog

All notable changes to LadyM are documented in this file. The structure follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and releases use
[Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [0.11.0] - 2026-12-13

LadyM stops parsing code and does memory storage only. Symbols, callers and imports are
derived from source and belong to a code indexer — for ProjAnvil projects,
[SCV](https://github.com/ProjAnvil/SCV). **This is a breaking change**
([#1](https://github.com/ProjAnvil/LadyM/issues/1)): every surface below is gone, with no
deprecated stub.

### Removed

- The code indexer and everything that reached it.
  - Go: package `code`; `Engine.IndexCode`, `Engine.SearchCode`, `Stats.CodeSymbols`;
    `ladym.IndexCode`, `ladym.CodeIndexConfig`, `ladym.CodeSymbol`;
    `config.CodeIndexConfig`; `schema.CodeSymbol`, `schema.CodeRef`; the indexer-only
    `Store` methods (`PutCodeSymbol`, `PutCodeRefs`, `SymbolsForFile`, `RefsForSymbol`,
    `CountCodeSymbols`, `GetIndexedHash`, `SetIndexed`, `TryAcquireIndexLock`,
    `DeleteMemoriesByTypeSource`, `DeleteSymbolMemories`, `DeleteCodeArtifactsByFile`)
    and `storage.ErrIndexLockHeld`.
  - CLI: `ladym index`, `recall --code`, and the "code symbols" count in `ladym stats`.
  - HTTP: `POST /api/search_code`, `POST /api/index_code`, and `code_only` on
    `POST /api/recall`.
  - MCP: the tools `search_code` and `index_code`, and the `code_only` argument of
    `recall`.
  - LangGraph: the `search_code` tool. `langgraph.CreateTools` returns `recall_memory`
    and `remember_fact`.
  - Go, Python and TypeScript HTTP clients: `CodeOnly` / `code_only` on recall and
    `code_symbols` in stats. The Python MCP wrapper and the Hermes provider: their
    `search_code` and `index_code`.
  - Console: the "Code symbols" card and the `code_file` / `code_symbol` type filters.
  - The `[code_index]` config block.
- `github.com/odvcencio/gotreesitter` is no longer a dependency. Every edition is 25.81 MB
  smaller on linux/amd64 (stripped release binaries): `ladym` goes from 58.69 MB to
  32.88 MB, the personal edition with the embedded CJK dictionary from 91.05 MB to
  65.24 MB, and the enterprise edition from 54.48 MB to 28.67 MB.
- Recall no longer boosts the code types for code-sounding queries, and tier-2 expansion
  no longer pulls the `code_file` memory behind a `code_symbol` hit.

### Changed

- Opening a store deletes the memories that earlier indexes wrote (`code_symbol`,
  `code_file`) once per database, through the normal delete path. Edges go with them, and
  a memory that cited one as evidence is marked stale. The purge logs
  `[ladym.storage] removed code-index memories: N`; a purge that fails marks nothing and
  runs again on the next open. The `code_symbols`, `code_refs` and `index_state` tables
  stay in databases that have them.
- A `[code_index]` block in `ladym.toml` still loads and now prints
  `WARNING: ignoring [code_index]: LadyM no longer indexes codebases; code structure comes from SCV`.
- `docs/langgraph-integration.md` documents the Go `langgraph` package instead of the
  Python module.

### Fixed

- LangGraph `remember_fact` wrote to the engine's default workspace even when
  `langgraph.CreateTools` was given another one, while `recall_memory` read the workspace it
  was given. Both now use it.

### Upgrade notes

- **woca**: `partners/internal/ladym` calls `Engine.SearchCode` and `Engine.IndexCode`,
  and its `memory.Engine` interface declares both. Drop them and the `search_code` /
  `index_code` agent tools before bumping LadyM.
- Agents, skills and clients that called the removed tools now get the unknown-tool
  error. Remove them from their configuration.
- `schema.TypeCodeFile` and `schema.TypeCodeSymbol` stay, so existing rows and caller
  code keep parsing.
- To keep a memory attached to a code entity, record an operation against the indexer's
  key for it with `resource_identity = "path"` and query it with `recall_ops` (README,
  "Memory about code").
- The Python edition (0.2.x, the `python` branch) still has `index_code` and
  `search_code`. The Go edition diverges on purpose.
- The purge runs once per database. A v0.10.x process that keeps indexing writes
  `code_symbol` memories again, and v0.11.0 does not remove them a second time. A v0.10.x
  binary still opens the database, but it does not re-index unchanged files without
  `ladym index --force`.

Read the [full release notes](docs/releases/v0.11.0.md) for what each removed call does
now.

## [0.10.1] - 2026-12-08

A maintenance patch: LadyM moves from langchain-golang v0.7.0 to v0.16.0. The
memory engine, storage layout, configuration keys and the HTTP, MCP, CLI and
SDK surfaces are unchanged.

### Changed

- Upgrade langchain-golang v0.7.0 -> v0.16.0 (v0.14.4, v0.15.0 and v0.16.0).
- With `llm.provider = "openai"`, Chat Completions requests send
  `max_completion_tokens` instead of the deprecated `max_tokens` whenever a
  token cap is configured (`llm.max_tokens` > 0; the default is 1024).
- `claude-fable-5*`, `claude-sonnet-5-5*` and `claude-mythos-5-2*` models reject
  a non-default `llm.temperature` before the request is sent. The default is
  0.2; these models need `llm.temperature = 1`.
- The LangGraph tools validate the model's arguments against their published
  schema before running. A missing required field or an unknown field returns an
  error to the model.

### Fixed

- LangGraph `recall_memory` and `search_code` publish `top_k` as optional,
  matching the implementation, which applies the default `top_k` when the model
  omits it. The published schema marked it required, so under the new argument
  validation a call without `top_k` failed with
  `invalid tool arguments: missing required field "top_k"`.

Read the [full release notes](docs/releases/v0.10.1.md) for the compatibility
notes on OpenAI-compatible backends and hosts that use langchain-golang
directly.

## [0.10.0] - 2026-11-09

The `v0.9.0` tag was reserved during release validation but was not published as
a GitHub Release. It is retained unchanged; `v0.10.0` is the next available minor.

### Added

- Typed, evidence-backed claims with caller-attested verification, revision-based
  correction and rejection, source fingerprints, scopes and expiration.
- Opt-in evidence archival with best-effort credential redaction and atomic
  per-entry and per-workspace storage limits.
- Explicit source-grounded topic views, hybrid lexical/vector/graph retrieval,
  bounded bootstrap context and expiring task state.
- Opt-in persistent maintenance jobs with deduplication, fenced leases, crash
  recovery, cancellable provider calls and explicit byte/call/time budgets.
- Embedding identity checks and generation-fenced, resumable migrations with
  atomic activation, rollback, finalization and local recovery commands.
- Canonical capture identities, scoped source provenance and new HTTP, MCP, CLI,
  Go, Python, TypeScript and LangGraph integration surfaces.
- Offline learning/navigation evaluations and provenance-aware retrieval metrics.

### Changed

- Apply workspace, eligibility and type filters before retrieval truncation;
  refresh SQLite vector indexes after changes committed by other connections.
- Publish derived memories, provenance, retirement and progress atomically.
  Recursively invalidate dependent knowledge when sources change or disappear.
- Offline consolidation adds distinct facts rather than overwriting them based
  only on similarity; exact eligible duplicates remain `NOOP`.
- Recompute retrieval sufficiency after deep expansion and bound graph candidates.
- Retain LangGraph Q/A as observed episodic events rather than verified facts.
- Require explicit model, question limit and wall budget for live LLM evaluation.

### Fixed

- Concurrent API/worker initialization on an empty database could incorrectly
  report `embedding fingerprint mismatch` or start unnecessary migrations.
- Contextual PostgreSQL transactions could miss cancellation; contextual Engine
  views could lose shared working-memory buffers.
- Automatic migration finalization and resume could conflict with later
  generations or explicit rollback policy.
- Resource, topic and task identity collisions, stale fallback retrieval,
  duplicated provenance traversal and nullable Python claim conditions.
- Live-answer evaluation timeouts did not enforce a total in-flight wall deadline.
- Canonical identity test fixtures used an invalid Git discovery sentinel that
  was not portable across runner Git versions.

### Upgrade notes

Back up existing databases before upgrading. Existing databases with unidentified
vectors may require explicit embedding identity adoption or migration. New
`storage.Store` methods require updates to custom Store implementations.
Archiving, canonical capture and budgeted maintenance remain opt-in. Verification
is caller-attested, not independent tool execution or model self-certification.

Read the [full release notes](docs/releases/v0.10.0.md) before upgrading, including
the rollback-window write freeze and downgrade limitations.

Earlier release history is available in [GitHub Releases].

[Unreleased]: https://github.com/ProjAnvil/LadyM/compare/v0.11.0...HEAD
[0.11.0]: https://github.com/ProjAnvil/LadyM/compare/v0.10.1...v0.11.0
[0.10.1]: https://github.com/ProjAnvil/LadyM/compare/v0.10.0...v0.10.1
[0.10.0]: https://github.com/ProjAnvil/LadyM/compare/v0.8.4...v0.10.0
[GitHub Releases]: https://github.com/ProjAnvil/LadyM/releases
