# Data Model: Workspaces

The entities from [spec.md](spec.md) Key Entities, in their configuration, Go and storage forms.
The decisions behind them are in [research.md](research.md).

## Workspace (configuration, `internal/workspace`)

| Field | Type | Rules |
|---|---|---|
| `Slug` | string | `projects.ValidateSlug`, must not contain `__`, and unique in the registry |
| `Root` | string, optional | absolute after resolution (R1); must be an existing directory when set |
| `Discover.MaxDepth` | int | default 3; allowed range 1–10 |
| `Discover.Include` | []string | doublestar globs relative to `Root`; default `["**"]` |
| `Discover.Exclude` | []string | doublestar globs; default `[]` |
| `ConfigPath` | string, optional | the workspace's index config; defaults from `config.NewWithDefaults()` |
| `Repos` | []RepoDecl | explicit members or overrides |
| `CatalogSchema` | string, derived | `ws_<slug_>` (R2), or the explicit `storage_schema` |

A workspace needs at least one of `Root` or `Repos`.

## RepoDecl / Member (configuration, `internal/workspace`)

| Field | Type | Rules |
|---|---|---|
| `Slug` | string | defaults to the sanitized directory name; `ValidateSlug`, no `__`, not `mcp`, unique in the workspace (FR-003) |
| `Path` | string | absolute after resolution, cleaned, symlinks evaluated; must contain `.git` (directory or file) |
| `ConfigPath` | string, optional | overrides the workspace config; embedding `model` and `dimensions` must match the workspace's (FR-005) |
| `StorageSchema` | string, derived | `ws_<ws_>__<slug_>` (R2), or explicit |
| `Source` | enum | `discovered` or `explicit` (informational) |

**Registry-wide rules:**

- No resolved path appears in two workspaces (FR-004).
- No derived schema appears twice.
- Every schema passes `ValidateStorageSchema` and is at most 63 bytes.

## Registry (configuration)

| Field | Type | Rules |
|---|---|---|
| `DatabaseURL` | string, optional | the effective URL is `--db`, else `PROJECTLENS_DATABASE_URL`, else this; none of the three is an error naming all three, raised when a command connects. A URL with a password belongs in the environment (OS keyring), not here |
| `DefaultWorkspace` | string, optional | must name a workspace |
| `Workspaces` | []Workspace | at least one |
| `Path` | string, runtime | the file the registry was loaded from; relative paths resolve against its directory |

The old format (top-level `projects:`) is rejected (R15).

## Catalog schema `ws_<w>` (storage)

The catalog runs the full repository migration chain `migrations/001…010` and then
`migrations/catalog/c001_catalog.up.sql`.

### `repos`: observed membership (R4)

| Column | Type | Notes |
|---|---|---|
| `slug` | TEXT PK | |
| `path` | TEXT NOT NULL | absolute path |
| `storage_schema` | TEXT NOT NULL UNIQUE | |
| `status` | TEXT NOT NULL CHECK (`status IN ('active','missing')`) | |
| `discovered_at` | TIMESTAMPTZ NOT NULL DEFAULT now() | |
| `last_seen_at` | TIMESTAMPTZ NOT NULL DEFAULT now() | updated by sync while the member is seen |
| `missing_since` | TIMESTAMPTZ NULL | set when the member becomes `missing`; cleared when it is seen again |

**State transitions:**

- (none) → `active`: discovered or declared by sync.
- `active` → `missing`: sync no longer sees the directory or the declaration (FR-006).
- `missing` → `active`: sync sees it again.
- `missing` → deleted: `lens workspace prune <slug>`, which drops the member schema and its rows
  in `knowledge_member_anchors`.
- Pruning an `active` member is refused.

### `workspace_runs` (R12)

| Column | Type | Notes |
|---|---|---|
| `id` | BIGSERIAL PK | |
| `command` | TEXT NOT NULL | for example `index-all` or `reindex` |
| `started_at` | TIMESTAMPTZ NOT NULL DEFAULT now() | |
| `completed_at` | TIMESTAMPTZ NULL | |
| `status` | TEXT NOT NULL CHECK (`status IN ('running','completed','failed')`) | `failed` when any member failed |
| `members` | JSONB NOT NULL DEFAULT '{}' | `{slug: {outcome, reason?, duration_ms}}`; `outcome` is one of `succeeded`, `failed`, `skipped` |

### `knowledge_member_anchors` (R11)

| Column | Type | Notes |
|---|---|---|
| `knowledge_id` | BIGINT NOT NULL REFERENCES `knowledge_entries(id)` ON DELETE CASCADE | the catalog's own knowledge row |
| `repo` | TEXT NOT NULL | member slug; deliberately not a foreign key, so anchors survive until prune |
| `anchor_type` | TEXT NOT NULL CHECK (`anchor_type IN ('symbol','file','package','table')`) | |
| `ref` | TEXT NOT NULL | canonical ref from the member resolver (the SCIP id for symbols) |
| `raw_ref` | TEXT NOT NULL | the ref as given |
| PK | (`knowledge_id`, `repo`, `anchor_type`, `ref`) | |

Index: (`repo`, `anchor_type`, `ref`).

Workspace knowledge entries are ordinary rows in the catalog's `knowledge_entries`, `chunks` and
`embeddings` tables.

## Member schema `ws_<w>__<r>` (storage)

Unchanged: the same migration chain and tables as a project schema today (FR-010, FR-012).

## Runtime (Go)

- `workspace.Runtime`, opened by the CLI and `lens-mcp`:
  - `Workspace`, `Registry`
  - `Catalog *storage.DB`
  - `Members map[string]*MemberRuntime`
  - `Close()`
- `workspace.MemberRuntime`:
  - identity: `Slug`, `Path`, `StorageSchema`, `Status`
  - `Config *config.Config`
  - `DB *storage.DB` (nil when the schema is missing; `NotReady` then holds the reason)
- `mcpserver.Workspace`:
  - `catalog *storage.DB`
  - `members map[string]*member`
  - `order []string`
  - `slug string`
  - `embedder`
  - `Handler(home string) http.Handler`
- `mcpserver.member`:
  - today's per-project `Server` state: `db`, `router`, `inspector`, `repoPath`, `slug`, `schema`
  - `notReady string`

## MemberStatus (payload, see contracts/mcp-tools.md § index_status)

| Field | Notes |
|---|---|
| `repo` | |
| `state` | `ready`, `missing`, `not_indexed` or `not_ready` |
| `last_indexed_at` | `completed_at` of the latest completed code run |
| `indexed_commit` | `commit_sha` of that run |
| `head`, `dirty` | from git at query time; empty when the directory is missing |
| `stale` | R13; omitted unless `state` is `ready` |
| `last_run` | `{stage, status, error?, completed_at?}` for the latest run of any stage |
| `stages` | today's per-stage map |
| `languages` | today's map |
