# Implementation Plan: SQL Tables Through Generic Repositories Used Without a Subclass

**Branch**: `016-efcore-open-repositories` | **Date**: 2026-12-24 | **Spec**: [spec.md](spec.md)

**Input**: Feature specification from `/specs/016-efcore-open-repositories/spec.md`

## Summary

A call on an object whose declared type is a generic type of the member (`IRepository<Order>`) is
evaluated by walking the body of the function it leads to, with the class's type parameters bound to the
type arguments of the use. What that body does to the entity's sets becomes the caller's access, at the
caller's line and with the function in `via`; what it returns goes on in the caller. The class behind an
interface comes from the registrations in the source, else from the classes that implement it. The files
that name a generic repository join those the reader walks.

## Technical Context

**Language/Version**: Go 1.26

**Primary Dependencies**: existing only (tree-sitter C# in `lens`, pgx v5, mcp-go)

**Storage**: PostgreSQL, the tables of migration 017, unchanged; facts version 4 ([data-model.md](data-model.md))

**Testing**: `go test` table tests on C# source text; `//go:build integration` with `internal/testdb`;
SimplCommerce and the four codebases of spec 014 for measurement only

**Target Platform**: macOS and Linux; `lens-mcp` and `lens-tui` build with `CGO_ENABLED=0`

**Project Type**: CLI plus MCP server (single Go module)

**Performance Goals**: full code index at most 5% (bitwarden-server) and 10% (SimplCommerce) over `main` (SC-007)

**Constraints**: no cgo in `internal/dataaccess/...` or `internal/mcpserver`; accesses found today keep
table, direction and trust (FR-013); answers change additively (FR-015)

**Scale/Scope**: about 500 uses of one or two repository classes; thousands of uses and dozens of
implementations must stay cheap

## Constitution Check

| Principle | Check | Status |
|---|---|---|
| I. Read-only target | Source text only | Pass |
| II. Operator-chosen models | No model, no egress | Pass |
| III. Typed graph | Same nodes and `orm` edges with both trust axes | Pass |
| IV. Test-first | Every behaviour task starts with a failing test | Pass |
| V. Append-only storage | No schema change; facts version 4 | Pass |
| VI. One home per topic | operations (what is listed), internals (rules), skill | Pass |
| VII. Simplicity | Two new files in an existing package, no new layer | Pass |
| VIII. Agent contracts | No new key; more lines, documented and pinned by tests | Pass |

Post-design re-check: unchanged.

## Project Structure

### Documentation (this feature)

```text
specs/016-efcore-open-repositories/
├── spec.md  plan.md  research.md  data-model.md  quickstart.md  tasks.md
├── contracts/mcp-tools.md
└── checklists/requirements.md
```

### Source Code (repository root)

```text
internal/dataaccess/efcore/uses.go         # naming uses: the walk of a repository function for its caller (new)
internal/dataaccess/efcore/implement.go    # registrations, and the classes behind an interface (new)
internal/dataaccess/efcore/types.go        # binding "by a use", the arguments a use names on an instance
internal/dataaccess/efcore/{calls,eval}.go # hand calls, properties and indexers to uses.go; the written type of a local wins
internal/dataaccess/efcore/files.go        # files that name a generic repository are walked
internal/dataaccess/efcore/closings.go     # what still counts as generic_entity
internal/dataaccess/efcore/{efcore,values}.go  # accesses of a use: once per place and reason
internal/storage/modeltables.go            # facts version 4
internal/mcpserver/tools.go                # tool description
testdata/efcore-workspace/desk-svc         # an open-generic registration and its uses
docs/{operations,internals,tasks}.md  CLAUDE.md
agent/skills/use-projectlens/SKILL.md
```

**Structure Decision**: the feature stays inside the `efcore` package. Storage and answers already carry `via`.

## Complexity Tracking

No violation.
