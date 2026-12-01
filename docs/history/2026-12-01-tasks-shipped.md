# ProjectLens Tasks: Shipped

These shipped task sections and older Done rows were moved from [`docs/tasks.md`](../tasks.md) on 2026-12-01.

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

Shipped: see [`AGENT_SETUP.md`](../AGENT_SETUP.md) and the Agent Setup section of
[`operations.md`](../operations.md). The text below is the original scope.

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
[`AGENT_SETUP.md`](../AGENT_SETUP.md).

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

Shipped: see the Build And Test section of [`operations.md`](../operations.md) and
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

Shipped (upgrade: run `lens reindex --full` once per member, see [`operations.md`](../operations.md#index)): see the [design](superpowers/specs/2026-11-30-go-edge-exact-match-design.md) and
[`internals.md`](../internals.md#resolution-rules). Measured on ProjectLens itself at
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
change (`*Cache[K, V]`) did not show here; see [`internals.md`](../internals.md#resolution-rules).

## Older Done Rows

| Priority | Task | Status | Evidence |
|---|---|---|---|
| `P1` | C# and Python code indexing alongside Go (spec 001) | Done | [`specs/001-multi-language-indexing/`](../../specs/001-multi-language-indexing/); `internal/syntax/`, migration 010, PR #10 |
| `P2` | `lens agent status <agent>` flags a lost manifest instead of reporting live wiring `current` | Done | `recoverableWiring` in `cmd/lens/agent.go`, `agentsetup.UnownedPaths`, `ItemStatus.Adoptable`, `TestAgentCmd_Status*` in `cmd/lens/agent_test.go`, manifest-loss limitation in `AGENT_SETUP.md` |
| `P2` | Agent setup follow-ups (structure refactor and small hardening) | Done | `internal/gitenv/` (every git call scrubs inherited `GIT_DIR`), `checkURL`/`checkPortFlag` in `internal/agentsetup/resolve.go`, `writeFileStaged` + `Target.stageDir`, manifest-loss limitation in `AGENT_SETUP.md` |
| `P2` | End-to-end smoke test (`make smoke`: migrate, index fixture repo, call every MCP tool) | Done | `internal/smoketest/`, `testdata/smoke-repo/`, `make smoke`, CI `smoke` job |
| `P1` | Agent setup UX (`lens agent install/uninstall/status/doctor` for Claude and Codex, personal and git-invisible) | Done | `cmd/lens/agent.go`, `internal/agentsetup/` |
| `P1` | `lens report` (markdown/json, `--format`, `--out`, all sections) | Done | `cmd/lens/report.go`, `internal/report/` |
| `P1` | `lens export graph` (native-schema nodes+edges, stable IDs, streaming) | Done | `cmd/lens/export.go`, `internal/export/graph.go` |
| `P1` | Inspectable artifacts: `export graph` closure diagnostics | Done | `Export` returns `Diagnostics`; `edgeSkipReason` classifier + `diagnostics.skipped_edges` envelope field + CLI stderr `WARN`; knowledge `table`-anchor JOIN/`edgeEndpoint` fix; endpoint-shape + classifier unit tests in `graph_test.go`; self-contained `TestExportGraph_TableAnchorEdge` integration test |
| `P1` | Run observability for indexing stages | Done | migration 008 + `internal/storage/indexruns.go` + indexer wiring + report stage detail + TUI runs panel; provider identity + error redaction in place |
| `P1` | CLI command and binary rename from `projectlens` to `lens` | Done | `cmd/lens/`, `cmd/lens-mcp/`, `cmd/lens-tui/`; `Makefile` builds `bin/lens*`; user-facing docs, agent assets, TUI hints, Docker entrypoints, and current source-of-truth docs use `lens` while retaining ProjectLens product/env/MCP identities |
