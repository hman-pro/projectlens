# ProjectLens Tasks

Date: 2026-11-13
Status: canonical project task list

This file owns the current task queue. Older dated priority notes and parked
backlogs should be folded here instead of creating another competing list.

## Priority Rules

- `P0`: correctness, data integrity, security, or agent-contract blocker.
- `P1`: active product priority.
- `P2`: important follow-up, not next.
- `P3`: parked idea or deliberate non-priority.

## Status Values

- `Active`: in design or implementation now.
- `Next`: ready to pick after active work.
- `Planned`: accepted direction, needs design/spec before coding.
- `Parked`: useful later, intentionally not near-term.
- `Done`: shipped and verified.

## Active Tasks

| Priority | Task | Status | Next Action | Done When |
|---|---|---|---|---|
| — | None. The next P1 is spec 004, consumers that reach a container through another repository's library helper (Planned, below). | — | — | — |

## Next Tasks

| Priority | Task | Status | Next Action | Done When |
|---|---|---|---|---|
| — | None. The next P1 is spec 004, consumers that reach a container through another repository's library helper (Planned, below). | — | — | — |

## Planned Tasks

| Priority | Task | Status | Next Action | Done When |
|---|---|---|---|---|
| `P1` | Consumers that reach a data container through a shared library's helper in another repository — spec 004 | Planned | Write the Spec Kit spec; depends on 003. Today helper hops follow resolved calls inside one repository, so a service that calls a library helper that reads a container is not listed. Needs Python receiver typing from source (annotations, constructor assignments), declared Python source roots in a monorepo, and multi-hop chains through library repositories. | `get_data_context` lists a consumer in one member that reaches a container only through a helper defined in another member, as `inferred` with `via` naming the helper. |
| `P1` | SQL and ORM data access from C#/Python onto the same data nodes | Planned | Write the Spec Kit spec. Raised from P2 because relational stores are the common case: recognise SQL strings and ORM entity mappings in C#/Python and attach `reads_table`/`writes_table` edges to the existing `datastore_tables` nodes, with trust labels, as spec 003 did for document containers. | `get_data_context` on a migration table lists C#/Python readers and writers beside the Go SQL scanner's. |
| `P1` | Cross-service dependency edges (HTTP/REST first; then gRPC/`.proto`, queues, generated clients) | Planned | Write the Spec Kit spec. It builds on 001 (C#/Python symbols) and 002 (workspaces: the services are members of one workspace, so an edge can link a caller in one member schema to an endpoint in another); it may split by transport. | Agents can see which service calls which endpoint, RPC, or queue across the members of a workspace, in C#, Python, and Go, with trust labels. |
| `P2` | TypeScript/JavaScript indexing | Planned | Add a tree-sitter extractor and resolver rules for TS/JS following spec 001 (symbols, calls, data-access facts), keeping cgo inside `lens`. | TS/JS symbols and calls index with `syntax` provenance and trust labels, and work in every MCP tool. |
| `P2` | Python project roots inside a monorepo | Planned | Today a Python root is the nearest `pyproject.toml`/`setup.py`/`setup.cfg`; packages under source roots without a marker get wrong module paths, so imports and catalogs do not resolve. Let the config declare source roots. | Module paths, imports and catalog classes resolve for packages under declared source roots. |
| `P2` | Go import edges are not stored (their endpoint is a package, not a symbol) | Planned | Since exact Go edge matching, the indexer skips every `imports` edge (logged as `imports_skipped`). Resolve them to packages, or keep them out on purpose; confirm with a test on ProjectLens itself. | Go `imports` edges either resolve correctly or are deliberately not produced, with docs matching. |
| `P2` | Re-anchor knowledge edges to new symbol ids by `scip_symbol` after reindex (anchors dangle when a file changes) | Planned | Design how a reindex re-points `knowledge_about` edges whose symbol row was replaced; orphan-edge cleanup currently keeps them dangling on purpose. | A knowledge entry anchored to a symbol still resolves after its file is edited and reindexed. |
| `P2` | Port integration tests off the `public` schema (`storage.Connect`); today they write fixture rows there and never clean up | Planned | Move integration tests to per-test scratch schemas (`storage.ConnectScoped` + `MigrateInSchema`) dropped at the end (research R16 in [`specs/002-workspaces/`](../specs/002-workspaces/); `DB.Migrate` is already gone). | No test uses the `public` schema; running `make test-int` twice leaves no fixture rows behind and tests do not depend on leftover state. |
| `P2` | Surface workspace-scoped knowledge in `get_symbol_context` (and `get_package_summary`) text | Planned | Look up `knowledge_member_anchors` for the resolved symbol/package in the catalog next to the member's own related-knowledge block (research R11). | A workspace entry anchored to a member symbol appears in that symbol's context without a `search_knowledge` call. |
| `P2` | Decide whether a failed history or datastore stage fails a member in a workspace-wide `index-all` | Planned | Today those stages log a warning and the member counts as `succeeded`; pick fail, warn, or a `partial` outcome, with a test. | The member outcome in `workspace_runs` and the CLI summary match the decision, and `docs/operations.md` says it. |
| `P2` | Record a failed `index_runs` row when a member fails before its code run starts (lock busy, schema missing, config error) | Planned | Write the row from the workspace runner's failure path, or document why the `workspace_runs` entry is enough. | `index_status` and `lens status` show that member's last run as failed, with the reason. |
| `P2` | Validate the registry per workspace, so one broken workspace does not stop the others | Planned | Today `LoadRegistry` runs discovery and config loading for every workspace; a missing root or broken member `config_path` fails every `lens` command and all of `lens-mcp`. Validate per workspace and mount `NotReadyHandler` for the broken one. | A broken workspace returns a not-ready error with its reason while the other workspaces serve and index normally. |
| `P2` | Duplicate Go SCIP ids (several `func init`, stringer `_`) resolve as one symbol | Planned | Add an `[n]` disambiguator in `goScip` like C#/Python have, so each definition gets its own id (follow-up of the [exact-resolution design](superpowers/specs/2026-11-30-exact-symbol-resolution-design.md); today `ambiguousText` can only say to narrow with `file_path`). | Two `func init` in one package have distinct `scip_symbol`s and `get_symbol_context` resolves each by id. |
| `P2` | Bound the symbol resolver queries and index case-insensitive name lookup | Planned | Add `LIMIT` plus `COUNT(*) OVER ()` for `candidate_count` in `ResolveSymbol`, and an index on `LOWER(name)` (new migration). | A very common name stays fast, and `candidate_count` is still the true total. |
| `P2` | Flaky CI: `TestRunner_PassesDatabaseURLInEnvNotArgv` (`internal/tui/jobs`) sometimes sees an empty output tail | Planned | It failed on `main` (9f618e2) and on the spec 003 PR, and passes locally; the job-completed message likely races the tail read of the child's output. Make completion wait for the output to be drained. | The test passes 100 runs in a row under `-race` on CI. |
| `P2` | Test rot: `TestKnowledgeRoundtrip` and four mcpserver integration tests | Planned | `TestKnowledgeRoundtrip` shares the default schema, so leftover rows crowd its top-10 vector search; `TestIntegration_SearchGoContext_Lexical`, `GetSymbolContext_StructuredShape`, `GetChangeHistory_BySymbol_NoRepoPath` and `GetChangeHistory_Structured` need legacy `SupplierFunding` data. Give each its own scratch schema and seed. | All five pass on a clean database without leftover or legacy rows. |
| `P3` | `lens workspace init` outside the checkout writes `./configs/workspaces.yaml` in the current directory | Planned | Append to the registry `FindRegistry` would find (env, then baked checkout) when no `--registry` is given, or refuse inside a member repo. | `lens workspace init` never creates a registry inside a target repository by accident. |
| `P3` | Credit calls made inside Go closures to the enclosing function (`ssa.Function.Parent`) | Planned | Today a call made inside a closure (`Run$1`) stores no edge, because the closure has no symbol row. Walk `Parent()` to the declared function, with a test. | A call made inside a closure is stored as a `calls` edge from the function that declares the closure. |
| `P3` | In-TUI workspace and member picker | Parked | Today `lens-tui` picks one member at start-up from `WORKSPACE`/`REPO` or the current directory (research R21). | The TUI can switch workspace and member without a restart. |
| `P3` | Narrow staleness to changes in indexed files | Parked | Today any uncommitted change marks a member stale (research R13); limit `dirty` to files the classifier would index. | Editing an unindexed file (docs, configs) no longer marks a member stale. |
| `P3` | Reload workspace membership in `lens-mcp` without a restart | Parked | Today endpoints are mounted at start-up from the catalog (FR-021); watch the catalog or add a reload signal. | A member added by `lens workspace sync` is served without restarting `lens-mcp`. |
| `P3` | Accept multi-segment `pkg.Recv.Name` qualified names in `ResolveSymbol` | Planned | Extend the qualified split beyond one `Q.N` pair. | `storage.KnowledgeListFilters.Validate` resolves to that one method. |
| `P3` | Move `search_code`'s dependency-trace route and `lens inspect-symbol` onto `ResolveSymbol` | Planned | `internal/retrieval/router.go` ("who calls X") takes `lexResults[0]` and `cmd/lens/main.go` `inspect-symbol` picks a top hit; both should report ambiguity instead. | Neither picks among several same-named symbols silently. |
| `P3` | Data containers in `lens export graph` and as knowledge anchors | Planned | Both read only `origin = 'migration'` rows of `datastore_tables` today (spec 003 research R4). Export code nodes with kind, database and mapped catalog value, and accept a container as a knowledge anchor. | A container appears in the graph export with its access edges, and `save_knowledge` can anchor to one. |
| `P3` | Blob containers as data nodes | Planned | Model object-storage containers (and path prefixes inside them) as data nodes with their own store kind defaults. | `get_data_context` answers for a blob container like a document container. |
| `P3` | API contracts from design documents linked to code | Planned | Ingest endpoint contracts from design documents and link them to the implementing and calling code as typed document edges (never a flat text store). | An agent asking about an endpoint gets its documented contract and the code that implements it. |
| `P3` | Honour `.gitignore` in the census | Planned | The census skips hidden directories and configured excludes only, so ignored build output or local copies can be indexed. | Files git ignores are not indexed (or this is configurable), with a test. |
| `P3` | `list_data_containers` does no schema-suffix matching of migration tables | Planned | `get_data_context` matches a bare table name to a schema-qualified one; `list_data_containers` counts per stored name, so its counts for schema-qualified tables can differ from `get_data_context`'s. | Both tools give the same counts for every table. |
| `P3` | A data-step failure on the no-op code path records no failed run | Planned | When nothing changed, `dataStep` errors return before any `index_runs` row is written, so `index_status` keeps the previous run as latest. Record a failed code run there. | A data-step failure on an up-to-date member shows as a failed code run with its reason. |
| `P3` | Make `SymbolContextPayload.Target` a pointer, and add SCIP ids to the callers/callees text | Planned | Ambiguous and not-found payloads then omit `target`; the text lines list `scip_symbol` so a name can be pinned from them. | Ambiguous and not-found JSON has no `target` key; callers/callees text shows ids. |

## Recently Done

| Priority | Task | Status | Evidence |
|---|---|---|---|
| `P1` | Shared data containers: who reads and writes a declared data container or SQL table across a workspace (spec 003; `get_table_context` replaced by `get_data_context`) | Done | [`specs/003-shared-data-containers/`](../specs/003-shared-data-containers/); migration 011, `internal/config/data.go`, `internal/dataaccess/`, `internal/indexer/data.go`, `get_data_context`/`list_data_containers` in `internal/mcpserver/data.go`, `testdata/data-workspace/`, `make smoke` data scenario, [`operations.md`](operations.md#data-containers) |
| `P1` | `get_symbol_context` and `get_change_history` resolve a symbol exactly (`scip_symbol`, `Receiver.Name`) and answer `ambiguous` with candidates instead of taking the top lexical hit | Done | [design](superpowers/specs/2026-11-30-exact-symbol-resolution-design.md); `retrieval.ResolveSymbol` in `internal/retrieval/resolve.go`, `internal/mcpserver/handlers.go`; contract in [`operations.md`](operations.md#mcp) |
| `P0` | Go edges match their symbols by exact SCIP id; the first-same-name fallback (`matchSymbol`) is gone | Done | [design](superpowers/specs/2026-11-30-go-edge-exact-match-design.md); endpoint identity in `internal/graph`, `goScip` in `internal/indexer/indexer.go`; edge counts in [§5](#5-exact-go-edge-matching) |
| `P1` | Workspaces: index a group of repositories as one workspace and query across them (spec 002, breaking `v0.1.0-alpha`) | Done | [`specs/002-workspaces/`](../specs/002-workspaces/); `internal/workspace/`, `migrations/catalog/`, `internal/mcpserver/workspace.go` + `fanout.go`, `lens workspace init/sync/list/prune`, `/{ws}/{repo}/mcp` endpoints, `make smoke` three-repository scenario, `docs/operations.md#workspaces` |
| `P1` | C# and Python code indexing alongside Go (spec 001) | Done | [`specs/001-multi-language-indexing/`](../specs/001-multi-language-indexing/); `internal/syntax/`, migration 010, PR #10 |
| `P2` | `lens agent status <agent>` flags a lost manifest instead of reporting live wiring `current` | Done | `recoverableWiring` in `cmd/lens/agent.go`, `agentsetup.UnownedPaths`, `ItemStatus.Adoptable`, `TestAgentCmd_Status*` in `cmd/lens/agent_test.go`, manifest-loss limitation in `AGENT_SETUP.md` |
| `P2` | Agent setup follow-ups (structure refactor and small hardening) | Done | `internal/gitenv/` (every git call scrubs inherited `GIT_DIR`), `checkURL`/`checkPortFlag` in `internal/agentsetup/resolve.go`, `writeFileStaged` + `Target.stageDir`, manifest-loss limitation in `AGENT_SETUP.md` |
| `P2` | End-to-end smoke test (`make smoke`: migrate, index fixture repo, call every MCP tool) | Done | `internal/smoketest/`, `testdata/smoke-repo/`, `make smoke`, CI `smoke` job |
| `P1` | Agent setup UX (`lens agent install/uninstall/status/doctor` for Claude and Codex, personal and git-invisible) | Done | `cmd/lens/agent.go`, `internal/agentsetup/` |
| `P1` | `lens report` (markdown/json, `--format`, `--out`, all sections) | Done | `cmd/lens/report.go`, `internal/report/` |
| `P1` | `lens export graph` (native-schema nodes+edges, stable IDs, streaming) | Done | `cmd/lens/export.go`, `internal/export/graph.go` |
| `P1` | Inspectable artifacts: `export graph` closure diagnostics | Done | `Export` returns `Diagnostics`; `edgeSkipReason` classifier + `diagnostics.skipped_edges` envelope field + CLI stderr `WARN`; knowledge `table`-anchor JOIN/`edgeEndpoint` fix; endpoint-shape + classifier unit tests in `graph_test.go`; self-contained `TestExportGraph_TableAnchorEdge` integration test |
| `P1` | Run observability for indexing stages | Done | migration 008 + `internal/storage/indexruns.go` + indexer wiring + report stage detail + TUI runs panel; provider identity + error redaction in place |
| `P1` | CLI command and binary rename from `projectlens` to `lens` | Done | `cmd/lens/`, `cmd/lens-mcp/`, `cmd/lens-tui/`; `Makefile` builds `bin/lens*`; user-facing docs, agent assets, TUI hints, Docker entrypoints, and current source-of-truth docs use `lens` while retaining ProjectLens product/env/MCP identities |

## 1. Inspectable Artifacts

Goal: make the indexed database legible without requiring a user or agent to
understand the schema directly.

This is the Graphify lesson: visible artifacts create trust. ProjectLens should
do this in a schema-native way rather than by copying Graphify's
graph-file-first architecture.

Deliverables:

- `lens report`
  - Markdown output by default.
  - JSON output with `--format json`.
  - Optional `--out <path>`.
- `lens export graph`
  - Streams native-schema graph JSON.
  - Includes nodes and edges with stable IDs.
  - Ensures every exported edge endpoint resolves to an exported node.

Initial report content:

- Repository and git state.
- Index stage freshness.
- Provider health.
- Writer activity.
- Counts for files, symbols, chunks, edges, tables, history rows, knowledge entries.
- Top packages by symbol/chunk count.
- Top datastore tables by read/write edge count.
- Top co-change relationships.
- Recent knowledge entries.
- Degraded or missing sections with suggested actions.

Acceptance criteria:

- A user can run one command and understand what ProjectLens currently knows.
- Report generation is read-only and safe during indexing.
- Graph export has a closure test: every edge endpoint exists in the node set.
- Output formats are deterministic enough for tests and future diffing.
- The implementation does not make `report` depend on `mcpserver` internals.

Risks:

- Graph node ID drift between nodes and edges.
- Report queries accidentally duplicating `index_status` logic.
- Read-only report output appearing authoritative while a writer is active.

Starting point:

- `docs/superpowers/plans/2026-05-21-report-and-graph-export.md`
- `docs/superpowers/plans/2026-05-21-report-and-graph-export-review.md`

## 2. Run Observability

Goal: make every indexing action explain what happened, not just whether a
stage is fresh.

This is the pnphive lesson: freshness is useful, but run evidence is what makes
operational behavior debuggable.

Deliverables:

- Stage/run records that capture status, timestamps, failure text, safe provider identity, and stage-specific counts.
- Report/TUI/status surfaces that can expose run evidence without requiring log scraping.
- Guardrails against storing secret-bearing config or provider endpoints.

Acceptance criteria:

- A failed run leaves enough detail to identify which phase failed and why.
- A no-op incremental run is recorded as a meaningful completed check, not invisible.
- `index_status` can continue to answer freshness questions without hiding run-level details from report/TUI.
- The schema can support future stages without another redesign.

Risks:

- Overloading `index_runs` with stage-specific fields that do not generalize.
- Breaking existing status/TUI assumptions.
- Recording secrets in config snapshots or errors.

Starting point:

- `docs/2026-05-23-run-observability-design.md`

## 3. Agent Setup UX

Shipped: see [`AGENT_SETUP.md`](AGENT_SETUP.md) and the Agent Setup section of
[`operations.md`](operations.md). The text below is the original scope.

Goal: make ProjectLens easy to connect to MCP-capable coding agents without
manual snippet copying or stale local agent assets.

This is the Graphify install-flow lesson, narrowed to ProjectLens's actual
public-alpha need: CLI-assisted Claude and Codex setup. It should improve the
agent onboarding loop without taking on binary/package distribution.

Scope:

- `lens agent install claude`
- `lens agent install codex`
- `lens agent status`
- `lens agent doctor`
- Dry-run output for write commands.
- Idempotent install/update behavior.
- Clear distinction between generated ProjectLens-managed files and
  user-owned agent config.
- Validation that the MCP URL responds and exposes the expected ProjectLens
  tool list.
- Validation that installed skills, hooks, and snippets match the canonical
  files under `agent/`.
- Actionable repair guidance for missing binary, dead MCP server, wrong MCP
  URL, stale skills, stale hooks, missing hooks, unsupported agent, and agent
  config that points at the wrong endpoint.

Out of scope:

- Homebrew, release artifacts, package-manager distribution, or public binary
  packaging.
- Snapshot distribution.
- Supporting every MCP-capable agent in the first pass.
- Auto-starting background services.
- Indexing behavior changes.

Acceptance criteria:

- A user can run one install command for Claude or Codex and get the local
  agent assets into the expected place.
- Re-running install is safe and reports what changed, what was already current,
  and what requires manual user approval.
- `status` reports installed/current/missing/stale state for supported agents
  without mutating files.
- `doctor` verifies the configured MCP endpoint, expected tool names, canonical
  skill/hook/snippet versions, and likely PATH/binary problems.
- Error output includes concrete next actions rather than only failure text.
- Tests cover idempotency, dry-run behavior, stale asset detection, unsupported
  agents, bad endpoints, and user-owned config preservation.

Risks:

- Mutating user agent config too aggressively.
- Hiding important MCP/server failures behind a generic "not installed" status.
- Letting copied agent assets drift from the canonical `agent/` directory.
- Coupling the setup flow to package distribution decisions that should remain
  separate.

Starting points:

- `agent/skills/use-projectlens/SKILL.md`
- `agent/skills/capture-knowledge/SKILL.md`
- `agent/claude/`
- `agent/codex/`
- `docs/AGENT_SETUP.md`
- `docs/2026-05-21-graphify-comparison.md`

### Follow-ups

Left open when the feature shipped. None affects the safety properties in
[`AGENT_SETUP.md`](AGENT_SETUP.md).

Structure (no behavior change):

- Done: `ItemStatus` carries `foreign` and `symlinkAt` as structured fields, so
  `install` no longer parses detail strings or re-reads `config.toml`.
- Done: the removal decision lives once in `planRecordRemoval`
  (`internal/agentsetup/removal.go`), used by `planOrphan` and `Uninstall`;
  install orphans now report the same `Detail` uninstall does.
- Done: `--json` output uses snake_case JSON tags, pinned by key-set tests in
  `cmd/lens/agent_test.go`.

Small hardening:

- Done: `--url` with an empty host or an out-of-range port is rejected, and
  `--port` is range-checked even when `--url` is given.
- Done: config and manifest writes stage their temp file in
  `<git-dir>/projectlens-tmp/`, so a crash leaves nothing in `git status`
  (falls back to beside the file only across file systems).
- Done: every production git call (indexer, history, index state, TUI, agent
  setup) goes through `internal/gitenv`, which drops inherited `GIT_DIR`-style
  variables. It was not only `cmd/lens/main.go`: history ingestion had the
  same leak. Command-scope config (`GIT_CONFIG_COUNT`, `git -c`) still passes
  through, as git does for submodules, so `safe.directory` set by env in a
  container keeps working; `lens agent` drops it too, as before.
- Done: the manifest-loss limitation in `AGENT_SETUP.md` now says what
  `status <agent>` and `doctor <agent>` each report. `status` (with or
  without an agent) now lists wiring no manifest owns, including what a
  partial recovery leaves, and exits 1.

## 4. End-to-End Smoke Test

Shipped: see the Build And Test section of [`operations.md`](operations.md) and
`internal/smoketest/`. The text below is the original scope.

Goal: add one command that proves the full ProjectLens loop is healthy:
Postgres up, migrations applied, indexer can ingest a tiny fixture repo, and
every MCP tool returns a sensible structured payload.

Why it matters: no CI gate currently exercises the combined indexer to storage
to MCP-handler path. Unit/integration tests cover slices, but the end-to-end
contract is checked mostly by hand.

Sketch of scope:

- Fixture Go module under `testdata/smoke-repo/` with 3 to 5 files: one exported function, one interface plus implementor, one SQL migration, and one struct with a doc comment.
- Test driver under `internal/smoketest/` or `cmd/lens/smoke_test.go` with build tag `smoke`.
- The driver should spin up Postgres via `testcontainers-go` or reuse local `5433` when an environment variable says so, run migrations, invoke indexing, start the MCP server in process, and call every tool in `toolRegistry`.
- Assertions should target `StructuredContent` shape rather than prose text.
- CI should run the smoke test on every push.

Pass criteria:

- `make smoke` exits `0` within 5 minutes.

Dependencies / readiness:

- Easier after agent-native MCP responses and observability surfaces settle.
- Should pin deterministic in-memory embedder/summarizer stubs to avoid CI flakiness against live providers.

Out of scope:

- Performance benchmarks.
- Real provider live tests.
- TUI smoke.

## 5. Exact Go Edge Matching

Shipped (upgrade: run `lens reindex --full` once per member, see [`operations.md`](operations.md#index)): see the [design](superpowers/specs/2026-11-30-go-edge-exact-match-design.md) and
[`internals.md`](internals.md#resolution-rules). Measured on ProjectLens itself at
`63794a3`: `lens reindex --full` with the `main` binary (before) and with the fix (after).

| Edge type | Provenance | Before | After |
|---|---|---|---|
| `calls` | `callgraph` | 2144 | 2277 |
| `implements` | `parser` | 21 | 23 |
| `imports` | `parser` | 1 | 0 |
| Go total | | 2166 | 2300 |

The table counts Go edges only; the 3 `syntax` edges from the one Python file are the same in
both runs. Comparing the Go edges by source and target SCIP id, 2070 are unchanged, 96 vanished
(95 `calls`, 1 `imports`) and 230 are new (228 `calls`, 2 `implements`):

| New edges | Count | Why |
|---|---|---|
| Target changed | 59 | Same source; the old match picked a same-named symbol. |
| Source changed | 37 | Same target; the old match credited a same-named caller (`cmd/lens-tui.run` was stored as `cmd/lens-mcp.run`). |
| Generic endpoint | 43 | Generic instances now resolve to their declaration; before they were dropped. |
| Split from a same-named symbol | 91 | CHA targets such as the three `main` functions were merged into one row and deduplicated; each now has its own edge. |

Three `calls` edges that now point at a different target:

| Call site | Before | After |
|---|---|---|
| `go . cmd/lens-mcp . run` calls `loadRegistry` (`cmd/lens-mcp/main.go:50`) | `go . cmd/lens . loadRegistry` | `go . cmd/lens-mcp . loadRegistry` |
| `go . internal/agentsetup . Uninstall` calls `j.remove` (`internal/agentsetup/uninstall.go:85`) | `go . internal/agentsetup . *installer.remove()` | `go . internal/agentsetup . *journal.remove()` |
| `go . internal/storage . *DB.ListKnowledgeEntries()` calls `f.Validate` (`internal/storage/knowledge.go:281`) | `go . internal/storage . *KnowledgeEntry.Validate()` | `go . internal/storage . *KnowledgeListFilters.Validate()` |

The one `imports` edge stored before (`cmd/lens.main` to `*member.store()`) was itself a
wrong match. Go `imports` edges are no longer stored; see the `P2` row. The receiver SCIP id
change (`*Cache[K, V]`) did not show here; see [`internals.md`](internals.md#resolution-rules).

## Parked / Non-Priorities

These are valuable, but not immediate:

- One-command local binary install.
- Snapshot distribution.
- Confluence ingestion. See `docs/2026-05-21-jira-confluence-ingestion-lessons.md` for future-spec guidance.
- Slack ingestion.
- PR / review-context ingestion: pull-request descriptions and review comments as
  history context, so agents can answer why a change was made (commit messages
  alone often do not say). Needs schema and privacy design.
- `P3` Index test code as labelled symbols, for all languages (Go, C#, Python).
  Today test files are skipped everywhere; spec 001 kept that on purpose.

Additional future-spec inputs:

- `docs/2026-05-21-document-retrieval-quality-lessons.md`
- `docs/2026-05-21-privacy-egress-and-redaction-lessons.md`

## Suggested Sequence

1. Done: agent setup UX (`lens agent install/uninstall/status/doctor`).
2. Done: end-to-end smoke test (`make smoke`, CI `smoke` job).
3. Revisit Confluence only if external document/context ingestion becomes
   a product priority again.
4. Done: C# and Python indexing (spec 001), then workspaces (spec 002).
5. Done: exact Go edge matching (the `matchSymbol` fix).
6. Done: shared data containers (spec 003).
7. Next: consumers through another repository's library helper (spec 004),
   then SQL/ORM data access from C#/Python and cross-service dependency
   edges (REST first), which link members of one workspace.

## Planning Boundary

This file is a priority tracker, not a full implementation plan. Each `P1`
task should get its own design/spec or implementation plan before coding starts
when it touches schema, auth, API pagination, privacy, storage, retrieval, or
agent-facing contracts.
