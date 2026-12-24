# Implementation Plan: SQL Tables Through EF Core Models

**Branch**: `014-efcore-model-tables` | **Date**: 2026-12-24 | **Spec**: [spec.md](spec.md)

**Input**: Feature specification from `/specs/014-efcore-model-tables/spec.md`

## Summary

A second ORM reader beside the Django one. It finds a member's EF Core contexts, takes the table of
each entity from the generated snapshot or from the mapping code, and follows contexts, sets, queries
and rows through each function to say what it reads and writes. It works on a light copy of the
syntax tree of the few files that can reach a context, so no fact other features use changes. Its
result joins Django's in spec 013's index step; storage, joins and answers stay as they are.

## Technical Context

**Language/Version**: Go 1.26

**Primary Dependencies**: existing only (tree-sitter C# in `lens`, pgx v5, mcp-go)

**Storage**: PostgreSQL, the tables of migration 017; no new migration ([data-model.md](data-model.md))

**Testing**: `go test` table tests on C# source text; `//go:build integration` with `internal/testdb`;
bitwarden-server, eShop, eShopSupport and the Aspire samples for measurement only

**Target Platform**: macOS and Linux; `lens-mcp` and `lens-tui` build with `CGO_ENABLED=0`

**Project Type**: CLI plus MCP server (single Go module)

**Performance Goals**: full code index of bitwarden-server at most 10% over `main` (SC-007)

**Constraints**: no cgo in `internal/dataaccess/...` or `internal/mcpserver`; `syntax.FileResult`
and both extractors' output unchanged (FR-023)

**Scale/Scope**: about 100 entities and 2,000 accesses per member; 5,000 C# files, of which a few
hundred can reach a context

## Constitution Check

| Principle | Check | Status |
|---|---|---|
| I. Read-only target | Source text only; no build, no EF Core tool is run | Pass |
| II. Operator-chosen models | No model, no egress | Pass |
| III. Typed graph | Same nodes and `orm` edges with both trust axes as spec 013 | Pass |
| IV. Test-first | Every behaviour task starts with a failing test | Pass |
| V. Append-only storage | No schema change | Pass |
| VI. One home per topic | operations (payloads, status), internals (rules), skill | Pass |
| VII. Simplicity | One new package, justified below | Pass |
| VIII. Agent contracts | No new key; new values of open fields, documented | Pass |

Post-design re-check: unchanged.

## Project Structure

### Documentation (this feature)

```text
specs/014-efcore-model-tables/
├── spec.md  plan.md  research.md  data-model.md  quickstart.md  tasks.md
├── contracts/mcp-tools.md
└── checklists/requirements.md
```

### Source Code (repository root)

```text
internal/syntax/tree.go                    # Node: a light syntax tree, no cgo (new)
internal/syntax/csharp/tree.go             # source text to Node (new)
internal/dataaccess/efcore/efcore.go       # entry point, options, result (new)
internal/dataaccess/efcore/types.go        # C# types of a member, names to types (new)
internal/dataaccess/efcore/contexts.go     # contexts, their sets, Identity (new)
internal/dataaccess/efcore/snapshot.go     # model snapshots (new)
internal/dataaccess/efcore/mapping.go      # mapping code (new)
internal/dataaccess/efcore/files.go        # which files can reach a context (new)
internal/dataaccess/efcore/values.go       # contexts, queries, rows as values (new)
internal/dataaccess/efcore/eval.go         # walks a function (new)
internal/dataaccess/efcore/calls.go        # what each call does (new)
internal/dataaccess/orm.go                 # merge of two results, shared reasons
internal/indexer/modeltables.go            # runs both readers, snapshot digest
internal/indexer/indexer.go                # hands over the census; no-change path
internal/storage/modeltables.go            # facts version 2, digest
internal/mcpserver/{tools,types,data}.go   # texts that name only Django
docs/{operations,internals,architecture,tasks}.md  CLAUDE.md
agent/skills/use-projectlens/SKILL.md
```

**Structure Decision**: `internal/dataaccess/efcore` is a package of its own. The Django reader is
built on Python names, imports and class linearisation; the two share only the result types, and
`internal/dataaccess` already holds 13 files of two recognisers.

## Complexity Tracking

| Addition | Why needed | Simpler alternative rejected because |
|---|---|---|
| A second parse of some C# files into a tree | Lambdas, query expressions, generic and attribute arguments, scopes | Ten additions to the flat facts, which have one scope per function (every lambda parameter `x` would be one name) and feed specs 003, 004, 005, 011 and 012 |
| Package `internal/dataaccess/efcore` | See Structure Decision | One package with two unrelated name resolvers |
