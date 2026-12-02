# Research: Shared Data Containers

Decisions taken while planning spec 003. Each: decision, rationale, alternatives.

## R1. Where data access is recognised: extractor facts plus a pure-Go recogniser

- **Decision:** the C# and Python extractors (`internal/syntax/{csharp,python}`) emit three new
  kinds of *facts* on `syntax.FileResult`: call expressions with their receiver and arguments,
  local assignments, and class-body constants. A new pure-Go package `internal/dataaccess` turns
  facts plus the workspace's data declaration into data nodes and access edges. The indexer runs
  it in the code stage, right after C#/Python resolution.
- **Rationale:** every C#/Python file is already parsed on every run (spec 001, research R4), so
  the facts cost one walk that already happens. Keeping recognition out of the tree-sitter
  packages keeps it unit-testable without cgo and keeps cgo confined to `internal/indexer`'s
  imports.
- **Alternatives:** a second tree-sitter pass in a new package (doubles parse time, threatens
  SC-005); regex over source text (cannot see receivers, aliases or argument positions).

## R2. Expression facts: a small, bounded expression tree

- **Decision:** `syntax.Expr{Kind, Text, Recv *Expr, Args []Expr}` with kinds `name`
  (`users`, `db`), `attr` (`Catalog.users`, `self.db`), `call`, `subscript`, `string` (literal
  value, unquoted) and `other`. Depth is capped at 6 (enough for
  `self.archive.containers[Catalog.users].query_items(q)` to keep its `self` root); anything deeper
  or unsupported is `other`. Call and constant facts are collected only when `FileContext.Facts` is
  set (a workspace with a data declaration, SC-005); binding facts in every run (spec 004 T027).
  Calls record the full callee expression, so `self.containers[Catalog.users].query_items(...)`
  is a `call` whose `Recv` is a `subscript` whose `Recv` is `attr self.containers` and whose
  first argument is `attr Catalog.users`. C# `containers(Consts.Users).UpsertAsync(...)` is a
  `call` whose `Recv` is a `call` of `name containers`. `await` and C# `this.` are transparent.
  Keyword arguments keep their name (`Expr.Key`) so a container argument may be declared by name.
- **Rationale:** the three ways in (FR-004 to FR-006) and the local alias rule are all patterns
  over receiver chains and argument positions. One generic shape serves both languages and
  later stores.
- **Alternatives:** pattern-specific facts ("container getter call") inside the extractor (puts
  declaration knowledge into cgo code; every new store edits the extractor).

## R3. Catalog values from class-body constants

- **Decision:** extractors emit `syntax.Constant{Class, Name, Value, Line}` for a class-body
  assignment of a string literal (Python, including `StrEnum` and `auto()`-free enums; a plain
  `Enum` member used as `Catalog.member.value` names that member) and for a
  C# `const string` or `static readonly string` field initialised with a literal. `Class` is the
  qualified class (Python `module.Class`, C# `Namespace.Class`, nested types joined with `.`).
  Only constants of declared catalogs are stored.
- **Rationale:** identity is the stored value, not the identifier (FR-001).
- **Alternatives:** emit catalog members as symbols (adds thousands of symbols to search and
  embeddings for every class constant in a repo).

## R4. One data-node table: generalise `datastore_tables`

- **Decision:** migration 011 extends `datastore_tables` instead of adding a parallel table:
  - `database TEXT NOT NULL DEFAULT ''` ('' = not known or not applicable; SQL tables from
    migrations keep '');
  - `catalog TEXT NOT NULL DEFAULT ''` and `catalog_member TEXT NOT NULL DEFAULT ''` for a node
    named through another member's catalog whose value is mapped at query time (R6);
  - `origin TEXT NOT NULL DEFAULT 'migration'` with CHECK in (`migration`, `code`);
  - the unique key becomes `(engine, database, name, catalog, catalog_member, origin)`, so a
    declared kind that equals a migration engine (`postgres`) never overwrites a migration row;
    answers merge the two on `(kind, database, name)` at query time.

  Other readers of `datastore_tables` stay on migration tables in this feature: knowledge
  `table` anchors, `inspect` hot tables, `lens export graph` and the TUI count filter
  `origin = 'migration'`, and `GetDatastoreTableByName` does too. Containers in export and as
  knowledge anchors are a follow-up.

  `engine` holds the store kind (`postgres` for migration tables, the declared kind such as
  `cosmos` for containers). The table and column keep their names: they are internal, and
  renaming would touch export, knowledge anchors, the TUI and inspect for no behaviour gain.
- **Rationale:** the user's ruling: SQL tables and containers are one node type so SQL/ORM from
  C#/Python (a later feature) plugs in without a new node. Same-named containers in different
  databases are distinct rows (FR-001).
- **Alternatives:** a new `data_containers` table (two node types for one concept; every reader
  would union them); renaming the table (churn without benefit before v1).

## R5. Edge vocabulary: reuse `reads_table`/`writes_table`, add `references_table`

- **Decision:** data access uses the existing `reads_table` and `writes_table` edge types and a
  new `references_table` for unknown direction. Read-write methods produce both a read and a
  write edge. Provenance is a new value `data_access`; migration 011 extends the CHECK.
  `confidence_class` is `extracted`, `inferred` (helper hop) or `ambiguous` (database
  unknown). Edge `properties` are defined once, in data-model.md § Edges written by the
  recogniser.
- **Rationale:** the SQL scanner's edges stay byte-for-byte as before (SC-006, FR-015), and one
  query answers both stores. The internal names say "table", but agents see "data container"
  through the MCP payload.
- **Alternatives:** new `reads_data`/`writes_data` and a rename of existing edges (a data
  migration plus every reader changes, for naming only).

## R6. Cross-repo catalog values: map at query time

- **Decision:** each member stores the values of declared catalogs it defines in a new table
  `data_catalog_values(catalog, member, value, file_path, line)`, replaced on every code run.
  An access to a catalog member is stored against a node keyed by `(kind, database, catalog,
  catalog_member)` with `name = ''`, whichever member defines the catalog (also its own). At
  query time the workspace reads every member's `data_catalog_values`, maps those nodes to
  values, and merges on `(kind, database, value)`. A node whose catalog member has no value in
  any member is reported as *unresolved* (FR-018).
- **Rationale:** re-indexing the catalog's repository alone changes every consumer's answer
  (FR-017, SC-004). One rule for local and remote catalogs means one code path.
- **Alternatives:** resolve at index time against the other member's schema (stale after the
  catalog changes unless every consumer re-indexes; couples member indexing order).

## R7. Database binding

- **Decision:** the database comes only from the declaration, never from parsing constructor
  defaults. Receiver resolution, in order:
  1. `self`/`this` inside a declared access class → that class.
  2. `self.<attr>`/`this.<attr>` where the class declares `inner: {attr: Class}` → that class.
  3. A local or module-level name assigned `Class(...)` / `new Class(...)` in the same function
     or file, where `Class` resolves (imports, `using`) to a declared access class → that class.
  4. Otherwise, the access method's name: if exactly one declared access class of the store
     kind declares it → that class (extracted). If several do → one `ambiguous` edge per
     distinct candidate database, at most `resolution.ambiguity_cap` (default 5, the cap spec
     001 uses); more → one edge to the unknown database (`database = ''`). Binding by name
     needs a catalog member as the container argument: a string literal given to a same-named
     method of an unbound receiver records nothing (it may be any object's method).

  Container getters (subscript, call, delegate) follow the same rule for their receiver; an
  unqualified getter call inside an access class binds to that class. A getter bound only by
  name and given a literal is ambiguous across the kind's databases (never extracted). A
  literal-named direct
  SDK call outside any resolvable access class is ambiguous across the kind's declared
  databases (cap 5, else unknown).
- **Rationale:** one class per database is the observed pattern; declaring it is cheap and
  never guesses (FR-006, clarification on ambiguity).
- **Alternatives:** parse constructor defaults or config files for database names (fragile;
  reads deployment config).

## R8. Helper hops (inferred)

- **Decision:** after direct accesses are found, propagate each to its callers along this run's
  `calls` edges from the C#/Python resolver whose `confidence_class` is `inferred` (single
  candidate), up to 3 hops from the method that touches the container. The resolver already
  never crosses a project. The same `sharedScips` filter the indexer applies to syntax edges
  applies here. The propagated edge is `inferred`, with `via` naming the helper that touches the
  container directly (display name `Class.method`) and `via_scip` its SCIP id. A caller that already reaches the same container directly
  keeps its direct edge only. Ambiguous call edges never propagate.
- **Rationale:** FR-008 and the clarified depth of 3. Propagating only over single-candidate
  calls keeps "nothing attached to a guess".

## R9. Lifecycle and the no-op path

- **Decision:** when the workspace declares data, the recognition step runs on every code run,
  including the "nothing to do" path. On that path Step 9 does not run, so the step calls
  `resolve.Resolve(syntaxFiles, ambiguityCap)` in memory for the hop edges (calls, `inferred`,
  `sharedScips`-filtered) and runs before the zero-work `RecordStageRun` so its `data` metrics
  are recorded. Storage keeps node ids stable: upsert this run's nodes, insert edges, then
  delete `data_access` edges and `origin = 'code'` nodes this run did not produce; replace
  `data_catalog_values`. Without a declaration the step is skipped entirely (FR-010, SC-005);
  if `data_access` rows remain from an earlier declaration they are cleared once.
  `completeWithoutSources` clears them too.
- **Rationale:** a declaration change with no file change must take effect without `--full`.
  Replacing everything per run is what syntax edges already do.
- **Alternatives:** fingerprint the declaration and rerun only on change (more state, little
  saving: recognition is a linear pass over facts already in memory).

## R10. Declaration placement and validation

- **Decision:** the declaration is `datastore.data` in the **workspace** config
  (`config_path` of the workspace). It applies to every member, including a member with its own
  `config_path`: `workspace.LoadMemberConfig` always takes `Datastore.Data` from the workspace
  config (a member's own file supplies everything else). A member's own `config_path` must not
  contain `datastore.data` (registry validation error). `config.Load` never fails because of
  `datastore.data` content, so `lens-mcp`, `lens-tui` and `lens status` keep working with a bad
  declaration. `DataDeclaration.Validate()` decodes the subtree strictly (unknown keys fail) and
  checks required fields, `direction` in `read|write|readwrite|none`, `language` in
  `python|csharp`, `kind` pattern, non-negative argument positions and unique names. The index
  commands (`reindex`, `bootstrap`, `index-all`, and `index-datastore` for consistency) call it
  before any stage and stop on error (FR-019).
  Shipped `configs/index.yaml` gains no declaration (FR-022); `configs/workspaces.example.yaml`
  gets a commented, generic example.
- **Rationale:** "declare once per workspace"; the catalog, access classes and consumers often
  live in different members.

## R11. Built-in SDK defaults

- **Decision:** kind `cosmos` ships defaults, overridable per kind in the declaration: a name
  declared under `sdk_methods.read` or `.write` replaces its default direction (both → readwrite),
  and `sdk_methods.ignore` removes a default. Defaults:
  - container getters: Python `get_container_client` (arg 0); .NET `GetContainer` (arg 1 when
    two arguments, else 0: the database-and-container overload names the container second).
  - reads: `read_item`, `query_items`, `read_all_items`, `query_items_change_feed`,
    `ReadItemAsync`, `ReadItemStreamAsync`, `ReadManyItemsAsync`, `GetItemQueryIterator`,
    `GetItemQueryStreamIterator`, `GetItemLinqQueryable`, `GetChangeFeedIterator`.
  - writes: `create_item`, `upsert_item`, `replace_item`, `patch_item`, `delete_item`,
    `delete_all_items_by_partition_key`, `CreateItemAsync`, `UpsertItemAsync`,
    `ReplaceItemAsync`, `PatchItemAsync`, `DeleteItemAsync`, `CreateItemStreamAsync`,
    `UpsertItemStreamAsync`, `ReplaceItemStreamAsync`, `DeleteItemStreamAsync`,
    `DeleteAllItemsByPartitionKeyStreamAsync`, `CreateTransactionalBatch`.

  A declared store kind without defaults works from its declared `sdk_methods` and
  `container_getters` alone (spec SC-007).

## R12. Census and vendored copies

- **Decision:** no census change. The declaration's `exclude.paths` (globs, doublestar, as the
  classifier already uses) removes paths from recognition, which covers a vendored copy of a
  library inside a consumer. Honouring `.gitignore` in the census stays a parked task.
- **Rationale:** keeps 003 small; the exclude also covers non-ignored copies.

## R13. MCP surface

- **Decision:**
  - `get_table_context` is replaced by `get_data_context(name, database?, kind?, repo?)`, no
    alias (pre-v1). It answers SQL tables (columns as today) and containers.
  - New `list_data_containers(database?, kind?)`, workspace-wide (FR-014).
  - `get_symbol_context` gains `data_access` (FR-013).
  - `index_status` gains a `data` block: unmatched declarations, unresolved and ambiguous
    accesses (FR-019).
  - Workspace answers fan out to every member and merge on `(kind, database, value)`; lines are
    grouped by repo, ordered by file and line, capped at 200 across groups with `truncated`
    and per-repo counts always complete (FR-011).
- **Rationale:** one question for tables and containers (FR-015). Full shapes in
  [contracts/mcp-tools.md](contracts/mcp-tools.md).

## R14. Performance check (SC-005)

- **Decision:** a Go benchmark of the recogniser over the extractor benchmark corpus, and an
  integration measurement in quickstart: index the fixture with and without a declaration and
  compare the code stage time. The recogniser is linear in facts; facts are collected only
  for call expressions, assignments inside function bodies and class-body string constants.
