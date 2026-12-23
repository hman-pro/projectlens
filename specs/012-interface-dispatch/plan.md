# Implementation Plan: Interface and Abstract-Base Dispatch

**Branch**: `012-interface-dispatch` | **Date**: 2026-12-23 | **Spec**: [spec.md](spec.md)

**Input**: Feature specification from `/specs/012-interface-dispatch/spec.md`

## Summary

The resolver stops name-matching a call on a declared interface or abstract type. It stores the edge
to the abstract method and a `dispatch_calls` row with the declared type, and every base reference
goes into `type_bases`, those leaving the project included. `lens-mcp` loads the hierarchy of all
members, caches it, and works out the implementations when a tool answers, in a new cgo-free package
`internal/dispatch`. Symbol context lists dispatched callers (same member) and callees (any member).
The data join walks through certain dispatches and reports uncertain ones as unresolved calls.
Today's name-matched candidates are kept beside the new facts for the HTTP features, so their
answers do not change.

## Technical Context

**Language/Version**: Go 1.26

**Primary Dependencies**: existing only (tree-sitter C#/Python in `lens`, pgx v5, mcp-go)

**Storage**: PostgreSQL, member migration `016_interface_dispatch` ([data-model.md](data-model.md))

**Testing**: `go test` table tests; `//go:build integration` with `internal/testdb`; public
benchmark `bench/eval-http-oss`

**Target Platform**: macOS and Linux; `lens-mcp` and `lens-tui` build with `CGO_ENABLED=0`

**Project Type**: CLI plus MCP server (single Go module)

**Performance Goals**: answer times within 1.5x of `main` (SC-006)

**Constraints**: no cgo in `internal/dispatch`, `internal/datalink`, `internal/mcpserver`; no
row id leaves its member; Go paths unchanged

**Scale/Scope**: about 10k types and 50k calls per member; tens of members

## Constitution Check

| Principle | Check | Status |
|---|---|---|
| I. Read-only target | Facts come from the existing parse | Pass |
| II. Operator-chosen models | No model, no egress | Pass |
| III. Typed graph | Member facts in typed member tables, edges in `edges`. Dispatch is computed per answer and not stored, so no catalog table or CHECK change | Pass |
| IV. Test-first | Each task pair starts with a failing test | Pass |
| V. Append-only storage | New migration 016; COPY in chunks | Pass |
| VI. One home per topic | operations (payloads, log line), internals (rules, storage), skill | Pass |
| VII. Simplicity | One new package; one walk replaces `Callers` | Pass |
| VIII. Agent contracts | Additive keys with key-set tests | Pass |

Post-design re-check: unchanged.

## Project Structure

### Documentation (this feature)

```text
specs/012-interface-dispatch/
├── spec.md  plan.md  research.md  data-model.md  quickstart.md  tasks.md
├── contracts/mcp-tools.md
└── checklists/requirements.md
```

### Source Code (repository root)

```text
migrations/016_interface_dispatch.{up,down}.sql
internal/parser/parser.go                  # Symbol.ExplicitInterface
internal/syntax/csharp/extractor.go        # explicit implementations
internal/syntax/resolve/dispatch.go        # base facts, abstract calls, targets (new)
internal/syntax/resolve/{resolve,bindings,outbound,params,stats}.go
internal/storage/dispatch.go               # facts read and write (new)
internal/storage/{symbols,edges,datalinks}.go
internal/indexer/dispatch.go               # facts step (new)
internal/indexer/{indexer,data}.go
internal/dispatch/                         # hierarchy and implementations, pure Go (new)
internal/datalink/{link,hops,unresolved,merge}.go
internal/mcpserver/dispatch.go             # cache, fetches, symbol-context walk (new)
internal/mcpserver/{handlers,datalinks,data,types,workspace}.go
docs/{operations,internals,architecture,tasks}.md  agent/skills/use-projectlens/SKILL.md
```

**Structure Decision**: existing single-module layout; dispatch logic is one pure package so unit
tests need no database and `lens-mcp` stays free of cgo.

## Complexity Tracking

No violations.
