<!--
Sync Impact Report
- Version: template → 1.0.0 (initial ratification)
- Principles added: I–VII (all new)
- Sections added: Quality Gates, Workflow, Governance
- Templates: plan/spec/tasks templates read this file at runtime; no edits needed
- Deferred: none
-->

# ProjectLens Constitution

This file states the gates a Spec Kit plan must pass. The rationale and the
detail behind each one live in [`CLAUDE.md`](../../CLAUDE.md); when the two
disagree, fix this file to match `CLAUDE.md`.

## Core Principles

### I. Read-Only Target Repository

Indexers read the target repository and write only to ProjectLens storage.
A feature that writes into the indexed repo (outside `lens agent`, which writes
personal, git-invisible agent wiring) violates this principle.

### II. Local-First, Injected Providers

Defaults run locally (Ollama embeddings, summarization off) and ship no remote
provider integration. Embedding and summarization providers are config-driven
and constructor-injected so tests can replace them. Any data leaving the
machine needs an explicit privacy design
(`docs/2026-05-21-privacy-egress-and-redaction-lessons.md`).

### III. Typed Graph, Not Flat RAG

Code, history, knowledge, and documents are typed nodes and edges in one
polymorphic edge graph. Every edge carries `provenance` and `confidence_class`;
a new producer extends their CHECK constraints in the same migration. New
sources enrich the graph through typed links; they never replace it with a
flat text-chunk store.

### IV. Test-First

Write the failing test, then the code. Integration tests use
`//go:build integration`; live provider tests skip when their environment is
unset. A bug fix comes with a test that fails without it.

### V. Append-Only, Safe Storage

Schema migrations are append-only history. Storage schema names pass
`projects.ValidateStorageSchema` and are quoted with
`pgx.Identifier{}.Sanitize()`; no unvetted name is spliced into SQL. Batch
inserts respect Postgres parameter limits.

### VI. One Canonical Home Per Topic

Each user-visible change updates its owning doc (the table in `CLAUDE.md`)
and links from elsewhere instead of copying. `internal/mcpserver/tools.go` is
the MCP tool list; a new tool also updates `docs/operations.md` and
`agent/skills/use-projectlens/SKILL.md`.

### VII. Simplicity

Internal packages only; no public Go API. No global state: dependencies are
passed explicitly. Errors are wrapped with context (`fmt.Errorf("...: %w", err)`).
The TUI launches CLI jobs rather than duplicating indexer behavior. Added
complexity is justified in the plan's Complexity Tracking table.

## Quality Gates

A change is done when `make build`, `make test`, and `make vet` pass, `go vet`
passes with the `integration` and `smoke` tags, CI is green, and the owning
docs are updated.

## Workflow

- `docs/tasks.md` is the cross-feature priority queue. A task worked through
  Spec Kit links to its `specs/NNN-*/` directory, which owns that feature's
  spec, plan, and tasks.
- Each feature runs on its own branch and lands as one squash-merged PR.
  Commit messages are a single line with no attribution trailer.

## Governance

This constitution gates `/speckit-plan` (Constitution Check) and
`/speckit-analyze`. Amend it by PR, together with the matching `CLAUDE.md`
change. Versioning: MAJOR for removing or redefining a principle, MINOR for
adding one, PATCH for wording.

**Version**: 1.0.0 | **Ratified**: 2026-11-28 | **Last Amended**: 2026-11-28
