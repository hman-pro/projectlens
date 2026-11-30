# ProjectLens

A codebase intelligence platform that indexes Go, C#, and Python code,
database schemas, change history, and business documentation into a unified
searchable graph. It serves any MCP-capable agent (Claude, Cursor, Codex,
...) over Streamable HTTP MCP.

## Project Overview

ProjectLens indexes a monorepo of Go, C#, and Python code and serves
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
| [`docs/plans/`](docs/plans/) | Maintainers | Design and implementation history |
| [`docs/tasks.md`](docs/tasks.md) | Maintainers | Canonical current task list, priorities, parked work, and next actions |
| `specs/NNN-*/` | Maintainers | Spec Kit feature spec, plan, and tasks; the `docs/tasks.md` row links here |
| [`.specify/memory/constitution.md`](.specify/memory/constitution.md) | Maintainers and agents | Spec Kit plan gates, summarizing the rules in this file |
| `docs/YYYY-MM-DD-*.md` | Maintainers | Dated planning artifacts, comparisons, lessons, and historical priority inputs |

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

- **Local-first defaults**: Ollama for embeddings; summarization disabled by default. Public alpha ships no remote provider integrations.
- **Provider abstraction**: embedding and summarization providers are config-driven and constructor-injected.
- **Typed graph, not flat RAG**: code, history, knowledge, and documents stay typed nodes and edges; they are never replaced by a flat text-chunk store. Documents enrich the graph through typed links; see `docs/2026-05-21-jira-confluence-ingestion-lessons.md`.
- **Workspaces, one schema per member**: a workspace groups repositories (`configs/workspaces.yaml`). Each member gets its own schema `ws_<w>__<r>`, and each workspace a catalog schema `ws_<w>` holding membership (`repos`), workspace runs, and workspace-wide knowledge. Each member has its own small pgx pool pinned to its schema, so storage queries stay unchanged; `lens-mcp` mounts `/{ws}/{repo}/mcp` and `/{ws}/mcp` and fans a call out across members through the `repo` argument, merging by score. See `specs/002-workspaces/`.
- **Polymorphic edge graph**: one table represents calls, implementations, datastore references, coupling, document links, and knowledge anchors.
- **Two-axis edge trust**: every edge carries `provenance` (parser, callgraph, sql_scanner, history, knowledge, docs, syntax, data_access) and `confidence_class` (extracted, inferred, ambiguous), in addition to the numeric `confidence` score. Both are CHECK-constrained — new producers must extend the CHECK in the same migration. Graphify-style vocabulary; see `docs/2026-05-22-confidence-and-provenance-design.md`.
- **Declared data containers**: shared data (for example document-database containers) is recognised only from a workspace-level `datastore.data` declaration of catalogs (classes whose constants name containers), access classes (each bound to one database) and store SDK methods; nothing is inferred from deployment config. Containers and SQL tables share one node table, `datastore_tables`, split by `origin` (`migration`, `code`). Catalog-named accesses are stored by catalog member and mapped to values at query time across members, so re-indexing the catalog's repository alone updates every consumer. Nothing is attached to a guess: an undetermined database is an `ambiguous` edge listing the declared candidates, a helper caller is `inferred` over single-candidate calls only, and anything else is not recorded. See `specs/003-shared-data-containers/`.
- **SCIP-style symbol IDs**: debuggable hierarchical text IDs for cross-referencing.
- **Symbol-based chunking**: chunks follow symbols in every language instead of arbitrary token windows.
- **halfvec(1024)**: smaller/faster vector index for the current embedding model.
- **CHA call graph**: fast enough for regular indexing with acceptable precision for agent context.
- **Go stays on `go/packages` + CHA**: multi-language support does not change the Go path; its lookups are only scoped to `language = 'go'`.
- **C#/Python via tree-sitter, best-effort from syntax**: no build or toolchain on the target. A pure-Go resolver narrows candidates (class, file, module/namespace, imports, project) and stores `inferred` (one candidate) or `ambiguous` (2..cap) edges with `syntax` provenance, never guessing and never crossing a language or project. All C#/Python files are re-parsed each run instead of storing references. See `specs/001-multi-language-indexing/`.
- **cgo confined to `lens`**: only `internal/indexer` imports the tree-sitter packages (`internal/syntax/{csharp,python}`); `lens-mcp` and `lens-tui` stay `CGO_ENABLED=0`, enforced by the CI step that builds them with `CGO_ENABLED=0` ("Guard: lens-mcp and lens-tui stay pure Go"). Keep new cgo out of packages those binaries import.
- **Streamable HTTP MCP**: persistent server, no cold start per agent session.
- **Read-only member repos**: indexers read the workspace's member repositories and write only to ProjectLens storage.
- **TUI launches CLI jobs**: the TUI should not duplicate indexer behavior.

## Code Conventions

- Internal packages only; this repo does not expose a public Go API.
- Use pgx connection pools for database access.
- Keep provider interfaces testable and constructor-injected.
- Keep errors wrapped with context using `fmt.Errorf("context: %w", err)`.
- Avoid global state; pass dependencies explicitly.
- Respect Postgres parameter limits in batch inserts.
- Keep oversized chunks bounded before embedding.
- Treat `internal/mcpserver/tools.go` and `internal/mcpserver/knowledge_tools.go` as the authoritative MCP tool list.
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
