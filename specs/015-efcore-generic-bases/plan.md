# Implementation Plan: SQL Tables Through Generic Base Classes

**Branch**: `015-efcore-generic-bases` | **Date**: 2026-12-24 | **Spec**: [spec.md](spec.md)

**Input**: Feature specification from `/specs/015-efcore-generic-bases/spec.md`

## Summary

The EF Core reader already binds the type arguments of a base class, but marks what it binds and
refuses to attach it. The mark now says how a type parameter was bound: by a reference from outside
(still refused), by inheritance of the class being walked (attached, `inferred`), or by the closing
class of the walk (a base function). Each base function is evaluated once more per closing class, with
the parameters bound, after the normal walk. The names of the closing classes travel as an edge
property to a new answer field `for_classes[]`.

## Technical Context

**Language/Version**: Go 1.26

**Primary Dependencies**: existing only (tree-sitter C# in `lens`, pgx v5, mcp-go)

**Storage**: PostgreSQL, the tables of migration 017; one new edge property, no migration
([data-model.md](data-model.md))

**Testing**: `go test` table tests on C# source text; `//go:build integration` with `internal/testdb`;
bitwarden-server and SimplCommerce (plus the other three codebases of spec 014 for SC-005) for
measurement only

**Target Platform**: macOS and Linux; `lens-mcp` and `lens-tui` build with `CGO_ENABLED=0`

**Project Type**: CLI plus MCP server (single Go module)

**Performance Goals**: full code index of bitwarden-server at most 5% over `main` (SC-007)

**Constraints**: no cgo in `internal/dataaccess/...` or `internal/mcpserver`; answers change additively
(FR-011); accesses found today keep table, direction and trust (FR-013)

**Scale/Scope**: about 50 closing classes per base and 5 to 10 base functions; hundreds of closing
classes must stay cheap

## Constitution Check

| Principle | Check | Status |
|---|---|---|
| I. Read-only target | Source text only | Pass |
| II. Operator-chosen models | No model, no egress | Pass |
| III. Typed graph | Same nodes and `orm` edges with both trust axes; one more property | Pass |
| IV. Test-first | Every behaviour task starts with a failing test | Pass |
| V. Append-only storage | No schema change; facts version 3 | Pass |
| VI. One home per topic | operations (payloads, reasons), internals (rules), skill | Pass |
| VII. Simplicity | One new file in an existing package, no new layer | Pass |
| VIII. Agent contracts | Two additive keys, documented and pinned by tests; one list gets a cap (below) | Pass |

Post-design re-check: unchanged. The cap of 200 on `data_access[]` is new for functions with more
containers than that; such an answer now says how many there are.

## Project Structure

### Documentation (this feature)

```text
specs/015-efcore-generic-bases/
├── spec.md  plan.md  research.md  data-model.md  quickstart.md  tasks.md
├── contracts/mcp-tools.md
└── checklists/requirements.md
```

### Source Code (repository root)

```text
internal/dataaccess/efcore/types.go        # how a type parameter was bound, instance.self
internal/dataaccess/efcore/values.go       # the binding and the parameter on values and accesses
internal/dataaccess/efcore/eval.go         # inherited sets, stored sets, calls through base
internal/dataaccess/efcore/calls.go        # Set<T>(), overload scores, calls through base
internal/dataaccess/efcore/files.go        # one walk of a function, used by both passes
internal/dataaccess/efcore/closings.go     # closing classes, overrides, the second pass (new)
internal/dataaccess/efcore/efcore.go       # attach returns its accesses; counting of gaps
internal/dataaccess/orm.go                 # TableAccess.For
internal/indexer/modeltables.go            # merge of For, edge property
internal/storage/modeltables.go            # facts version 3
internal/mcpserver/{data,handlers,types,tools}.go   # for_classes, the cap
testdata/efcore-workspace/desk-svc         # base functions, an override, an empty closing class
docs/{operations,internals,tasks}.md  CLAUDE.md
agent/skills/use-projectlens/SKILL.md
```

**Structure Decision**: the second pass is one file of the existing package. It shares the walker, the
type lookup and `attach` with spec 014; nothing outside the package learns about closing classes except
through `TableAccess.For`.

## Complexity Tracking

No violation.
