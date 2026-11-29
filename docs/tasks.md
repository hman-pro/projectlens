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
| `P1` | C# and Python code indexing alongside Go (spec 001) | Active | Finish the remaining tasks in [`specs/001-multi-language-indexing/tasks.md`](../specs/001-multi-language-indexing/tasks.md) (smoke coverage, Go regression diff, benchmark, quality gate). | A mixed C#/Python/Go repo indexes in one run with symbols, search, `syntax` call and hierarchy edges, history, and knowledge for every language; Go output is unchanged (SC-005); the spec's success criteria pass. |

## Next Tasks

| Priority | Task | Status | Next Action | Done When |
|---|---|---|---|---|
| `P0` | Go edge resolution falls back to the first same-named candidate (`matchSymbol` in `internal/indexer/indexer.go`) | Next | When more than one Go symbol matches a name, mark the edges `ambiguous` (as the C#/Python resolver does) or drop them; decide which, with a failing test first. Also, graph.Edge drops the method receiver (cleanFuncName), so same-named methods in one package (e.g. storage KnowledgeEntry.Validate vs KnowledgeListFilters.Validate) are indistinguishable; carry the receiver and match on it. | No Go edge is attached to an arbitrarily chosen candidate, and the change in Go edge counts on ProjectLens itself is recorded. |

## Planned Tasks

| Priority | Task | Status | Next Action | Done When |
|---|---|---|---|---|
| `P1` | Cross-service dependency edges (REST, gRPC/`.proto`, queues, OpenAPI clients) — spec 2 | Planned | Write the Spec Kit spec after 001 lands; it depends on 001 and may split by transport. | Agents can see which service calls which endpoint, RPC, or queue across C#, Python, and Go services, with trust labels. |
| `P2` | Go import edges are nearly all dropped (the package name is looked up as a symbol) | Planned | Resolve `imports` targets to packages instead of symbols, or stop emitting them; confirm with a test on ProjectLens itself. | Go `imports` edges either resolve correctly or are deliberately not produced, with docs matching. |
| `P2` | Re-anchor knowledge edges to new symbol ids by `scip_symbol` after reindex (anchors dangle when a file changes) | Planned | Design how a reindex re-points `knowledge_about` edges whose symbol row was replaced; orphan-edge cleanup currently keeps them dangling on purpose. | A knowledge entry anchored to a symbol still resolves after its file is edited and reindexed. |
| `P2` | Integration tests write fixture rows into the `public` schema and never clean them up | Planned | Move integration tests to per-test scratch schemas (`MigrateInSchema`) dropped at the end. | Running `make test-int` twice leaves no fixture rows behind and tests do not depend on leftover state. |

## Recently Done

| Priority | Task | Status | Evidence |
|---|---|---|---|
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
4. Active: C# and Python indexing (spec 001), then the Go `matchSymbol` fix,
   then cross-service dependency edges (spec 2).

## Planning Boundary

This file is a priority tracker, not a full implementation plan. Each `P1`
task should get its own design/spec or implementation plan before coding starts
when it touches schema, auth, API pagination, privacy, storage, retrieval, or
agent-facing contracts.
