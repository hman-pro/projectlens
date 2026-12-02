# Implementation Plan: Cross-Repository Data Consumers

**Branch**: `004-cross-repo-data-consumers` | **Date**: 2026-12-02 | **Spec**: [spec.md](spec.md)

**Input**: Feature specification from `specs/004-cross-repo-data-consumers/spec.md`

## Summary

List the consumers that reach a shared data container only through a helper defined in another
project (another repository of the workspace, or another project of the same repository). The
resolver, which never crosses a project, additionally records each call it leaves external as an
*outbound call* named by qualified target (research R2), and each Python package's re-exports
(R3). The data step stores them per member and marks data-excluded definitions (R4).
`get_data_context`, `list_data_containers` and `get_symbol_context` link outbound calls to
library helpers when they answer, in a new pure-Go `internal/datalink` package, across the
members' schemas (R1, R5). Linked lines are `inferred`, name the helper (`via`, `via_scip`), the
library function called (`calls`), the helper's repository (`via_repo`) and hops, within spec
003's 3-hop budget counted in total (R6). Calls with several candidates are listed as
`unresolved_calls`, never attributed (R7).

## Technical Context

**Language/Version**: Go (version in `go.mod`)

**Primary Dependencies**: pgx v5 pools; tree-sitter (C#, Python) via the existing extractors,
only inside `lens`; mcp-go server in `lens-mcp`

**Storage**: PostgreSQL, one schema per member; migration `013_data_links` adds
`outbound_calls`, `python_reexports` and `symbols.data_excluded`

**Testing**: `go test` unit tests (resolver facts, datalink rules); integration tests
(`//go:build integration`, `internal/testdb` scratch schemas) for storage, indexer and the MCP
join; `make smoke`; a `perf`-tagged generated-workspace check (R10)

**Target Platform**: macOS and Linux developer machines; CI on Linux

**Project Type**: CLI + MCP server (single Go module)

**Performance Goals**: ≤10% index-time growth on a declared workspace; `get_data_context` < 1 s
on a generated 5 × 500-function workspace (SC-004, SC-005)

**Constraints**: no cgo outside `internal/indexer` (`lens-mcp` builds with `CGO_ENABLED=0`, so
`internal/datalink` imports no extractor); nothing attached to a guess; re-index one member
keeps answers correct; in-project edges and answers unchanged, except `calls` edges on a
receiver bound to several types, which no longer pick one by name (FR-019)

**Scale/Scope**: workspaces of a handful of repositories, each up to tens of thousands of
symbols; outbound calls in the same order as call sites

## Constitution Check

*GATE: Must pass before Phase 0 research. Re-check after Phase 1 design.*

| Principle | Status | Notes |
|---|---|---|
| I. Read-only target repository | Pass | Indexer reads members; writes only member schemas. |
| II. Local-first, injected providers | Pass | No provider or egress change. |
| III. Typed graph | Pass | Linked lines are derived at query time from typed edges and typed outbound facts; no flat store. No new edge producer, so no CHECK change; `outbound_calls`/`python_reexports` are fact tables like `data_catalog_values`. |
| IV. Test-first | Pass | Every task starts from a failing test; fixture `expect:` lines drive the integration tests. |
| V. Append-only, safe storage | Pass | New migration 013; schema names via `ValidateStorageSchema` + `Sanitize()`; `COPY` for batches. |
| VI. One canonical home | Pass | `docs/operations.md` (MCP payload, metrics), `docs/internals.md` (tables, link step), use-projectlens skill, `docs/tasks.md`. |
| VII. Simplicity | Pass | Pure functions in `internal/datalink`; dependencies passed in; errors wrapped. |

Post-design re-check: Pass (no violations; Complexity Tracking empty).

## Project Structure

### Documentation (this feature)

```text
specs/004-cross-repo-data-consumers/
├── plan.md
├── research.md
├── data-model.md
├── quickstart.md
├── contracts/mcp-tools.md
└── tasks.md            # /speckit-tasks
```

### Source Code (repository root)

```text
migrations/013_data_links.{up,down}.sql      # outbound_calls, python_reexports, symbols.data_excluded
internal/syntax/resolve/
├── resolve.go          # ResolveLinks: same edges + Outbound + Reexport; calls edges carry line
└── outbound.go         # outbound target rules (R2), constructor locals, re-exports (R3)
internal/dataaccess/    # Excluded(): the definitions spec 003's exclude removes (R4)
internal/indexer/data.go            # store outbound calls, re-exports, data_excluded; metrics
internal/storage/datalinks.go       # replace/read outbound, re-exports, definitions, packages
internal/datalink/                  # pure-Go join (R5–R8): helpers, link, hops, merge, unresolved
internal/mcpserver/
├── data.go             # merge linked lines and unresolved calls into answers and lists
├── handlers.go         # get_symbol_context forward links (R8)
├── workspace.go        # extra fan-outs for outbound calls, re-exports, definitions, call walks
└── types.go            # DataLine/DataAccessHit/payload fields (contracts)
internal/smoketest/     # cross-repository scenario
testdata/data-workspace/            # new C# library member + consumers, re-exports, expect lines
docs/operations.md, docs/internals.md, agent/skills/use-projectlens/SKILL.md, docs/tasks.md
```

**Structure Decision**: extend the existing packages along spec 003's seams; the only new
package is `internal/datalink`, kept free of cgo so `lens-mcp` can import it.

## Complexity Tracking

No violations.
