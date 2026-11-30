# Implementation Plan: Shared Data Containers

**Branch**: `003-shared-data-containers` | **Date**: 2026-11-30 | **Spec**: [spec.md](spec.md)

**Input**: Feature specification from `specs/003-shared-data-containers/spec.md`

## Summary

Show who reads and writes each declared data container across a workspace.

- **Facts:** the C# and Python extractors additionally emit call expressions (receiver chain
  and arguments), simple local assignments and class-body string constants (research R1–R3).
- **Recognition:** a new pure-Go package `internal/dataaccess` compiles the workspace's
  `datastore.data` declaration and turns facts into data nodes and access edges: declared
  access methods, container objects with SDK methods (built-in Cosmos defaults, any other kind
  declared), literal SDK calls, references, and inferred helper hops up to 3 (R7, R8, R11).
- **Storage:** migration 011 generalises `datastore_tables` into the one data-node table
  (database, catalog key, origin) and adds `data_catalog_values` and the `data_access`
  provenance. Edges reuse `reads_table`/`writes_table` and add `references_table` (R4, R5).
- **Workspace:** catalog values map at query time, so re-indexing the catalog's member alone
  updates every consumer (R6).
- **MCP:** `get_table_context` becomes `get_data_context`; new `list_data_containers`;
  `get_symbol_context` gains `data_access`; `index_status` gains `data` (R13).

## Technical Context

**Language/Version**: Go 1.26.1

**Primary Dependencies**: existing only: pgx/v5, mark3labs/mcp-go, go-tree-sitter (C#, Python
grammars), doublestar/v4, yaml.v3. No new dependency.

**Storage**: PostgreSQL 16 + pgvector. Migration `011_data_access` on every member schema
([data-model.md](data-model.md)).

**Testing**: unit (`go test ./...`: extractor facts, declaration validation, recogniser rules,
payload key sets); integration (`//go:build integration`: migration, storage, indexer data
step, workspace query merge); smoke (`//go:build smoke`: three-member fixture
`testdata/data-workspace/` through MCP).

**Target Platform**: macOS and Linux developer machines; CI ubuntu-latest.

**Project Type**: CLI, indexer and MCP server (single Go module, `internal/` packages).

**Performance Goals**: no declaration → no extra work beyond fact collection in the existing
walk; with a declaration ≤ 15% longer code stage (SC-005).

**Constraints**: source only; read-only members; `lens-mcp`/`lens-tui` stay `CGO_ENABLED=0`
(`internal/dataaccess` imports no tree-sitter package); generic names in everything
committed.

**Scale/Scope**: workspaces of several repositories, thousands of C#/Python files, tens of
containers.

## Constitution Check

*GATE: Must pass before Phase 0 research. Re-checked after Phase 1 design.*

| Principle | Status | How |
|---|---|---|
| I. Read-only target | ✅ | Recognition reads parsed facts only. |
| II. Local-first | ✅ | No provider change; nothing leaves the machine; no credentials. |
| III. Typed graph | ✅ | Data nodes in `datastore_tables`; typed edges with `provenance='data_access'` and `confidence_class`; migration 011 extends the provenance CHECK in the same migration. |
| IV. Test-first | ✅ | tasks.md puts a failing test before each implementation step. |
| V. Append-only, safe storage | ✅ | New migration 011 only; batch inserts reuse `InsertEdges`; schema quoting unchanged. |
| VI. One canonical home | ✅ | `docs/operations.md` (config, MCP), `docs/internals.md` (pipeline, storage), `docs/architecture.md` (data layer line), skill, `CLAUDE.md` design decision, `docs/tasks.md` rows. |
| VII. Simplicity | ⚠️ justified | One new package (`internal/dataaccess`) and new extractor facts. See Complexity Tracking. |
| VIII. Agent contracts | ✅ deliberate break | `get_table_context` removed for `get_data_context` (pre-v1, no alias); additive fields elsewhere. Docs, skill and key-set tests in the same PR. |

**Post-design re-check (after Phase 1):** still passing; no new violations.

## Project Structure

### Documentation (this feature)

```text
specs/003-shared-data-containers/
├── plan.md  research.md  data-model.md  quickstart.md
├── contracts/{config.md, mcp-tools.md}
└── tasks.md            # /speckit-tasks
```

### Source Code (repository root)

```text
migrations/011_data_access.{up,down}.sql
internal/config/data.go                 # DataDeclaration, strict decode, validation
internal/workspace/registry.go          # member config must not carry datastore.data
internal/syntax/syntax.go               # Expr, Call, Assign, Constant on FileResult
internal/syntax/{python,csharp}/extractor.go   # emit facts
internal/dataaccess/                    # compile declaration, Recognise, Cosmos defaults
internal/storage/datastore.go, dataaccess.go   # node upsert, catalog values, data edges, queries
internal/datastore/indexer.go           # unchanged behaviour; adapts to the new unique key
internal/indexer/indexer.go             # data-access step (also on the no-op path)
internal/mcpserver/{tools,workspace,handlers,types,status}.go
internal/smoketest/data_smoke_test.go
testdata/data-workspace/{shop-lib,orders-svc,billing-svc,index.yaml}
cmd/lens/main.go                        # provenance table rows; config errors stop index
docs/..., agent/skills/use-projectlens/SKILL.md, CLAUDE.md, configs/workspaces.example.yaml
```

**Structure Decision**: follow the existing layout: extraction in `internal/syntax`, a pure-Go
domain package beside `internal/syntax/resolve`, storage in `internal/storage`, wiring in the
indexer and MCP server.

## Review Focus

1. A catalog member used as a dict key or in a comparison outside any call (catalog's own
   partition-key dict excluded, elsewhere a reference only when inside a call argument or
   assignment) — no read/write is invented.
2. Two access classes declaring the same method name, receiver unresolved → ambiguous, never
   the first class.
3. A declaration with no `stores` entry for a non-Cosmos kind and methods only on access
   classes → still works.
4. A member re-indexed with the declaration removed → its `data_access` edges disappear.
5. Python `from pkg import Containers as C` and C# nested catalog class
   `Outer.ContainerNames.Users` resolve to the declared catalog.

## Complexity Tracking

| Violation | Why Needed | Simpler Alternative Rejected Because |
|---|---|---|
| New package `internal/dataaccess` | Recognition is store- and declaration-specific logic that must stay pure Go and testable without cgo. | Putting it in the extractors drags declaration knowledge into cgo code and every new store would edit both extractors. |
| Extractor facts (`Calls`, `Assigns`, `Constants`) | Receivers, argument positions and aliases are invisible in today's `Reference`. | A second parse pass doubles parse time (SC-005). |
