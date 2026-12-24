# ProjectLens

A codebase intelligence platform that indexes Go, C#, and Python code,
database schemas, change history, and captured knowledge into a unified
searchable graph. It serves any MCP-capable agent (Claude, Cursor, Codex,
...) over Streamable HTTP MCP.

## Project Overview

ProjectLens indexes a workspace of one or more Go, C#, and Python repositories and serves
structured context to AI coding assistants so they do not rediscover
architecture on every session. Beyond code symbols, it tracks data flows,
git history, captured knowledge, and planned business-document context.

**Demo target repo:** ProjectLens itself (`.`), as the one-member `projectlens` workspace in `configs/workspaces.example.yaml`. Public docs and examples index this repository as the canonical demo so users can run the tool against the codebase they just cloned.

## Documentation Layout

Keep duplication to a minimum. Each topic has one canonical home; other docs
link there.

| File | Audience | Owns |
|---|---|---|
| [`README.md`](README.md) | Non-tech / first-time visitors | What, why, quick start, top-level navigation |
| [`docs/architecture.md`](docs/architecture.md) | First-time maintainers and agents | Runtime components, data layers, component diagrams |
| [`docs/operations.md`](docs/operations.md) | Operators and contributors | Workspaces and the registry, Make targets, CLI, TUI, MCP, Docker (Postgres only), migrations, troubleshooting |
| [`docs/internals.md`](docs/internals.md) | Contributors | Indexing pipeline, storage model, MCP query flow, TUI job execution |
| [`docs/AGENT_SETUP.md`](docs/AGENT_SETUP.md) | End users wiring an agent into their repo | Per-agent MCP config, skills install, hooks install |
| `CLAUDE.md` (this file) | Contributors and maintainers | Maintainer conventions, source-of-truth rules, design rationale |
| [`docs/tasks.md`](docs/tasks.md) | Maintainers | Canonical current task list, priorities, parked work, and next actions |
| `specs/NNN-*/` | Maintainers | Spec Kit feature spec, plan, and tasks; the `docs/tasks.md` row links here |
| [`.specify/memory/constitution.md`](.specify/memory/constitution.md) | Maintainers and agents | Spec Kit plan gates, summarizing the rules in this file |
| `docs/YYYY-MM-DD-*.md` | Maintainers | Designs and lessons still cited by this file, `docs/tasks.md` or the live docs (confidence/provenance, context-graph data model, exact symbol resolution, privacy egress, document retrieval, Jira/Confluence ingestion) |
| [`docs/history/`](docs/history/) | Maintainers | Shipped designs, plans, reviews and lessons; excluded from search by `.ignore` (use `rg -u` to search it) |

Superpowers design and plan docs live in `docs/superpowers/{specs,plans}/` while the work is
active; move them to `docs/history/superpowers/` when it ships, unless a live doc still cites
the design as a rule source (then move it to `docs/YYYY-MM-DD-*.md`).

When updating something user-visible, update the owning doc and cross-link
instead of copy-pasting. Examples:

| Changed surface | Owning doc |
|---|---|
| New Make target or CLI subcommand/flag | `docs/operations.md` |
| Workspace registry key or lookup rule | `docs/operations.md` |
| New MCP tool | `docs/operations.md` and `agent/skills/use-projectlens/SKILL.md` |
| New TUI view, key, action, log, or binary behavior | `docs/operations.md` |
| New schema table or storage relationship | `docs/internals.md` |
| New runtime component or data layer | `docs/architecture.md` |
| New agent setup step | `docs/AGENT_SETUP.md` |
| Maintainer convention or durable repo rule | `CLAUDE.md` |

## Source-Of-Truth Files

Use these before editing docs or behavior:

| Topic | Source |
|---|---|
| Make targets | `Makefile` |
| CLI subcommands and flags | `cmd/lens/*.go` |
| Edge provenance defaults | `cmd/lens/main.go` and `docs/2026-05-22-confidence-and-provenance-design.md` |
| MCP tools | `internal/mcpserver/tools.go` + `internal/mcpserver/knowledge_tools.go` |
| TUI navigation keys | `internal/tui/app/keys.go` |
| TUI action keys | `internal/tui/jobs/registry.go` |
| Schema | `migrations/*.up.sql` (every schema) + `migrations/catalog/*.up.sql` (workspace catalogs) |
| C#/Python extractors and resolver | `internal/syntax/` (resolution rules: `docs/internals.md`) |
| Provider config defaults | `configs/index.yaml` |
| Workspace registry | `configs/workspaces.yaml` (example: `configs/workspaces.example.yaml`) + `internal/workspace/` |
| Agent skills | `agent/skills/*/SKILL.md` |
| Claude/Codex wiring | `agent/claude/`, `agent/codex/` |

## Development Workflow

The Makefile is the supported entrypoint. It builds binaries into `./bin/`
and runs them from there because the TUI shells out to a real `lens`
binary.

Daily command details live in [`docs/operations.md`](docs/operations.md).
Common checks:

```bash
make help
make build
make test
make fmt
make vet
```

Integration tests use `//go:build integration`. Live provider tests skip when
their required environment variables are not set.

High-priority features run through Spec Kit (`/speckit-specify`, `-plan`,
`-tasks`, `-implement`). `.specify/` is committed; the `/speckit-*` skills live
in the gitignored `.claude/skills/`, so on a fresh clone run
`specify integration upgrade claude` to restore them (then
`git checkout -- .specify`: only timestamps change). `/speckit-specify` creates
the feature branch (`NNN-slug`, git extension) from the current HEAD, so start
from an up-to-date `main`. Its auto-commit hooks stay off
(`.specify/extensions/git/git-config.yml`); commit by hand, one line.

## Agent Assets

The `agent/` directory is canonical.

| Path | Role |
|---|---|
| `agent/skills/use-projectlens/SKILL.md` | Mandatory MCP-first workflow for code structure, behavior, history, data flow, and impact questions. |
| `agent/skills/capture-knowledge/SKILL.md` | Durable knowledge capture workflow using `save_knowledge`. |
| `agent/claude/` | Claude Code MCP config, hooks, and snippet. |
| `agent/codex/` | Codex MCP config and AGENTS.md snippet. |

Vendor adapters should reference canonical skill bodies instead of copying
them. When changing a skill or hook in a way users need to notice, update
[`docs/AGENT_SETUP.md`](docs/AGENT_SETUP.md).

## Design Decisions

Each line is the rule; the link holds the detail.

- **Operator-chosen models**: model stages may run by default against the operator's own model service (Ollama on localhost by default); code goes only to an open-weight model on an endpoint the operator configures, or to a coding agent the operator already uses on that code, after secrets are stripped; nothing else receives code, and the public build ships no hosted provider enabled by default. See [privacy design](docs/2026-05-21-privacy-egress-and-redaction-lessons.md) and [operations](docs/operations.md#setup).
- **Provider abstraction**: embedding and summarization providers are config-driven and constructor-injected. See [architecture](docs/architecture.md#runtime-components).
- **Typed graph, not flat RAG**: code, history, knowledge and documents stay typed nodes and edges, never a flat text-chunk store; documents join through typed links. See [ingestion lessons](docs/2026-05-21-jira-confluence-ingestion-lessons.md).
- **Workspaces, one schema per member**: each member gets schema `ws_<w>__<r>` and its own pinned pgx pool; each workspace a catalog `ws_<w>`; `lens-mcp` fans out by `repo`. See [spec 002](specs/002-workspaces/) and [architecture](docs/architecture.md#workspace-layer).
- **Polymorphic edge graph**: edges a member's own index run produces (calls, implementations, datastore references, coupling, document links and knowledge anchors) live in that member's one `edges` table. Links a workspace step produces from every member's stored facts, including a member's links to itself, live in typed tables in the workspace catalog, name each end by stable identity (never a row id), are derived from facts stored in the members (never a fresh checkout read), and carry the same two trust axes. See [internals](docs/internals.md#storage-model) and [spec 009](specs/009-cross-service-http-links/).
- **Two-axis edge trust**: every edge carries `provenance` and `confidence_class` beside the numeric `confidence`; both are CHECK-constrained, so a new producer extends the CHECK in the same migration. See [internals](docs/internals.md#edge-trust) and [trust design](docs/2026-05-22-confidence-and-provenance-design.md).
- **Declared data containers**: shared data containers come only from the workspace's `datastore.data` declaration, never from deployment config; a model class (Django) or a mapped entity (EF Core, its snapshot first) declares its own SQL table, which needs no `datastore.data` and is never merged with a declared container; a function of a generic base class accesses the table of each class that closes the base, and the line names those classes (`for_classes`); code that uses a generic repository with the entity written out (`IRepository<Order>`) accesses that entity's table itself; nothing is attached to a guess (an undetermined database is `ambiguous` over the declared candidates, a helper caller is `inferred` over single-candidate calls only, anything else is not recorded). See [spec 003](specs/003-shared-data-containers/), [spec 013](specs/013-django-model-tables/), [spec 014](specs/014-efcore-model-tables/), [spec 015](specs/015-efcore-generic-bases/), [spec 016](specs/016-efcore-open-repositories/) and [internals](docs/internals.md#data-access-step).
- **SCIP-style symbol IDs**: debuggable hierarchical text IDs for cross-referencing. See [SCIP ids](specs/001-multi-language-indexing/contracts/scip-ids.md).
- **Symbol-based chunking**: chunks follow symbols in every language, not token windows. See [internals](docs/internals.md#code-stage).
- **halfvec(1024)**: smaller, faster vector index for the current embedding model. See [internals](docs/internals.md#table-overview).
- **CHA call graph**: fast enough for regular indexing, precise enough for agent context. See [architecture](docs/architecture.md#parser-seam-and-cgo-boundary).
- **Go stays on `go/packages` + CHA**: multi-language support does not change the Go path; Go lookups are scoped to `language = 'go'`. See [internals](docs/internals.md#resolution-rules).
- **C#/Python via tree-sitter, best-effort from syntax**: no build or toolchain on the target; edges are `inferred` or `ambiguous`, never guessed, never crossing a language or project. See [spec 001](specs/001-multi-language-indexing/) and [internals](docs/internals.md#syntax-pipeline-c-and-python).
- **cgo confined to `lens`**: only `internal/syntax/csharp` and `internal/syntax/python` import tree-sitter, and outside tests only `internal/indexer` imports those two; keep new cgo out of packages `lens-mcp` and `lens-tui` import (CI builds them with `CGO_ENABLED=0`). See [architecture](docs/architecture.md#parser-seam-and-cgo-boundary).
- **Streamable HTTP MCP**: one persistent server, no cold start per agent session. See [architecture](docs/architecture.md#runtime-components).
- **Read-only member repos**: indexers read member repositories and write only to ProjectLens storage. See [internals](docs/internals.md#implementation-boundaries).
- **TUI launches CLI jobs**: the TUI shells out to `lens` and never duplicates indexer behavior. See [internals](docs/internals.md#tui-job-execution).

## Code Conventions

- Internal packages only; this repo does not expose a public Go API.
- Use pgx connection pools for database access.
- Keep provider interfaces testable and constructor-injected.
- Keep errors wrapped with context using `fmt.Errorf("context: %w", err)`.
- Avoid global state; pass dependencies explicitly.
- Respect Postgres parameter limits in batch inserts.
- Keep oversized chunks bounded before embedding.
- Treat `internal/mcpserver/tools.go` and `internal/mcpserver/knowledge_tools.go` as the authoritative MCP tool list.
- Integration tests get their database from `internal/testdb` (a scratch schema per test, dropped at the end); never the `public` schema or a hardcoded DSN.
- Treat schema migrations as append-only history unless a migration is still local and intentionally being revised.
- Storage schemas are quoted via `pgx.Identifier{}.Sanitize()` after passing
  `projects.ValidateStorageSchema`. Never splice an unvetted schema name into SQL.
- Never store a credential in plaintext (config, repo, settings). Keep it in the OS keyring
  (macOS Keychain, `secret-tool` on Linux), referenced indirectly and scoped to the process.
- Agent-facing contracts (MCP tool names and payloads, `lens` `--json` keys and exit codes,
  `agent/skills/`) change backward compatibly, or break on purpose with `docs/operations.md`
  and the use-projectlens skill updated in the same PR.
- Changes that need a Spec Kit spec first are listed under Planning Boundary in
  [`docs/tasks.md`](docs/tasks.md); the gates are in the constitution.
