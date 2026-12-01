# Research: Workspaces

Phase 0 decisions for [plan.md](plan.md). Each entry gives the decision, why it was made, and the
alternatives that were weighed. Plan input came from section 2 of the spec input. Where this file
departs from that input, the entry says so.

## R1. Registry file and path resolution

- **Decision:** `configs/workspaces.yaml` replaces `configs/projects.yaml`. The file is found by
  checking, in order: `--registry`, `$PROJECTLENS_REGISTRY`, `./configs/workspaces.yaml`, and
  `<baked checkout>/configs/workspaces.yaml`, where the baked checkout is the `main.bakedCheckout`
  ldflag already used by `lens agent`. Relative `root`, `path` and `config_path` values resolve
  against the directory that holds the registry file, so the shipped example says `path: ..`.
  The format is in [contracts/registry.md](contracts/registry.md).
- **Rationale:** `lens` now runs from inside any member repository, not only from the
  ProjectLens checkout. Paths relative to the current directory would change meaning depending on
  where the command is run; paths relative to the file do not.
- **Alternatives:** absolute paths only. Rejected because the shipped demo would then need editing
  before first use. Paths relative to the current directory are today's behavior and break as
  soon as `lens` is run from a member repository.

## R2. Storage schema names

- **Decision:** the catalog schema is `ws_<w>` and a member schema is `ws_<w>__<r>`, where `<w>`
  and `<r>` are the slugs with `-` mapped to `_`. Neither slug may contain `__` in that schema form, so
  `a--b` and `a-_b` are rejected too. The slug `mcp` is
  reserved for repositories because it would collide with the `/{ws}/mcp` endpoint. The slug
  `workspace` is reserved too: it labels workspace-wide knowledge in MCP scope reports (R11).
  The repo slug `home` is reserved because a scope report's `requested` says `home` for the home member. Every derived
  name must pass `projects.ValidateStorageSchema` and be at most 63 bytes, and names must be
  unique across the whole registry (so `a-b` and `a_b` collide and are rejected). An entry can set
  `storage_schema` explicitly, which is validated the same way.
- **Rationale:**
  - The `ws_` prefix guarantees a leading letter. Slugs may start with a digit, which a bare
    `<w>__<r>` would turn into an invalid schema name.
  - A workspace's schemas group together in `\dn`.
  - Banning `__` makes the mapping injective: a catalog name can never equal a member name.
- **Alternatives:** `<w>__<r>`, as in the spec input. Rejected because of the leading-digit case.
  Hashed names. Rejected because nobody can debug them.

## R3. Discovery

- **Decision:** walk `root` breadth-first up to `discover.max_depth` (default 3). A directory that
  holds `.git` (a directory, or a file, as in worktrees) is a member, and the walk does not go
  below it. Hidden directories, `node_modules` and `vendor` are skipped. `include` and `exclude`
  are doublestar globs matched against the path relative to `root`; the defaults are `["**"]` and
  `[]`. Symlinked directories are not followed. Explicit `repos[]` entries are added after
  discovery. An explicit entry whose path matches a discovered one overrides it (slug,
  `config_path`, `storage_schema`).
- **Rationale:** this matches FR-002 and the nested-repository edge case. Not following symlinks
  rules out cycles. The doublestar module is already a dependency for the index include and
  exclude patterns.
- **Alternatives:** `git submodule` awareness. Not needed, because stopping at the first `.git`
  already excludes submodules.

## R4. Where membership lives

- **Decision:** the catalog table `repos` holds the observed membership. `lens workspace sync`
  runs discovery, inserts new members (`active`), marks members it no longer sees as `missing`,
  re-activates a missing member that reappears, and migrates new members' schemas. `lens migrate`,
  `lens workspace init` and every workspace-wide index command run sync first, so most users never
  type it. Sync never deletes anything; only `lens workspace prune` does (FR-007). `lens-mcp`
  serves the catalog's rows, which is why a newly discovered member needs a restart (FR-021).
- **Rationale:** this matches the spec's "catalog holds the observed member list". It keeps the
  YAML as the user's declaration, and it lets `lens-mcp` tell an unknown slug ("not a member") apart
  from a slug added after start-up ("restart needed").
- **Alternatives:** discover at server start. Rejected: a restart would then serve members whose
  schemas were never migrated, and a directory that is temporarily missing would silently drop out
  of every answer.

## R5. Connection model (departs from the spec input)

- **Decision:** one small pgx pool per member schema and one for the catalog. Each pool is built
  with the existing `storage.ConnectScoped`, which pins `search_path` once per physical connection,
  with `MaxConns = 2`, `MinConns = 0` and `MaxConnIdleTime = 60s`. The catalog pool gets
  `MaxConns = 4`. A database URL that sets `pool_max_conns` explicitly overrides the member value.
  `storage.ConnectScoped` gains a `PoolOptions` argument.
- **Rationale:**
  - The spec input proposed one shared pool, with `SET LOCAL search_path` per transaction. That
    would mean running every existing storage call (`db.Pool.Query` in about 30 files) inside a
    transaction, or routing all of them through a new querier interface. That is a large rewrite
    with injection-sensitive SQL, for no gain at this scale.
  - Small per-member pools keep every query and storage function unchanged (constitution VII).
  - Connections stay bounded: 20 members × 2 + 4 = 44 at peak, against Postgres's default
    `max_connections` of 100.
  - Idle connections close after a minute, so a quiet server holds almost none.
  - Fan-out concurrency is 8 members (R7), so a single request touches at most 8 pools at once.
- **Alternatives:**
  - Shared pool with `SET LOCAL` (spec input). Rejected for the rewrite cost.
  - Default pool sizes (`max(4, NumCPU)`). Rejected: 20 members × 10 is 200 connections, over the
    limit.
  - pgbouncer. Rejected as an extra moving part on a laptop.

## R6. MCP server structure

- **Decision:** split `internal/mcpserver` into two layers.
  - **`member`.** Today's `Server` fields (db, router, inspector, repo path, slug, schema). It keeps
    the existing handler logic, refactored so each tool has a function returning
    `(Payload, text, error)`. The member sets `repo` on every payload and hit.
  - **`Workspace`.** Holds the catalog DB and the members, resolves the `repo` argument, fans out,
    merges, and builds the `mcp.CallToolResult`.

  `Workspace.Handler(home string)` returns one Streamable HTTP handler per mount. `lens-mcp` mounts
  `/{ws}/{repo}/mcp` for each served member and `/{ws}/mcp` with no home. `NotReadyHandler` stays
  for a workspace whose catalog cannot be opened.
- **Rationale:** the fan-out and merge code lives in one place, and per-repository behavior stays
  exactly as it is today (FR-012, FR-017, "same as a session whose home is that member").
- **Alternatives:** one `Server` per member, with a proxy layer that calls the other servers over
  MCP. Rejected: merging would mean parsing text, and the extra hop costs latency.

## R7. Fan-out mechanics

- **Decision:** `fanOut(ctx, members, fn)` runs `fn` once per member with a semaphore of 8. The
  30-second handler deadline (`withTimeout`) covers the whole fan-out. A member whose call fails
  goes into `scope.skipped` with `reason: "error: …"`. A member that is `missing`, has no schema,
  or has no completed code run is skipped before the call with `reason: missing | not_indexed |
  not_ready`. Results are collected per member and merged after every call returns.
- **Rationale:** this meets FR-020. A concurrency of 8 matches the connection budget in R5.
- **Alternatives:** unbounded goroutines. Rejected: 20 members × 2 connections would starve
  concurrent sessions.

## R8. Merge and cap rules

- **Decision:**
  - **Scored lists** (`find_symbol`, `search_code`, `search_knowledge`): each member returns up to
    the requested count. The lists are merged by score, descending. Ties go to the home member
    first, then by member slug, then by the member's own order.
  - **Unscored lists** (`get_package_summary` packages, `index_status` members): ordered home
    first, then by slug.
  - **Cap:** the requested count, or the tool's default.
  - **Reporting:** `scope.counts[repo]` is each member's match count before the cap.
    `scope.truncated` is true when the merged list was cut.
- **Rationale:** this is the first clarification answer in the spec. Lexical and RRF scores are
  produced by the same code against the same embedding model in every member, so they are
  comparable enough to merge directly. Ranking boosts are out of scope.

## R9. Single-member tools with no home, or `repo: "*"`

- **Decision:** `get_symbol_context`, `get_change_history`, `get_coupling` and
  `get_table_context` run the member function on every eligible member (fan-out as in R7). They
  then keep the payloads with `not_found == false`:
  - exactly one: return it;
  - none: return `not_found` with `scope` filled in;
  - more than one: return `AmbiguousMemberPayload {query, candidates[], hint}`.
- **Rationale:** this implements the fourth clarification answer with no new lookup code. Each
  tool already has a `not_found` signal, and the cost is a bounded fan-out.
- **Alternatives:** a per-tool "exists" query. Rejected: four new code paths that duplicate each
  tool's own matching rules, and could disagree with them.

## R10. Embedding each query once

- **Decision:** a workspace-level `memoEmbedder` wraps the Ollama client. It caches query
  embeddings keyed by text, holds at most 256 entries, and clears itself when full. Every member's
  `retrieval.Router` gets the same instance, so a `repo: "*"` semantic search makes one embedding
  call, not twenty.
- **Rationale:** this protects SC-008's 5-second budget without changing `retrieval`. A query
  embedding depends only on its text and the model, and the model is fixed per workspace (FR-005).
- **Alternatives:** a new `Router.QueryWithVector` method. Rejected: the router decides
  internally whether to embed at all, and that would leak out.

## R11. Workspace knowledge in the catalog

- **Decision:**
  - **Schema.** The catalog runs the full repository migration chain, so `knowledge_entries`,
    `chunks`, `embeddings`, `edges`, `index_runs` and `index_locks` exist there, followed by the
    catalog-only chain in `migrations/catalog/`.
  - **Saving.** `save_knowledge` with `scope: "workspace"` writes the entry through the existing
    `storage` knowledge functions against the catalog DB, and embeds it the same way.
  - **Anchors.** Anchors on member symbols, files, packages and tables cannot use catalog `edges`,
    because ids belong to one schema. Each anchor is resolved in its member, to check it exists and
    to get its canonical ref (the SCIP id for symbols). It is then stored in the catalog table
    `knowledge_member_anchors (knowledge_id, repo, anchor_type, ref, raw_ref)`.
  - **Search.** `search_knowledge` on the catalog combines the existing vector search with an
    anchor lookup in that table. An anchor query is resolved in the named member first; it matches
    the canonical ref or the raw ref.
- **Rationale:** this reuses every existing knowledge function. The only new code is the
  member-anchor table and its two queries.
- **Alternatives:** a separate knowledge schema with copied tables. Rejected as duplicated
  migrations.
- **Follow-up:** surfacing workspace knowledge in `get_symbol_context` text.

## R12. Workspace runs

- **Decision:** catalog table `workspace_runs (id, command, started_at, completed_at, status,
  members JSONB)`. `members` maps each slug to `{outcome: succeeded|failed|skipped, reason,
  duration_ms}`, and `status` is `completed` or `failed`. Only workspace-wide CLI runs (no
  `--repo`) write a row. Single-member runs are already recorded in that member's `index_runs`.
  `index_status` and `lens status` show the latest row.
- **Rationale:** this meets FR-022a and keeps member run history untouched (FR-010).

## R13. Staleness

- **Decision:** `stale = indexed_commit != HEAD || dirty`. Here `indexed_commit` is the latest
  completed `code` run's `commit_sha`, and `dirty` is `git status --porcelain` with output,
  exactly as `DefaultInspector.GitHeadAndDirty` works today. A member with no completed code run
  is `not_indexed`, and `stale` is omitted.
- **Rationale:** this is the second clarification answer ("the rule ProjectLens uses today").
  Today's dirty check covers any uncommitted change, so "changes to indexed files" is read as that
  existing check. Narrowing it to classified files would be a behavior change, and is listed as a
  follow-up.

## R14. CLI scope model

- **Decision:** the root persistent flags are `--registry`, `--workspace`, `--repo <slug>` and
  `--db`. `--project`, `--projects`, `--config` and `--repo <path>` are removed.
  - **Workspace:** `--workspace`, else `default_workspace`, else the only workspace, else an error
    listing the workspaces.
  - **Index commands** (`bootstrap`, `reindex`, `index-*`): `--repo` runs one member; with no
    `--repo`, every active member runs in slug order, sequentially. The run continues past
    failures, prints a per-member summary, records a workspace run (R12), and exits 1 when any
    member failed.
  - **Single-member read commands** (`inspect-*`, `report`, `export`, `knowledge *`, `unlock`):
    use `--repo`, else the member whose path contains the current directory, else the only member,
    else an error listing the members.
  - **`status`:** with no `--repo`, every member (FR-022). `--json` is new.
  - **Knowledge commands:** a new `--scope workspace` flag targets the catalog.
- **Rationale:** working out the member from the current directory makes `lens status` and
  `lens report` work inside a member repo with no flags. Ollama is the bottleneck, so running
  members sequentially costs nothing.

## R15. Rejecting the old format

- **Decision:** the loader first decodes the file loosely. A top-level `projects:` key, or a
  missing `workspaces:` key next to `default_project`, is rejected with: "this is the old
  projects.yaml format; ProjectLens 0.1 uses workspaces: see docs/operations.md#workspaces"
  followed by a converted example. If the default registry file is absent but
  `configs/projects.yaml` exists, the same error is raised.
- **Rationale:** this meets FR-027 and acceptance scenario 3 of US6.

## R16. How far the legacy removal goes

- **Decision:**
  - **Binaries:** `lens-mcp`, `lens` and `lens-tui` drop every code path to the `public` schema
    and the no-registry fallback.
  - **Packages:** `internal/projects` keeps only `identifier.go` (`ValidateSlug`,
    `ValidateStorageSchema`), so constitution V's reference to `projects.ValidateStorageSchema`
    stays true. `registry.go` and `runtime.go` are replaced by the new `internal/workspace`
    package.
  - **Tests:** `storage.Connect` stays, because integration tests use the `public` schema
    through it. Moving those tests to scoped schemas is a follow-up; it would also retire the
    "tests leave rows in public" P2. `DB.Migrate` was removed once no test called it.
    Superseded: integration tests now use per-test scratch schemas via `internal/testdb` (see `docs/history/superpowers/specs/2026-12-01-test-scratch-schemas-design.md`).
- **Rationale:** the spec breaks agent-facing contracts, not test harnesses. This keeps the PR
  focused.

## R17. Docker

- **Decision:** `docker/docker-compose.yml` keeps only `postgres`. Delete `docker/Dockerfile`,
  `.dockerignore`, and the Make targets `docker-build`, `docker-rebuild` and `docker-index`.
  `docker-up` starts postgres only. The CI step that builds `lens-mcp` and `lens-tui` with
  `CGO_ENABLED=0` stays as the cgo guard, and CLAUDE.md is changed so it no longer cites the
  Dockerfile.
- **Rationale:** FR-030. The containers mounted one `/repo`, which cannot serve a workspace.

## R18. Smoke fixture

- **Decision:** `internal/smoketest` builds three git repositories (`alpha`, `beta`, `gamma`)
  under a temp root at runtime. Nested `.git` directories cannot be committed. Each repository
  gets a small Go, C# or Python file set, reusing spec 1's fixture content. One shared symbol name
  (`Greeter`) exists in all three, and a cross-history symbol lives in `beta`. A fourth repository
  is added during the test, and one is removed, for US5. The existing single-repo smoke assertions
  move onto a one-member workspace (SC-007).
- **Rationale:** SC-009 requires that one smoke test covers SC-001 to SC-007.

## R19. Performance check (SC-008)

- **Decision:** add an integration test `internal/mcpserver/workspace_perf_integration_test.go`,
  gated by `PROJECTLENS_PERF=1` because seeding takes a minute or more. It creates 20 member
  schemas, each seeded through the storage API with 500 files, about 4 symbols per file, chunks,
  and random 1024-dimension embeddings. It then times `find_symbol` and `search_code` with
  `repo: "*"` through `Workspace`, using a fake embedder. Pass means under 2 s and under 5 s. The
  result is recorded in the PR. It is not run in CI.
- **Rationale:** real indexing of 10,000 files on every run is too slow. Seeding exercises the same
  queries and indexes.

## R20. Version

- **Decision:** a single `version.go` constant, `Version = "0.1.0-alpha"`, used by `lens-mcp`'s
  `server.NewMCPServer`. The `v0.1.0-alpha` tag is cut after the squash merge (the user merges).
  The PR report says so.

## R21. TUI

- **Decision:** `lens-tui` picks its workspace and member at start-up from `WORKSPACE` and `REPO`.
  If they are unset, it uses the member that contains the current directory, then the first
  member. The header shows `workspace/repo`. Jobs pass `--registry`, `--workspace` and `--repo`.
  An in-TUI picker is a follow-up.
- **Rationale:** this keeps the TUI launching CLI jobs (constitution VII) with minimal new UI.
  Today's TUI also picks its project at start-up.

## R22. Catalog migration files

- **Decision:** `migrations/catalog/c001_catalog.up.sql` and its `.down.sql`. The `c` prefix
  keeps names distinct inside the catalog's `schema_migrations`, which also records the repository
  chain's `001_…` names. `ReadMigrationFiles` already skips subdirectories, so the repository chain
  never sees `catalog/`.
