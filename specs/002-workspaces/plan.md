# Implementation Plan: Workspaces

**Branch**: `002-workspaces` | **Date**: 2026-11-29 | **Spec**: [spec.md](spec.md)

**Input**: Feature specification from `specs/002-workspaces/spec.md`, plus section 2 of the spec
input (plan notes). The departures from that input are listed under "Rulings" below.

## Summary

This feature makes the workspace, a named group of local git repositories, the unit that
ProjectLens indexes and serves. It is a deliberate breaking release, `v0.1.0-alpha`.

- **Storage.** Each member repository keeps its own isolated Postgres schema (`ws_<w>__<r>`). A
  catalog schema per workspace (`ws_<w>`) holds:
  - the observed membership,
  - workspace runs,
  - workspace-wide knowledge.
- **CLI.** `lens` indexes every member, or one member, continuing past failures. New
  `lens workspace {init,sync,list,prune}` commands manage membership.
- **MCP server.** `lens-mcp` serves `/{ws}/{repo}/mcp`, where the repository is the home member,
  and `/{ws}/mcp`, which has no home.
  - Every tool takes `repo`: omitted for the home member, a slug for one member, or `"*"` for all
    members.
  - Fan-out tools merge results by score, with per-member counts and truncation reported.
  - Single-member tools work against any named member.
- **Removals.**
  - legacy `public`/no-registry modes
  - `configs/projects.yaml`
  - the `--project`/`--projects`/`--config`/`--repo <path>` flags
  - the Dockerfile and the app containers
- **Rename.** `search_go_context` becomes `search_code`.

## Technical Context

**Language/Version**: Go (toolchain per `go.mod`)

**Primary Dependencies**:
- pgx/v5 (pgxpool)
- mark3labs/mcp-go
- cobra
- gopkg.in/yaml.v3
- bmatcuk/doublestar/v4 (already a dependency)
- bubbletea (TUI)

No new modules.

**Storage**: PostgreSQL 16 + pgvector.
- One schema per member, plus one catalog schema per workspace.
- The existing migration chain `migrations/001…010` runs unchanged in every schema.
- `migrations/catalog/c001_catalog` adds the catalog-only tables.

**Testing**:
- `go test` (unit)
- `//go:build integration` against the compose Postgres
- `//go:build smoke` end-to-end with a fake Ollama
- key-set contract tests in `internal/mcpserver/types_test.go` and `cmd/lens`

**Target Platform**: macOS / Linux host. Docker is used for Postgres only.

**Project Type**: CLI + MCP HTTP server + TUI (a single Go module).

**Performance Goals**: SC-008. On 20 members × 500 files, an all-members name lookup takes under
2 s and an all-members semantic search under 5 s.

**Constraints**:
- At most about 44 Postgres connections at 20 members (R5).
- Read-only on every member repository.
- Local only.
- `lens-mcp` and `lens-tui` stay `CGO_ENABLED=0`.

**Scale/Scope**: the primary user has 15 repos of 100–500 files; the design target is 20 × 500.

## Constitution Check

*GATE: checked before Phase 0, and again after Phase 1 design (result: PASS both times).*

| Principle | Status | How |
|---|---|---|
| I. Read-only target | PASS | Discovery stats directories, and git calls are read-only (`rev-parse`, `status`, `log`). `lens agent` still writes only excluded, personal wiring. |
| II. Local-first, injected providers | PASS | Same Ollama embedder, now built once per workspace (`memoEmbedder` wraps it). No egress, no credentials; `database_url` stays in the registry or env as today. |
| III. Typed graph | PASS | No new edge producers. Workspace knowledge anchors to member objects through a catalog table, because edge ids are per schema (R11). This is a typed link, not flat text. The cross-repo edge table is spec 3. |
| IV. Test-first | PASS (enforced in tasks) | Each task starts with a failing unit, integration or smoke test. Key-set tests pin the new payloads. |
| V. Append-only, safe storage | PASS | Repo migrations are untouched. The catalog chain is new and append-only. Every schema name is derived, then validated by `projects.ValidateStorageSchema`, checked against the 63-byte limit, and quoted with `pgx.Identifier{}.Sanitize()`. Prune uses `DROP SCHEMA <sanitized> CASCADE` only for a `missing` member whose schema name comes from the catalog row and re-validates. |
| VI. One canonical home | PASS (enforced in tasks) | README, architecture, internals, operations, AGENT_SETUP, SKILL.md, CLAUDE.md and tasks.md are updated in the same PR. |
| VII. Simplicity | PASS, with one tracked item | New code lives in internal packages, with no globals and wrapped errors. The TUI still launches CLI jobs. Per-member pools reuse all storage code unchanged (R5). The tracked item is below. |
| VIII. Agent-facing contracts | PASS (deliberate break) | MCP endpoints, tools and payloads, CLI flags, `--json`, and skills all break together. The same PR updates `docs/operations.md`, `agent/skills/use-projectlens/SKILL.md` and `docs/AGENT_SETUP.md`. Key-set tests pin the new shapes. |

## Project Structure

### Documentation (this feature)

```text
specs/002-workspaces/
├── plan.md
├── research.md          # R1–R22 decisions
├── data-model.md
├── quickstart.md
├── contracts/
│   ├── registry.md      # configs/workspaces.yaml
│   ├── mcp-tools.md     # endpoints, repo arg, payloads
│   └── cli.md           # flags, commands, --json, exit codes
└── tasks.md             # /speckit-tasks
```

### Source Code (repository root)

```text
internal/workspace/            NEW: registry (workspaces.yaml), validation, schema naming,
  registry.go                    discovery, old-format rejection, runtime (catalog + member
  discover.go                    pools), sync and prune
  schema.go
  runtime.go
  sync.go
  *_test.go, testdata/
internal/projects/             identifier.go only (registry.go and runtime.go deleted)
internal/storage/
  db.go                        ConnectScoped gains PoolOptions
  catalog.go                   NEW: repos, workspace_runs, knowledge_member_anchors queries
migrations/catalog/            NEW: c001_catalog.{up,down}.sql
internal/mcpserver/
  member.go                    NEW: per-member state (was the Server fields) + payload funcs
  workspace.go                 NEW: Workspace, Handler(home), repo resolution
  fanout.go                    NEW: bounded fan-out, merge, ScopeReport
  memo_embedder.go             NEW
  handlers.go                  refactored into member payload funcs + text renderers
  knowledge_handlers.go        scope repo|workspace; catalog anchors
  tools.go, knowledge_tools.go repo/scope params; search_code rename
  types.go                     repo, ScopeReport, AmbiguousMemberPayload, MemberStatus, …
  server.go                    hooks/logging per workspace; version constant
  not_ready.go                 hint uses --workspace
cmd/lens-mcp/main.go           registry → mount every workspace; legacy mode removed
cmd/lens/
  main.go                      root flags; commands use workspace scope
  scope.go                     NEW: replaces projectctx.go (member resolution, multi-member runner)
  workspace_cmd.go             NEW: init/sync/list/prune (replaces projects_cmd.go)
  lock.go                      per-member lock inside the runner
  agent.go                     --workspace/--repo
internal/agentsetup/resolve.go workspace registry lookup → /{ws}/{repo}/mcp
cmd/lens-tui/main.go, internal/tui/jobs/{spec,build}.go   WORKSPACE/REPO, child flags
internal/smoketest/            three-repo workspace scenario
configs/workspaces.example.yaml NEW (projects.example.yaml deleted)
docker/docker-compose.yml      postgres only; docker/Dockerfile and .dockerignore deleted
Makefile, .github/workflows/ci.yml, docs/*, README.md, CLAUDE.md, agent/**
```

**Structure Decision**: a single Go module, as today. The new `internal/workspace` package
replaces the registry and runtime half of `internal/projects`.

## Phase Outline (for /speckit-tasks)

1. **Foundation** (blocks every story):
   - `internal/workspace` registry, validation, schema naming, discovery and old-format rejection;
   - `ConnectScoped` PoolOptions;
   - catalog migration and storage queries;
   - workspace runtime open/close;
   - sync.
2. **US1** (P1): CLI scope model, the multi-member runner with workspace runs, `migrate`, index
   commands, `workspace init/sync/list`, the example registry, the Makefile, and SC-007 parity.
3. **US2** (P1): the mcpserver member/workspace split, the `repo` argument, fan-out and merge, the
   R9 single-member probe, the `search_code` rename, `lens-mcp` mounts, and the key-set tests.
4. **US3** (P2): `MemberStatus` and staleness in `index_status`, and `lens status --json`.
5. **US4** (P2): knowledge scope repo|workspace, catalog anchors, scoped search, and CLI
   `--scope workspace`.
6. **US5** (P3): `workspace prune`; sync reports missing members; the server's restart-needed
   message.
7. **US6** (P3): agent setup resolution, TUI WORKSPACE/REPO, and the old-format error surfaced
   in every binary.
8. **Polish**:
   - Docker removal, CI and Makefile;
   - docs, skills, CLAUDE.md and tasks.md;
   - the smoke rewrite (SC-001..SC-007, SC-009);
   - the perf test (SC-008);
   - the version constant.

## Rulings (my calls; departures from the spec input are marked ⚑)

- ⚑ **R5:** per-member small pools instead of one shared pool with `SET LOCAL search_path`.
  Every storage function stays unchanged, and connections stay at about 44 or fewer.
- ⚑ **R2:** schemas are `ws_<w>__<r>`, not `<w>__<r>`, because a slug may start with a digit.
  `mcp` is a reserved repository slug, and `__` is banned in slugs.
- **R1:** relative paths in the registry resolve against the registry file's directory.
- **R4:** membership lives in the catalog. Migrate and the index commands run sync implicitly.
- **R9:** with no home, single-member tools probe every member and use the existing `not_found`
  signal.
- **R13:** staleness keeps today's "any uncommitted change" dirty check.
- **R14:** read commands default to the member that contains the current directory.
- **R16:** integration tests keep using `public` through `storage.Connect`/`Migrate` (a
  follow-up). Superseded: integration tests now use per-test scratch schemas via `internal/testdb` (see `docs/history/superpowers/specs/2026-12-01-test-scratch-schemas-design.md`).
- **R21:** the TUI picks its workspace and member at start-up from env or the current directory.
  An in-TUI picker is a follow-up.

## Complexity Tracking

| Item | Why Needed | Simpler Alternative Rejected Because |
|---|---|---|
| Two-layer mcpserver (`member` + `Workspace`) | Fan-out, merge and scope resolution need structured payloads from each member. | Keeping one `Server` per member and merging `CallToolResult` text cannot merge by score or report counts. |
| Catalog runs the full repository migration chain | Workspace knowledge reuses every existing knowledge function and table. | A catalog-specific knowledge schema would duplicate migrations and code. |
