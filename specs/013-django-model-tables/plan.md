# Implementation Plan: SQL Tables Through Django Models

**Branch**: `013-django-model-tables` | **Date**: 2026-12-24 | **Spec**: [spec.md](spec.md)

**Input**: Feature specification from `/specs/013-django-model-tables/spec.md`

## Summary

A new recogniser in `internal/dataaccess` reads the existing Python parse, finds the Django models of
a member with their table names, and turns each manager chain and instance write into an access. A
new index step stores the tables as `datastore_tables` rows of origin `model` and the accesses as
edges of provenance `orm`, in every workspace, with or without a data declaration. A mapped table and
a migration table of one name are joined when a tool answers, so stage order does not matter.

## Technical Context

**Language/Version**: Go 1.26

**Primary Dependencies**: existing only (tree-sitter Python in `lens`, pgx v5, mcp-go)

**Storage**: PostgreSQL, member migration `017_model_tables` ([data-model.md](data-model.md))

**Testing**: `go test` table tests; `//go:build integration` with `internal/testdb`; Sentry for
measurement, never in the repository's tests

**Target Platform**: macOS and Linux; `lens-mcp` and `lens-tui` build with `CGO_ENABLED=0`

**Project Type**: CLI plus MCP server (single Go module)

**Performance Goals**: full code index of Sentry at most 10% over `main` (SC-007)

**Constraints**: no cgo in `internal/dataaccess` or `internal/mcpserver`; Go paths, declared
containers, HTTP value sets and dispatch unchanged; the extractor's `MaxExprDepth` stays 6

**Scale/Scope**: about 400 models and 6,000 accesses per member

## Constitution Check

| Principle | Check | Status |
|---|---|---|
| I. Read-only target | Facts come from the existing parse; no Django code is run | Pass |
| II. Operator-chosen models | No model, no egress | Pass |
| III. Typed graph | Tables are data nodes, accesses are member `edges` with both trust axes; provenance and origin CHECKs extended in the same migration | Pass |
| IV. Test-first | Every behaviour task starts with a failing test | Pass |
| V. Append-only storage | New migration 017; batched inserts | Pass |
| VI. One home per topic | operations (payloads, status), internals (rules, storage), skill | Pass |
| VII. Simplicity | No new package; the shared name resolver is reused | Pass |
| VIII. Agent contracts | Additive keys with key-set tests | Pass |

Post-design re-check: unchanged.

## Project Structure

### Documentation (this feature)

```text
specs/013-django-model-tables/
├── spec.md  plan.md  research.md  data-model.md  quickstart.md  tasks.md
├── contracts/mcp-tools.md
└── checklists/requirements.md
```

### Source Code (repository root)

```text
migrations/017_model_tables.{up,down}.sql
internal/syntax/syntax.go                  # Expr.Spine, Call.Inner, Local.From
internal/syntax/python/extractor.go        # the three facts
internal/dataaccess/orm.go                 # result types, entry point (new)
internal/dataaccess/django_models.go       # index, models, table names (new)
internal/dataaccess/django_classes.go      # classes, names through imports, method resolution (new)
internal/dataaccess/django_access.go       # scopes, manager lookup, chains, instance writes (new)
internal/dataaccess/django_continued.go    # query sets continued through a variable (new)
internal/dataaccess/django_managers.go     # project managers and query sets (new)
internal/dataaccess/django_methods.go      # what a project method returns and writes (new)
internal/storage/modeltables.go            # replace and read (new)
internal/indexer/modeltables.go            # index step (new)
internal/indexer/indexer.go
internal/mcpserver/data.go                 # join with migration tables, grouping by repo
internal/mcpserver/{handlers,datalinks,types}.go
internal/datalink/helpers.go               # orm lines never pass across
internal/workspace/status.go  cmd/lens/status.go
docs/{operations,internals,architecture,tasks}.md  AGENTS.md
agent/skills/use-projectlens/SKILL.md
```

**Structure Decision**: existing single-module layout. The recogniser sits beside the declared-container
one because both need the same Python name and re-export resolver.

## Complexity Tracking

No violations.
