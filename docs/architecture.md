# ProjectLens Architecture

Last verified against: source tree on 2026-11-30 (`internal/mcpserver/tools.go`, `internal/mcpserver/workspace.go`, `internal/workspace`, `cmd/lens`, `cmd/lens-mcp`, `internal/tui`, `internal/syntax`, `.github/workflows/ci.yml`).

Audience: first-time maintainers and agents who need to understand how ProjectLens fits together before changing it.

## System Context

ProjectLens is a local intelligence service for Go, C#, and Python repositories. It indexes source code, datastore shape, git history, captured knowledge, summaries, and embeddings into Postgres, then exposes that state through a CLI, TUI, and MCP server. Repositories are grouped into **workspaces** (see [Workspace Layer](#workspace-layer)); every repository is a member of one workspace, and agents can query across the members.

```mermaid
flowchart LR
    Agent["MCP-capable agent<br/>Claude, Codex, Cursor, ..."]
    CLI["lens CLI"]
    TUI["lens-tui"]
    MCP["lens-mcp<br/>Streamable HTTP"]
    DB[("Postgres 16<br/>pgvector")]
    Repo["Workspace member repositories<br/>Go, C#, Python<br/>read-only input"]
    Providers["Providers<br/>Ollama embeddings<br/>(summaries disabled by default)"]

    Agent -->|MCP tools| MCP
    CLI -->|read/write index| DB
    TUI -->|read status + launch CLI jobs| CLI
    MCP -->|read/query + save knowledge| DB
    CLI -->|scan| Repo
    CLI -->|embed/summarize| Providers
    DB --> MCP
    DB --> TUI
```

## Runtime Components

| Component | Entry point | Role |
|---|---|---|
| CLI | `cmd/lens` | Builds and maintains the index, runs inspections, reports, exports, migrations, and knowledge maintenance commands. The only binary that links cgo (tree-sitter); see [Parser seam and cgo boundary](#parser-seam-and-cgo-boundary). |
| MCP server | `cmd/lens-mcp` | One process serves every workspace in the registry over Streamable HTTP: `/{ws}/{repo}/mcp` per member and `/{ws}/mcp` per workspace. Pure Go (`CGO_ENABLED=0`). |
| TUI | `cmd/lens-tui` | Operational dashboard for one workspace member (health, pipeline, storage, config, runs) and indexer job execution. Pure Go (`CGO_ENABLED=0`). |
| Postgres + pgvector | `docker/docker-compose.yml` (Postgres only), `migrations/`, `migrations/catalog/` | One database. Each workspace has a catalog schema and one schema per member, holding source facts, graph edges, history, chunks, embeddings, summaries, knowledge, index runs, and locks. |
| Workspace registry | `configs/workspaces.yaml`, `internal/workspace/` | Declares workspaces and their members (explicit paths or discovery under a root). Read by all three binaries. |
| Member repos | listed or discovered by the registry | Read-only source for census, parsing, datastore scan, and git history. |
| Providers | `internal/providers/*` | Embeddings and package summaries. Defaults are config-driven. |

## Data Layers

| Layer | Main tables | Producer | Consumer |
|---|---|---|---|
| Code | `files`, `symbols`, `chunks`, `edges` | `bootstrap`, `reindex`, `index-all` | MCP tools, CLI inspect/query/report/export |
| Datastore | `datastore_tables` (`origin = 'migration'`), SQL scanner edges | `index-datastore`, `index-all` | `get_data_context`, `list_data_containers`, reports, graph export |
| Data containers | `datastore_tables` (`origin = 'code'`), `data_catalog_values`, `data_access` edges, `outbound_calls`, `python_reexports` | code stage (`bootstrap`, `reindex`, `index-all`), only when the workspace declares `datastore.data` | `get_data_context`, `list_data_containers`, `get_symbol_context.data_access`, `index_status.data` |
| Model tables (Django, EF Core) | `datastore_tables` (`origin = 'model'`), `mapped_models`, `model_tables_meta`, `orm` edges | code stage (`bootstrap`, `reindex`, `index-all`), every member | `get_data_context`, `list_data_containers`, `get_symbol_context.data_access`, `index_status.model_tables` ([how](internals.md#model-tables-step)) |
| HTTP links | Member: `http_facts_meta`, `http_endpoints`, `http_calls`, `http_config_values`. Catalog: `http_link_runs`, `http_link_endpoints`, `http_link_calls`, `http_link_candidates`, `http_link_decisions` | Member facts: the code stage (`bootstrap`, `reindex`, `index-all`). Link set: the workspace link step (`index-links`, and after those commands) | `get_http_links`, `get_symbol_context.http`, `index_status.http_links`, `lens status` |
| Interface dispatch | `dispatch_meta`, `type_bases`, `dispatch_calls` | code stage (`bootstrap`, `reindex`, `index-all`) | `get_symbol_context`, `get_data_context`, `list_data_containers` ([how](internals.md#interface-dispatch)) |
| History | `file_history`, `symbol_history`, coupling edges | `index-history`, `index-all` | `get_change_history`, `get_coupling`, reports |
| Docs and knowledge | `documents`, `knowledge_entries`, knowledge chunks/edges | `save_knowledge`; external docs ingestion is planned | `search_knowledge`, related-knowledge blocks, reports |
| Embeddings | `embeddings` | `index-embed`, `index-all`, `bootstrap`/`reindex` where applicable | semantic retrieval and knowledge search |
| Summaries | `summaries`, file heuristic summaries | `index-summarize`, code indexer | package context, reports, MCP responses |
| Runs and locks | `index_runs`, `index_locks` | all mutating indexer commands | `status`, `index_status`, TUI pipeline/jobs |

## Workspace Layer

A **workspace** is a named group of repositories, for example the services of one product. The registry, `configs/workspaces.yaml`, declares each workspace and its members: explicit `repos` entries, git repositories discovered below a `root`, or both. Format and usage: [`operations.md`](operations.md#workspaces).

```mermaid
flowchart LR
    Reg["configs/workspaces.yaml"]
    MCP["lens-mcp<br/>one process"]
    MA["/demo/alpha/mcp<br/>home: alpha"]
    MB["/demo/beta/mcp<br/>home: beta"]
    MW["/demo/mcp<br/>no home"]
    Cat[("ws_demo<br/>catalog: repos, workspace_runs,<br/>workspace knowledge")]
    SA[("ws_demo__alpha<br/>files, symbols, edges, ...")]
    SB[("ws_demo__beta<br/>files, symbols, edges, ...")]

    Reg --> MCP
    MCP --> MA
    MCP --> MB
    MCP --> MW
    MA --> SA
    MB --> SB
    MA -.->|"repo: beta or *"| SB
    MW --> SA
    MW --> SB
    MA --> Cat
    MB --> Cat
    MW --> Cat
```

| Piece | What it is |
|---|---|
| Catalog schema `ws_<w>` | One per workspace. Holds the observed membership (`repos`), workspace-wide index runs (`workspace_runs`), and workspace-wide knowledge with its member anchors. It runs the full repository migration chain plus `migrations/catalog/`. |
| Member schema `ws_<w>__<r>` | One per member, with the same tables a single repository always had. `-` in a slug becomes `_`. |
| Membership | `lens workspace sync` (run implicitly by `migrate`, `workspace init`, and workspace-wide index commands) writes what discovery found into the catalog's `repos` table. Sync never deletes; `lens workspace prune` drops a missing member. |
| Endpoints | At start-up, `lens-mcp` mounts `/{ws}/{repo}/mcp` for each catalog member and `/{ws}/mcp` for the workspace. The member in the URL is the session's **home**. A workspace whose catalog cannot be opened answers 503 with a `lens migrate` hint; the others keep serving. A member added later needs a restart. |
| Fan-out | Every tool takes an optional `repo` argument: omitted means the home member (every member on `/{ws}/mcp`), a slug means that member, `"*"` means every member. A cross-member call runs on up to 8 members at once inside the 30-second handler deadline, merges the results, and reports a `scope` (members asked, per-member counts, skipped members, truncation). |
| Connections | One small pgx pool per member schema (at most 2 connections, idle ones close after 60 s) and one for the catalog (at most 4). Each pool pins `search_path` to its schema, so storage queries are unchanged. 20 members peak at 44 connections. |
| Embeddings | Every member of a workspace uses the same embedding model and size (validated at load). One memoizing query embedder is shared by the members, so a `repo: "*"` semantic search embeds its query once. |

Mechanics (schema naming, catalog tables, sync, merge rules): [`internals.md`](internals.md#workspaces-and-storage-schemas).

### Edge Trust

Edges carry two trust axes alongside the numeric `confidence` score:

- `provenance` — which producer wrote the edge (`parser`, `callgraph`, `sql_scanner`, `history`, `knowledge`, `docs`, `syntax`, `data_access`, `orm`; HTTP links in the catalog use `http_rule` and `http_model`).
- `confidence_class` — graphify-style epistemic strength (`extracted`, `inferred`, `ambiguous`).

Both are CHECK-constrained. `lens report`, `lens export graph` (schema `projectlens-graph/v2`), and the MCP tools that return edges (`get_symbol_context`, `get_data_context`, `get_coupling`) surface them as per-hit fields and a top-level `Trust.worst_class` summary.

## HTTP Link Layer

Cross-service HTTP links join a call in one member to the endpoint it reaches in another, so the link layer sits between the member schemas and the catalog:

```mermaid
flowchart LR
    subgraph members["member schemas (written by lens, code stage)"]
        F["http_endpoints, http_calls,<br/>http_config_values"]
    end
    F --> Step["workspace link step<br/>internal/httplink (pure Go)<br/>rules, then model with a decision cache"]
    Model[("operator's model service<br/>Ollama, redacted prompts")] <--> Step
    Step --> Cat[("catalog schema<br/>http_link_* tables")]
    Cat --> MCP["lens-mcp<br/>get_http_links, symbol context, index_status"]
```

Each member stores only its own facts (a member's code run replaces them whole); the link step reads them from the members, never from a checkout, and replaces the workspace's link set in the catalog in one transaction, so readers never see a mix. The MCP server reads the catalog only. An edge between two members lives in a typed catalog table, names each end by stable identity, and carries the two [trust axes](#edge-trust). The model step is on by default against the operator's own model service and sends only redacted text ([privacy design](2026-05-21-privacy-egress-and-redaction-lessons.md)).

The facts step runs inside `lens` (it reads the checkout), and `lens` also runs the link step. `internal/httplink`, `internal/httpeval` and the catalog storage are cgo-free, so `lens-mcp` and `lens-tui` import them without reaching tree-sitter (see the [cgo boundary](#parser-seam-and-cgo-boundary)). Mechanics: [`internals.md`](internals.md#http-link-step). Commands and MCP usage: [`operations.md`](operations.md#cross-service-http-links).

## Indexing Flow

```mermaid
flowchart TD
    Start["CLI command<br/>bootstrap/reindex/index-all"] --> Lock["Acquire writer lock<br/>mutating commands only"]
    Lock --> Census["Census files<br/>classify handwritten/test/generated/excluded"]
    Census --> Git["Resolve git state<br/>commit + changed files"]
    Git --> Parse["Parse Go packages<br/>go/packages, symbols + SCIP IDs"]
    Git --> SyntaxParse["Parse C#/Python<br/>tree-sitter extractors (cgo)"]
    Parse --> StoreCode["Store files and symbols"]
    SyntaxParse --> StoreCode
    StoreCode --> Chunk["Create symbol chunks"]
    Chunk --> Graph["Go: CHA call/interface graph<br/>store polymorphic edges"]
    Chunk --> Resolve["C#/Python: syntax resolver<br/>store syntax edges"]
    Graph --> Summarize["Summarize packages/namespaces/modules"]
    Resolve --> Summarize
    Summarize --> Embed["Embed chunks missing vectors"]
    Embed --> Runs["Record index_runs"]
    Runs --> Unlock["Release writer lock"]

    Start --> Datastore["index-datastore<br/>migrations + SQL references"]
    Start --> History["index-history<br/>git log + coupling"]
    Datastore --> Runs
    History --> Runs
```

## Parser Seam And cgo Boundary

The code stage has one seam per language family. Both sides produce the same language-neutral `parser.Symbol` records and `storage` edge records, so everything downstream (chunks, summaries, embeddings, MCP tools) is language-agnostic.

| Languages | Packages | How | Edge provenance |
|---|---|---|---|
| Go | `internal/parser` (`go/packages`), `internal/graph` (SSA + CHA) | Type-checked load and call graph, unchanged by multi-language support. Runs only when the census finds Go files; a Go load failure marks Go degraded without stopping C#/Python. | `callgraph`, `parser` |
| C#, Python | `internal/syntax/csharp`, `internal/syntax/python` (cgo, tree-sitter); `internal/syntax/resolve` (pure Go) | Best-effort from source text: no build, restore, or language toolchain needed on the target. Every C#/Python file is re-parsed each run, and references are resolved in memory to `calls`/`inherits`/`implements` edges labelled `inferred` or `ambiguous`. | `syntax` |

```mermaid
flowchart LR
    subgraph lens["lens (CGO_ENABLED=1)"]
        Indexer["internal/indexer"]
        GoParser["internal/parser + internal/graph<br/>go/packages + CHA"]
        CS["internal/syntax/csharp<br/>tree-sitter (cgo)"]
        PY["internal/syntax/python<br/>tree-sitter (cgo)"]
        Resolver["internal/syntax/resolve<br/>pure Go"]
        Indexer --> GoParser
        Indexer --> CS
        Indexer --> PY
        Indexer --> Resolver
    end
    subgraph pure["lens-mcp, lens-tui (CGO_ENABLED=0)"]
        MCPPkg["internal/mcpserver, internal/tui<br/>internal/parser, internal/storage"]
    end
    lens --> DB[("Postgres")]
    DB --> pure
```

**cgo boundary.** Only `internal/indexer` imports the cgo extractor packages, and only `lens` imports the indexer. `lens-mcp` imports `internal/parser` and `internal/storage` (and `lens-tui` imports `internal/storage`), but neither reaches `internal/syntax/{csharp,python}`, so they stay pure Go and need no C toolchain. CI guards this: the step "Guard: lens-mcp and lens-tui stay pure Go" runs `CGO_ENABLED=0 go build ./cmd/lens-mcp ./cmd/lens-tui`, which fails if cgo leaks in. Building `lens` needs a C compiler; see [`operations.md`](operations.md#build-and-test). Pipeline and resolution detail: [`internals.md`](internals.md#syntax-pipeline-c-and-python).

## Query Flow

```mermaid
sequenceDiagram
    participant Agent
    participant MCP as MCP server
    participant Handler as Tool handler
    participant Retrieval as Retrieval/router
    participant Store as Postgres storage

    Agent->>MCP: call tool on /{ws}/{repo}/mcp, for example get_symbol_context
    MCP->>Handler: validate request, resolve repo (home, a slug, or *)
    Handler->>Store: per member (fan-out): fetch exact records and graph edges
    Handler->>Retrieval: route lexical/semantic queries when needed
    Retrieval->>Store: read symbols, chunks, embeddings, knowledge
    Store-->>Handler: records + evidence spans + degradation info
    Handler-->>MCP: merge members, add scope; prose + structuredContent
    MCP-->>Agent: grounded response payload
```

## Source Of Truth

Use these files before updating docs or behavior:

| Topic | Source |
|---|---|
| Make targets | `Makefile` |
| CLI subcommands and flags | `cmd/lens/*.go` |
| MCP tool list | `internal/mcpserver/tools.go` + `internal/mcpserver/knowledge_tools.go` |
| TUI navigation keys | `internal/tui/app/keys.go` |
| TUI action keys | `internal/tui/jobs/registry.go` |
| Schema | `migrations/*.up.sql` (member and catalog), `migrations/catalog/*.up.sql` (catalog only) |
| Language extractors and resolver | `internal/syntax/` |
| Workspace registry | `configs/workspaces.yaml` (example: `configs/workspaces.example.yaml`) + `internal/workspace/` |
| Edge trust vocabulary and writer rules | `docs/2026-05-22-confidence-and-provenance-design.md` |
| Agent setup | `agent/` and `docs/AGENT_SETUP.md` |

## Owner Docs

Each topic has one canonical home:

| Topic | Owning doc |
|---|---|
| Product overview and quick start | `README.md` |
| System shape and component map | `docs/architecture.md` |
| Commands, workspaces, TUI, MCP usage, Docker, troubleshooting | `docs/operations.md` |
| Implementation pipeline, storage model, and internals | `docs/internals.md` |
| Agent wiring | `docs/AGENT_SETUP.md` |
| Maintainer conventions | `CLAUDE.md` |
| Shipped designs, plans, reviews and lessons | `docs/history/` |
