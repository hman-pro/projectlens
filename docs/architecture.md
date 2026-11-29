# ProjectLens Architecture

Last verified against: source tree on 2026-11-29 (`internal/mcpserver/tools.go`, `cmd/lens`, `internal/tui`, `internal/syntax`, `docker/Dockerfile`, `.github/workflows/ci.yml`).

Audience: first-time maintainers and agents who need to understand how ProjectLens fits together before changing it.

## System Context

ProjectLens is a local intelligence service for Go, C#, and Python repositories. It indexes source code, datastore shape, git history, captured knowledge, summaries, and embeddings into Postgres, then exposes that state through a CLI, TUI, and MCP server.

```mermaid
flowchart LR
    Agent["MCP-capable agent<br/>Claude, Codex, Cursor, ..."]
    CLI["lens CLI"]
    TUI["lens-tui"]
    MCP["lens-mcp<br/>Streamable HTTP"]
    DB[("Postgres 16<br/>pgvector")]
    Repo["Target repository<br/>Go, C#, Python<br/>read-only input"]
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
| MCP server | `cmd/lens-mcp` | Serves the indexed state to agents over Streamable HTTP at `/mcp`. Pure Go (`CGO_ENABLED=0`). |
| TUI | `cmd/lens-tui` | Operational dashboard for health, pipeline, storage, config, runs, and indexer job execution. Pure Go (`CGO_ENABLED=0`). |
| Postgres + pgvector | `docker/docker-compose.yml`, `migrations/` | Stores source facts, graph edges, history, chunks, embeddings, summaries, knowledge, index runs, and locks. |
| Target repo | configured by `--repo`, `PROJECTLENS_REPO_PATH`, or config | Read-only source for census, parsing, datastore scan, and git history. |
| Providers | `internal/providers/*` | Embeddings and package summaries. Defaults are config-driven. |

## Data Layers

| Layer | Main tables | Producer | Consumer |
|---|---|---|---|
| Code | `files`, `symbols`, `chunks`, `edges` | `bootstrap`, `reindex`, `index-all` | MCP tools, CLI inspect/query/report/export |
| Datastore | `datastore_tables`, datastore edges | `index-datastore`, `index-all` | `get_table_context`, reports, graph export |
| History | `file_history`, `symbol_history`, coupling edges | `index-history`, `index-all` | `get_change_history`, `get_coupling`, reports |
| Docs and knowledge | `documents`, `knowledge_entries`, knowledge chunks/edges | `save_knowledge`; external docs ingestion is planned | `search_knowledge`, related-knowledge blocks, reports |
| Embeddings | `embeddings` | `index-embed`, `index-all`, `bootstrap`/`reindex` where applicable | semantic retrieval and knowledge search |
| Summaries | `summaries`, file heuristic summaries | `index-summarize`, code indexer | package context, reports, MCP responses |
| Runs and locks | `index_runs`, `index_locks` | all mutating indexer commands | `status`, `index_status`, TUI pipeline/jobs |

### Multi-Project Storage Layout

ProjectLens can host several repositories in a single Postgres database
by giving each project its own storage schema. When `configs/projects.yaml`
is present, the same process serves N MCP mounts — one Streamable HTTP
endpoint per registered project — backed by one schema each.

```mermaid
flowchart LR
    MCP["lens-mcp<br/>one process"]
    Mount1["/projectlens/mcp"]
    Mount2["/ingest/mcp"]
    DB[("Postgres 16<br/>pgvector (public)")]
    SchemaA[("schema: projectlens<br/>files, symbols, edges, ...")]
    SchemaB[("schema: ingest<br/>files, symbols, edges, ...")]

    MCP --> Mount1
    MCP --> Mount2
    Mount1 --> SchemaA
    Mount2 --> SchemaB
    SchemaA --> DB
    SchemaB --> DB
```

Identity (`slug`, `storage_schema`, `repo_path`) lives in the project
registry (`configs/projects.yaml`, parsed by
[`internal/projects/`](../internal/projects/)). The multi-mount HTTP layer
in [`cmd/lens-mcp/main.go`](../cmd/lens-mcp/main.go) resolves
one `projects.Runtime` per project, each owning a
`storage.ConnectScoped` pgxpool pinned to its schema via `AfterConnect`.

Without a registry, ProjectLens falls back to legacy single-project mode:
one MCP mount at `/mcp` against the `public` schema. See
[`docs/operations.md`](operations.md#projects) for usage and the
[`docs/internals.md`](internals.md#per-project-schema-isolation) section
for `ConnectScoped` / `MigrateInSchema` mechanics.

Edges carry two trust axes alongside the numeric `confidence` score:

- `provenance` — which producer wrote the edge (`parser`, `callgraph`, `sql_scanner`, `history`, `knowledge`, `docs`, `syntax`).
- `confidence_class` — graphify-style epistemic strength (`extracted`, `inferred`, `ambiguous`).

Both are CHECK-constrained. `lens report`, `lens export graph` (schema `projectlens-graph/v2`), and the three pilot MCP tools (`get_symbol_context`, `get_table_context`, `get_coupling`) surface them as per-hit fields and a top-level `Trust.worst_class` summary.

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

**cgo boundary.** Only `internal/indexer` imports the cgo extractor packages, and only `lens` imports the indexer. `lens-mcp` imports `internal/parser` and `internal/storage` (and `lens-tui` imports `internal/storage`), but neither reaches `internal/syntax/{csharp,python}`, so they stay pure Go and their images need no C toolchain. Two guards enforce this: `docker/Dockerfile` builds `lens-mcp` with `CGO_ENABLED=0` (the build fails if cgo leaks in), and CI runs `CGO_ENABLED=0 go build ./cmd/lens-mcp ./cmd/lens-tui`. Building `lens` needs a C compiler; see [`operations.md`](operations.md#build-and-test). Pipeline and resolution detail: [`internals.md`](internals.md#syntax-pipeline-c-and-python).

## Query Flow

```mermaid
sequenceDiagram
    participant Agent
    participant MCP as MCP server
    participant Handler as Tool handler
    participant Retrieval as Retrieval/router
    participant Store as Postgres storage

    Agent->>MCP: call tool, for example get_symbol_context
    MCP->>Handler: validate request
    Handler->>Store: fetch exact records and graph edges
    Handler->>Retrieval: route lexical/semantic queries when needed
    Retrieval->>Store: read symbols, chunks, embeddings, knowledge
    Store-->>Handler: records + evidence spans + degradation info
    Handler-->>MCP: prose + structuredContent
    MCP-->>Agent: grounded response payload
```

## Source Of Truth

Use these files before updating docs or behavior:

| Topic | Source |
|---|---|
| Make targets | `Makefile` |
| CLI subcommands and flags | `cmd/lens/*.go` |
| MCP tool list | `internal/mcpserver/tools.go` |
| TUI navigation keys | `internal/tui/app/keys.go` |
| TUI action keys | `internal/tui/jobs/registry.go` |
| Schema | `migrations/*.up.sql` |
| Language extractors and resolver | `internal/syntax/` |
| Project registry | `configs/projects.yaml` (example: `configs/projects.example.yaml`) + `internal/projects/` |
| Edge trust vocabulary and writer rules | `docs/2026-05-22-confidence-and-provenance-design.md` |
| Agent setup | `agent/` and `docs/AGENT_SETUP.md` |

## Owner Docs

Each topic has one canonical home:

| Topic | Owning doc |
|---|---|
| Product overview and quick start | `README.md` |
| System shape and component map | `docs/architecture.md` |
| Commands, TUI, MCP usage, Docker, troubleshooting | `docs/operations.md` |
| Implementation pipeline, storage model, and internals | `docs/internals.md` |
| Agent wiring | `docs/AGENT_SETUP.md` |
| Maintainer conventions | `CLAUDE.md` |
| Historical plans | `docs/plans/` |
