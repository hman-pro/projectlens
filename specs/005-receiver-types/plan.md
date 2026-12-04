# Implementation Plan: Receiver Types from Declarations

**Branch**: `005-receiver-types` | **Date**: 2026-12-04 | **Spec**: [spec.md](spec.md)

**Input**: Feature specification from `specs/005-receiver-types/spec.md`

## Summary

Give a C#/Python call's receiver the type its declaration states, and use a receiver bound to one
type as one bound to several is used today. The extractors add the declared type to the binding
facts they already emit (research R1). The binder in `internal/syntax/resolve/bindings.go` keeps
declared types beside value types and picks per FR-004 (R2). The resolver's typed step applies
to one type as well as several, never falls back to name matching for a type outside the project,
and keeps today's answer for interface and abstract types and for outside types a project type
derives from (R3, R5, R6). The linker emits a typed way-3 row for declared receivers, with
today's row beside it as a fallback that the data-link join uses when the typed row lands on an
abstract method (R7). A new `symbols.abstract` flag and `outbound_calls.declared` column carry
what the join needs (migration 014). Indexing logs per-project typing counts, including the
residue still resolved by name (R8).

## Technical Context

**Language/Version**: Go (version in `go.mod`)

**Primary Dependencies**: pgx v5 pools; tree-sitter (C#, Python) via the existing extractors,
only inside `lens`

**Storage**: PostgreSQL, one schema per member; migration `014_receiver_types` adds
`symbols.abstract` and `outbound_calls.declared`

**Testing**: `go test` unit tests (extractor facts, binder, resolver, linker, datalink join);
the resolver fixture check (`internal/syntax/resolve/fixture_test.go`); integration tests
(`//go:build integration`, `internal/testdb` scratch schemas) for storage and the indexer;
`make smoke` over `testdata/data-workspace`; the existing benchmarks (`internal/syntax`
`BenchmarkExtractAndResolve3000*`, `TestSC006Budget`, `TestDataLinksPerf`)

**Target Platform**: macOS and Linux developer machines; CI on Linux

**Project Type**: CLI + MCP server (single Go module)

**Performance Goals**: ≤10% index-time growth on the existing benchmarks (SC-005)

**Constraints**: the resolve package stays pure Go (no extractor import); cgo stays in `lens`;
nothing attached to a guess; untyped receivers and Go unchanged (FR-009); no new agent-facing
field (FR-010); results independent of file and repository order (FR-011)

**Scale/Scope**: the same projects and workspaces as spec 004; facts grow by one string per
declaration

## Constitution Check

*GATE: Must pass before Phase 0 research. Re-check after Phase 1 design.*

| Principle | Status | Notes |
|---|---|---|
| I. Read-only target repository | Pass | Reads source only; no build, restore or type checker on the target. |
| II. Local-first, injected providers | Pass | No provider or egress change. |
| III. Typed graph | Pass | Same `calls` edges, provenance `syntax`, classes `inferred`/`ambiguous`; no new producer, so no CHECK change. |
| IV. Test-first | Pass | Each task starts from a failing extractor, binder, resolver, linker or join test; fixture `expect:` lines drive SC-003. |
| V. Append-only, safe storage | Pass | New migration 014 (two `ADD COLUMN ... DEFAULT false`); no schema-name splicing. |
| VI. One canonical home | Pass | `docs/internals.md` (resolution rules, typed receivers, tables), `docs/operations.md` (data-container ways in, diagnostic log), `docs/tasks.md`. No MCP payload change, so the use-projectlens skill is unchanged. |
| VII. Simplicity | Pass | Extends the existing binder; no second type pass (approach A). |

Post-design re-check: Pass (Complexity Tracking empty).

## Project Structure

### Documentation (this feature)

```text
specs/005-receiver-types/
├── plan.md
├── research.md
├── data-model.md
├── quickstart.md
├── contracts/diagnostics.md
└── tasks.md            # /speckit-tasks
```

### Source Code (repository root)

```text
migrations/014_receiver_types.{up,down}.sql   # symbols.abstract, outbound_calls.declared
internal/parser/parser.go                      # Symbol.Abstract
internal/syntax/syntax.go                      # Local.Type; Field.Type for declarations without a value
internal/syntax/csharp/extractor.go            # parameter, local, field, property types; primary ctor params; T?; type params; abstract
internal/syntax/python/extractor.go            # single annotations (params, locals, module level, class body, self.x); TypeVar; abstract
internal/syntax/resolve/
├── bindings.go         # bound.decl, effective types (FR-004), declared-type lookup (R4), primary-ctor scope
├── resolve.go          # typed step for one type (R3), outside / FR-008 rules (R5, R6), Stats (R8)
└── outbound.go         # way 3 for declared receivers + fallback row (R7)
internal/storage/       # write symbols.abstract, outbound_calls.declared; read them for the join
internal/datalink/      # drop a declared qualified row that lands only on abstract methods; it then pins nothing
internal/indexer/       # log the Stats per project (FR-013)
testdata/data-workspace/   # SC-003 consumers
internal/syntax/resolve/testdata/receiver-types/  # SC-001/002 fixture (or inline tests), see quickstart
```

**Structure Decision**: single Go module; all changes inside the existing syntax, resolve,
storage, datalink and indexer packages.

## Complexity Tracking

None.
