# ProjectLens Internals

Last verified against: `cmd/lens`, `internal/indexer`, `internal/syntax`, `internal/datastore`, `internal/history`, `internal/mcpserver`, `internal/tui`, `internal/storage`, and `migrations/*.up.sql` on 2026-11-29 (the multi-language sections follow [`specs/001-multi-language-indexing/`](../specs/001-multi-language-indexing/)).

This guide explains how ProjectLens works under the hood without requiring a code walk.

## Indexing Pipeline

The core code indexer turns a target repository's Go, C#, and Python source into searchable records and graph edges. Go goes through `go/packages` type information and a CHA call graph; C# and Python go through the tree-sitter syntax pipeline described [below](#syntax-pipeline-c-and-python).

```mermaid
flowchart TD
    Cmd["bootstrap / reindex / index-all"] --> Lock["writer lock<br/>mutating commands"]
    Lock --> Census["census.Walk<br/>discover .go/.cs/.py files"]
    Census --> Classify["classifier<br/>handwritten/test/generated/excluded<br/>per-language rules"]
    Classify --> Work["work list<br/>changed vs unchanged files"]
    Work --> Git["git state<br/>HEAD commit + checksums"]
    Git --> Parse["parser/go packages<br/>type info + symbols"]
    Git --> Syntax["syntax/csharp, syntax/python<br/>tree-sitter, all files every run"]
    Parse --> Files["store files"]
    Syntax --> Files
    Parse --> Symbols["store symbols<br/>names, kinds, packages, SCIP IDs,<br/>language, exported"]
    Syntax --> Symbols
    Symbols --> Orphans["delete orphan edges<br/>(keeps knowledge anchors)"]
    Symbols --> Chunks["symbol chunks<br/>signature + docs + body"]
    Symbols --> Graph["Go call/interface graph<br/>calls + implements"]
    Syntax --> Resolve["syntax/resolve<br/>calls + inherits + implements"]
    Graph --> Edges["polymorphic edges"]
    Resolve --> Edges
    Chunks --> Summaries["file/package summaries"]
    Chunks --> Embeddings["missing chunk embeddings"]
    Edges --> Run["index_runs stage records"]
    Summaries --> Run
    Embeddings --> Run
    Run --> Unlock["release writer lock"]
```

### Code Stage

1. Census walks the target repo, finds `.go`, `.cs`, and `.py` files, and records C# (`*.csproj`) and Python (`pyproject.toml`, `setup.py`, `setup.cfg`) project markers. It prunes hidden directories and directories a global exclude pattern covers (by default `vendor/`, `third_party/`, `testdata/`, `node_modules/`) without reading them.
2. The classifier sets each file's language from its extension and marks it handwritten, test, generated, or excluded. The user's `index` config patterns apply to every language; the built-in C# and Python excludes, generated markers, and test rules apply only to files of their own language, so Go classification is unchanged. Rules and syntax: [`operations.md`](operations.md#index-configuration). Test and generated files are dropped from the work list.
3. The work list compares file checksums and git state so incremental runs skip unchanged files. A C# or Python file with an unchanged checksum still joins when its freshly parsed package or definition SCIP ids differ from the stored ones, which happens when a project marker (`.csproj`, `pyproject.toml`, `setup.py`, `setup.cfg`) is added, moved, or removed. When any part file of a C# partial type is new, changed, or deleted, every part file of that type joins the work list so canonical ownership is recomputed. An incremental run with an empty work list is recorded as a no-op only when the latest code run completed with every language `ok`; after an interrupted or degraded run the pipeline runs anyway, which rebuilds the Go graph and re-resolves every syntax edge.
4. Parsing: Go uses package loading and type information. C# and Python use the tree-sitter extractors, which re-parse **every** C#/Python file on every run (not only changed ones) because resolution needs the full reference set. A C# or Python file that cannot be read or fails extraction (not merely contains syntax errors) degrades its language and is not stored: a new file gets no row, a changed file keeps its previous checksum and symbols, so the next run retries it.
5. Files and symbols are written first because chunks and edges point back to them. Each work file's old symbols are deleted (cascading to chunks and embeddings) and new ones inserted.
6. Orphan-edge cleanup deletes edges whose symbol endpoint no longer exists, for every provenance except `knowledge`. Knowledge anchors keep dangling, as before, until a re-anchoring feature exists.
7. Chunks are symbol-shaped in every language, not arbitrary token windows, and stay bounded before embedding.
8. Graph construction: the Go call graph emits `calls` and `implements` edges and runs only when the census found Go files; if it fails, the Go language is recorded as degraded and the run continues. The syntax resolver replaces all `syntax` edges (see below).
9. Per-language results are written to the code stage's `index_runs.metrics.languages` (see [Per-language run metrics](#per-language-run-metrics)).
10. Summaries and embeddings are generated for missing work, depending on the command and provider configuration.

### Syntax Pipeline (C# and Python)

The pipeline lives under `internal/syntax/`. Design detail: [`specs/001-multi-language-indexing/research.md`](../specs/001-multi-language-indexing/research.md) and [`data-model.md`](../specs/001-multi-language-indexing/data-model.md).

| Step | Package | What it does |
|---|---|---|
| Extract | `internal/syntax/csharp`, `internal/syntax/python` (cgo) | Walk the tree-sitter syntax tree with an explicit scope stack (namespace, type chain, function chain). Emit language-neutral `parser.Symbol` records and runtime references (`call`, `base`, `import`). ERROR and MISSING subtrees are skipped and their siblings kept, so a file with a syntax error still contributes the symbols that can be recovered. Non-UTF-8 files are skipped with a warning. |
| Project roots | `internal/syntax` | C# project: the nearest ancestor holding a `*.csproj`. Python root: the nearest ancestor holding `pyproject.toml`, `setup.py`, or `setup.cfg`; module paths are relative to `<root>/src` when the file is under it, otherwise to `<root>`. Files with no marker belong to an implicit repo-level project per language. |
| Partial types | `internal/syntax` | A C# partial class is one type symbol. The part whose file path sorts first is canonical (`roles = 1`); other parts are stored with `roles = 0`, and members of every part attach to the canonical type. Lookups, search, exported listings, and resolution use only `roles <> 0` rows. |
| Resolve | `internal/syntax/resolve` (pure Go) | Turns references into `calls`, `inherits`, and `implements` edges with `provenance = 'syntax'`. Each run deletes all `syntax` edges and re-inserts the full result, so unchanged files are re-resolved whenever candidate sets change. |

Symbol identifiers follow SCIP descriptor style, with the project key in the manager slot so identifiers stay unique across projects (`csharp services/billing/Billing.csproj Acme.Billing . InvoiceService#Charge(Invoice,decimal).`, `python services/billing billing.service . make_service().`; files outside any project use `.`); the full grammar, including overloads, nested scopes, and the `[n]` collision suffix, is in [`contracts/scip-ids.md`](../specs/001-multi-language-indexing/contracts/scip-ids.md). The `exported` flag is `public` (with every enclosing type public) for C#, and "no leading underscore, or listed in a literal `__all__`" for Python.

Not recorded in this pipeline: import edges (imports are only a narrowing input), test code, SQL or ORM datastore references from C#/Python code, and cross-service dependencies (HTTP, gRPC, queues, generated clients).

#### Resolution rules

For each reference, candidates narrow in this order. The **first** step that yields at least one candidate decides the set; later steps are not consulted.

| Step | `narrowed_by` | Candidates |
|---|---|---|
| 1 | `class` | For `self.`/`this.`/`base.`/`super()` and unqualified member calls: members of the enclosing class and its known bases (transitively). |
| 2 | `file` | Symbols with that name declared in the same file. |
| 3 | `module` | Same Python module or same C# namespace. |
| 4 | `import` | Symbols in modules or namespaces the file imports (Python `alias.name` and `from m import name` resolve directly). |
| 5 | `project` | Symbols with that name anywhere in the same project. |

Every step is filtered to the same language **and** the same project; there is no step beyond the project, so a syntax edge never crosses a language or project boundary. A qualifier naming a type (`Foo.Bar()`) first narrows to members of `Foo`. Call references match callable kinds (method, func, constructor, delegate); base references match type kinds.

| Candidates after narrowing | Stored |
|---|---|
| exactly 1 | one edge, `confidence_class = 'inferred'`, `confidence = 0.8` |
| 2 to `resolution.ambiguity_cap` (default 5) | one edge per candidate, each `ambiguous`, `confidence = 0.8 / n` |
| 0, or more than the cap | nothing |

Each syntax edge's `properties` carries `{"candidates": n, "narrowed_by": "<step>"}`, so its trust is auditable. Edge types: `calls` (method/function to method/function/constructor), `inherits` (class to base class; every Python base), and `implements` (C# class, struct, or record to an interface, decided by the target symbol's kind).

Go edges keep their `callgraph`/`parser` provenance; their symbol lookups are now scoped to `language = 'go'`, so a Go edge can never resolve to a C# or Python symbol. Go's first-candidate fallback inside that scope is unchanged and tracked in [`tasks.md`](tasks.md).

#### Per-language run metrics

The code stage's `index_runs.metrics` gains `languages: {<lang>: {files, symbols, edges, status, reason?, dropped_edges?}}`, with `status` one of `ok`, `degraded`, `failed`. `dropped_edges` appears only when nonzero: resolved C#/Python edges skipped because an endpoint's SCIP id is declared by more than one file (for example `app.py` and `app/__init__.py` in one project). Languages with zero files are omitted. MCP `index_status` exposes it as top-level `languages`, `lens report` renders a per-language line, and the TUI runs panel shows it generically. A repository with no supported source files completes and says so instead of reporting a silent success.

### Datastore Stage

`index-datastore` scans configured migration paths and SQL scan paths. It writes `datastore_tables` and emits polymorphic edges from code symbols or files to datastore tables for read/write relationships.

The table context MCP path depends on this stage: `get_table_context` reads the table record, columns, and source references through datastore edges.

### History And Coupling Stage

`index-history` walks git history inside the configured window. It writes `file_history` and `symbol_history`, then computes co-change coupling edges between files that repeatedly change in the same commits.

`get_change_history` reads the relevant history rows. `get_coupling` reads coupling from stored history-derived relationships.

### Knowledge Capture

`save_knowledge` is MCP-only write-back. It writes:

| Record | Purpose |
|---|---|
| `knowledge_entries` row | Category, title, body, tags, source, and session metadata. |
| `chunks` row with `source_type='knowledge'` | Makes the body embeddable and searchable. |
| `edges` with `edge_type='knowledge_about'` | Connects the entry to symbol, file, package, or table anchors. |

The next embedding run picks up knowledge chunks without a separate pipeline.

### Report And Export

`report` builds a read-only snapshot from storage and inspector/provider probes, then renders Markdown or JSON. The snapshot includes an `EdgeTrust` block (per-edge-type breakdown of `extracted` / `inferred` / `ambiguous` / unknown counts) produced by `storage.EdgeConfidenceBreakdown`.

`export graph` streams a native-schema JSON graph at `schema_version: projectlens-graph/v2`. Each edge document carries top-level `provenance` and `confidence_class` fields alongside `source`, `target`, `type`, optional `confidence`, `source_attr`, and `properties`. It can include all edge types or a comma-separated subset and can optionally include evidence blobs. The closure invariant — every edge endpoint resolves to a node in the same document — is enforced by the streamer and asserted by integration tests.

Endpoint resolution is type-aware (`edgeEndpoint`). Datastore endpoints stored as either `datastore_table` or the knowledge anchor type `table` both resolve through the `datastore_tables` JOIN to the same `table:<engine>:<schema>.<name>` node id, so a `save_knowledge` anchor of type `table` produces a real `knowledge_about` edge rather than a dropped `unknown:table:<id>`. When an endpoint still cannot be resolved to an emitted node — an unsupported endpoint type or a dangling reference — the edge is dropped to preserve closure but is never silent: it is recorded in the envelope's additive top-level `diagnostics.skipped_edges` array (`{source, target, type, reason}`) and the CLI prints a `WARN` summary with samples to stderr. An empty `skipped_edges` means the graph is fully closed. The `diagnostics` object is operational metadata sibling to `nodes`/`edges`; v2 readers that only consume the graph content ignore it.

`index-backfill-provenance` is an idempotent maintenance command for databases with edge rows that pre-date migration 006 or that were written by older/broken writers. It performs partial-field repair via `COALESCE`: rows are touched when **either** `provenance` or `confidence_class` is NULL, and an already-set value on the other column is preserved (not overwritten). Per-edge-type defaults live in `cmd/lens/main.go::edgeProvenanceDefaults`. Re-runs against a fully-filled set update zero rows.

## Storage Model

```mermaid
erDiagram
    files ||--o{ symbols : contains
    symbols ||--o{ chunks : chunks
    chunks ||--o{ embeddings : embeds
    files ||--o{ file_history : history
    symbols ||--o{ symbol_history : history
    files ||--o{ datastore_tables : source_file
    knowledge_entries ||--o{ chunks : body_chunk
    files ||--o{ summaries : package_summary
    edges }o--|| symbols : source_or_target
    edges }o--|| files : source_or_target
    edges }o--|| datastore_tables : target
    edges }o--|| knowledge_entries : source
```

The actual `edges` table is polymorphic. It stores `source_type`, `source_id`, `target_type`, `target_id`, `edge_type`, `properties`, `confidence`, `provenance`, and `confidence_class` instead of enforcing one foreign-key pair. That lets the same table hold calls, implements, datastore references, co-change coupling, document links, and knowledge anchors.

### Edge Trust

Every edge carries two text-enum axes alongside the numeric `confidence` score:

| Column | Vocabulary | Meaning |
|---|---|---|
| `provenance` | `parser`, `callgraph`, `sql_scanner`, `history`, `knowledge`, `docs`, `syntax` | Which producer wrote the edge. |
| `confidence_class` | `extracted`, `inferred`, `ambiguous` | Graphify-style epistemic strength of the claim. |

Both are CHECK-constrained (migrations 006 and 007; 010 added `syntax`). Adding a new producer requires extending the `provenance` CHECK in the same migration that adds the writer.

Writers and their defaults (see `cmd/lens/main.go::edgeProvenanceDefaults` and per-package writer code):

| Writer call site | Edge type(s) | Provenance | Confidence class |
|---|---|---|---|
| `internal/indexer/indexer.go::edgeProvenance` | `calls` | `callgraph` | `inferred` |
| `internal/indexer/indexer.go::edgeProvenance` | `implements`, `imports` | `parser` | `extracted` |
| `internal/syntax/resolve` (via the indexer's syntax resolve step) | `calls`, `inherits`, `implements` (C#/Python) | `syntax` | `inferred` (1 candidate) or `ambiguous` (2..cap) |
| `internal/history/indexer.go` | `co_changes` | `history` | `inferred` |
| `internal/datastore/indexer.go` | `reads_table`, `writes_table` | `sql_scanner` | `extracted` |
| `internal/storage/knowledge.go` | `knowledge_about` | `knowledge` | `extracted` |

`internal/graph/graph.go` returns graph values only; it does not write storage. The indexer is the boundary that translates graph edges into `storage.EdgeRecord`.

`storage.EdgeConfidenceBreakdown` powers the report's Edge Trust section and the consistency invariant: `SELECT COUNT(*) FROM edges WHERE provenance IS NULL OR confidence_class IS NULL` must be 0 after `index-backfill-provenance` (or any fresh index run).

### Table Overview

| Table | Contents |
|---|---|
| `files` | Indexed source files, package names, checksums, classification flags, line counts, heuristic summaries, commit SHA. |
| `symbols` | Go, C#, and Python symbols with language, kind, package (Go package, C# namespace, or Python module), receiver, signature, docs, line span, checksum, SCIP symbol, exported flag, and role bits. |
| `chunks` | Searchable text units for code and knowledge; `source_type` distinguishes code, knowledge, migration, docs, and future content. |
| `embeddings` | Halfvec embeddings keyed by chunk and model version. |
| `summaries` | Package summaries keyed by `(language, package_name)`. |
| `edges` | Polymorphic graph relationships. |
| `index_runs` | Per-stage run status, commit, processed counts, timings. Migration 008 added `error_text`, `provider_embed`, `provider_summarize`, and a `metrics JSONB` column for per-stage detail. `files_processed` continues to carry a representative count per stage as a TUI compatibility shim; rich detail lives in `metrics`. Provider strings come from each client's role-specific `Identity()` method (see `internal/providers/identity`) — config is intent, the client is truth. `error_text` is sanitized (Bearer tokens, `sk-*`, `Authorization:`, Postgres URL passwords) and truncated to 4 KB. |
| `git_refs` | Branch to commit mapping. |
| `datastore_tables` | Tables, engines, schemas, columns, and source migration files. |
| `documents` | External document metadata/body for planned docs ingestion. |
| `symbol_history` | Commits touching symbols. |
| `file_history` | Commits touching files. |
| `knowledge_entries` | Durable lessons, conventions, how-tos, decisions, and domain notes captured by agents. |
| `index_locks` | Advisory-lock holder metadata for mutating indexer commands. |
| `schema_migrations` | Applied migration tracker created by the storage migrator. |

### Multi-language columns (added in migration 010)

Migration 010 (`migrations/010_multi_language.up.sql`) adds no tables:

| Table | Change |
|---|---|
| `symbols` | `language TEXT NOT NULL DEFAULT 'go'` (`go`, `csharp`, `python`) and index `(language, name)` for language-scoped lookups. |
| `symbols` | `exported BOOLEAN NOT NULL DEFAULT false`, backfilled for existing (Go) rows with `name ~ '^[[:upper:]]'`. Every export check reads this flag instead of testing the first letter. |
| `symbols` | `roles` default raised from 0 to 1, and existing rows backfilled with `GREATEST(roles, 1)`, because lookups now filter `roles <> 0` (0 marks a non-canonical C# partial part). |
| `summaries` | `language TEXT NOT NULL DEFAULT 'go'`; `UNIQUE(package_name)` becomes `UNIQUE(language, package_name)`, since a Python module and a Go package can share a name. |
| `edges` | `edges_provenance_check` also allows `'syntax'`. |

`files.language` already existed (001) and is now set to `go`, `csharp`, or `python`. No references table is stored: the syntax pipeline re-parses every C#/Python file each run. The `.down.sql` deletes `syntax` edges and non-Go symbols and summaries before restoring the old constraints.

### Context graph tables (added in migration 009)

Migration 009 adds the Phase 1 context graph layer. The schema and design
rules live in
[`docs/superpowers/specs/2026-05-25-context-graph-data-model-design.md`](superpowers/specs/2026-05-25-context-graph-data-model-design.md).
Tables: `context_sources`, `context_source_state`, `people`,
`person_identities`, `context_items`, `context_item_versions`,
`context_chunks`, `context_participants`. Phase 1 ships schema + storage
APIs only; importers, edge writers, native chunk linkage, and the
`context` run stage land in later phases.

**Storage caveats / deviations from spec wording:**

1. `context_participants.source_role` is `NOT NULL DEFAULT ''` (spec used nullable). The unique constraint is `UNIQUE NULLS NOT DISTINCT (item_id, identity_id, person_id, role, source_role)` and includes `person_id` so person-only rows also dedup. A CHECK enforces `person_id IS NOT NULL OR identity_id IS NOT NULL`.
2. `ContextParticipantRecord.IsCurrent` is `*bool` so the column's `DEFAULT TRUE` applies when callers leave it unset. Pass `&falseVar` for explicit false.
3. Same-hash version reingest does not refresh item metadata inside `UpsertContextItemVersion`. Importers MUST call `UpsertContextItem` with fresh metadata before each `UpsertContextItemVersion` call. The version helper handles body lineage only.

## Per-Project Schema Isolation

ProjectLens can host multiple repositories in one Postgres database by
giving each project its own storage schema. The mechanics live in three
places:

| File | Owns |
|---|---|
| [`internal/storage/db.go`](../internal/storage/db.go) | `ConnectScoped` and `MigrateInSchema`. |
| [`internal/storage/schema.go`](../internal/storage/schema.go) | `QuoteSchema`, `AssertSchemaExists`, identifier safety. |
| [`internal/projects/runtime.go`](../internal/projects/runtime.go) | Resolves `Runtime{Slug, StorageSchema, RepoPath, Config, DB}` from a registry entry. |

`ConnectScoped(ctx, databaseURL, storageSchema)` builds a `pgxpool` whose
`AfterConnect` hook fires on every borrowed connection. It:

1. Asserts the schema exists (`information_schema.schemata` lookup). A
   missing schema surfaces an actionable error pointing at
   `lens migrate --project <slug>` — this is the trigger for the
   MCP server's HTTP 503 hint and the CLI bootstrap branch.
2. Runs `SET search_path TO "<schema>",public`. The schema identifier is
   quoted via `pgx.Identifier{}.Sanitize()` (`QuoteSchema`) AFTER passing
   `projects.ValidateStorageSchema`, which is the only safe way to splice
   an identifier into SQL.

Because every connection re-runs `AfterConnect`, the search path survives
pool checkout/release cycles. The `public` suffix is what lets schema-local
tables resolve `vector` / `halfvec` types (pgvector is global), so the
extension is created once at the database level and never re-installed per
schema.

`MigrateInSchema(ctx, dir, storageSchema)` extends the existing migration
runner to be schema-aware:

1. `CREATE EXTENSION IF NOT EXISTS vector` runs at the database scope
   (idempotent).
2. `CREATE SCHEMA IF NOT EXISTS "<schema>"` creates the schema if missing.
3. The runner acquires a connection, pins its `search_path`, and creates a
   `schema_migrations` bookkeeping table **inside that schema**. Tracking
   is therefore per-schema — re-running migrations against a fresh schema
   replays every `*.up.sql` file regardless of what `public.schema_migrations`
   contains.
4. Each pending migration file runs against the pinned connection so
   `CREATE TABLE`, indexes, and references resolve inside the project's
   schema.

This is invoked from `cmd/lens/migrate` when `--project` is set, and
from the CLI bootstrap branch in
[`cmd/lens/lock.go`](../cmd/lens/lock.go) when the scoped pool
fails to open because the project schema does not yet exist.

The legacy single-project path keeps using `storage.Connect` +
`storage.Migrate` against `public`. Both paths coexist; selection is
driven by whether `--project` is set (CLI) or `configs/projects.yaml`
exists (MCP server, TUI).

## MCP Query Flow

```mermaid
flowchart TD
    Tool["MCP tool call"] --> Validate["Request validation"]
    Validate --> Exact{"Exact lookup?"}
    Exact -->|symbol/table/package/history| Storage["storage package"]
    Exact -->|natural language| Router["retrieval router"]
    Router --> Lexical["lexical search"]
    Router --> Semantic["semantic search<br/>query embedding + pgvector"]
    Router --> Graph["graph expansion/rerank"]
    Lexical --> Evidence["evidence spans + scores"]
    Semantic --> Evidence
    Graph --> Evidence
    Storage --> Knowledge["related knowledge lookup"]
    Evidence --> Knowledge
    Knowledge --> Response["prose response + structuredContent"]
```

Tool behavior:

| Tool | Internal path |
|---|---|
| `find_symbol` | Symbol lexical lookup, optional kind and language filters. |
| `search_go_context` | Retrieval router across indexed code (all languages) and available context, optional language filter. Identifier-only queries, including snake_case and dotted names, route to exact-symbol lookup; dotted file names (`main.go`, `index.yaml`) keep the semantic + lexical route. |
| `get_symbol_context` | Symbol lookup plus callers and callees (`calls` edges only), implementors (any type with incoming `implements`), bases (outgoing `inherits`/`implements`), derived (incoming `inherits`), and related knowledge. Edge-bearing hits carry `provenance` + `confidence_class`; payload includes top-level `Trust.worst_class`. |
| `get_package_summary` | Summary and exported symbol lookup (stored `exported` flag) for a Go package, C# namespace, or Python module, plus related knowledge. Exact match first, then last-segment match, within the optional language filter. |
| `get_table_context` | Datastore table lookup plus reader/writer edge resolution. Edge hits carry `provenance` + `confidence_class`; payload includes `Trust.worst_class`. |
| `index_status` | Index state, git state, provider probes, and per-language results from the latest code run. |
| `get_change_history` | File or symbol history lookup. |
| `get_coupling` | Co-change file coupling lookup. Entries carry `provenance` + `confidence_class`; payload includes `Trust.worst_class`. |
| `save_knowledge` | Knowledge row, chunk, and anchor-edge write. |
| `search_knowledge` | Knowledge vector/metadata/anchor search. |

Handlers should return grounded prose and typed `structuredContent`; agents should prefer structured fields for automation and use prose for human display.

## TUI Job Execution

```mermaid
sequenceDiagram
    participant User
    participant App as TUI app
    participant Store as TUI store
    participant Runner as Job runner
    participant CLI as lens CLI
    participant DB as Postgres

    User->>App: action key, for example A
    App->>Store: run preflight query
    Store->>DB: count changed files/pending work
    DB-->>Store: preflight result
    Store-->>App: headline and cost/provider hint
    App-->>User: confirmation modal
    User->>App: confirm
    App->>Runner: start subprocess
    Runner->>CLI: lens index-all ...
    CLI->>DB: acquire writer lock
    CLI->>DB: write index state
    CLI-->>Runner: stdout/stderr + exit code
    Runner-->>App: live tail and terminal status
    App->>Store: refresh affected sections
```

The TUI does not reimplement indexing. It shells out to the real `lens` binary so operational behavior matches the CLI.

## Writer Lock

All mutating indexer commands take one Postgres advisory lock with bookkeeping in `index_locks`. Read-only commands and the MCP server bypass it.

When another writer owns the lock, the command exits with code 75 and prints:

```text
another writer holds the lock: pid=<n> host=<h> cmd="<c>" started=<RFC3339>
```

Auto-recovery reaps orphaned rows when the database session behind the advisory lock is gone. `lens unlock --force` terminates the holder's DB backend and should be treated as an operator escape hatch, not normal flow.

## Implementation Boundaries

| Boundary | Rule |
|---|---|
| Indexer | Mutates storage and records run state; target repo remains read-only. |
| Storage | Owns SQL and schema-shaped records. Keep callers off ad hoc SQL unless there is a strong reason. |
| Retrieval | Owns query routing, lexical/semantic search, and ranking. |
| MCP server | Thin handler layer over storage/retrieval with typed responses. |
| TUI | Read status through TUI store and launch CLI subprocess jobs; do not duplicate indexer logic. |
| Agent assets | `agent/skills` are canonical; vendor-specific directories adapt wiring only. |
