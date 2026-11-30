---
description: "Task list for 003-shared-data-containers"
---

# Tasks: Shared Data Containers

**Input**: design documents in `specs/003-shared-data-containers/`: [plan.md](plan.md),
[spec.md](spec.md), [research.md](research.md), [data-model.md](data-model.md),
[contracts/](contracts/) and [quickstart.md](quickstart.md).

**Tests**: required. Constitution IV (test-first): each behaviour task is preceded by a test that
fails first. Integration tests use `//go:build integration`; the end-to-end test uses
`//go:build smoke`.

**Build stays green**: each phase ends with `make build test vet` passing. `get_table_context`
stays until T014 replaces it.

**Generic names only**: fixtures, tests, docs and examples use `shop-lib`, `orders-svc`,
`billing-svc`, `users`, `invoices`, `groups`, `main`, `archive` and similar. Never a real
company, repository, class, container or database name.

## Format: `[ID] [P?] [Story] Description`

---

## Phase 1: Setup

- [x] T001 Create `migrations/011_data_access.up.sql` and `.down.sql` per data-model.md
  § Migration 011 (`datastore_tables.database`, `.catalog`, `.catalog_member`, `.origin` with its
  CHECK, the new unique key; table `data_catalog_values` with `UNIQUE (catalog, member)`; the
  provenance CHECK with `data_access`). Integration test in
  `internal/storage/migrate_integration_test.go` (or the file existing migration tests use):
  up applies on a schema holding a migration table; existing rows get `database=''`,
  `origin='migration'`; two rows `(cosmos, main, users)` and `(cosmos, archive, users)` both
  insert; an edge with `provenance='data_access'` inserts; down restores the old unique key.
- [x] T002 [P] Create the fixture `testdata/data-workspace/` per quickstart.md § 2: members
  `shop-lib` (Python), `orders-svc` (Python), `billing-svc` (C#) and the workspace
  `index.yaml` carrying the `datastore.data` declaration of contracts/config.md (generic
  example, adapted to the fixture). Each seeded access carries a trailing comment
  `# expect: <direction> <class> <database> <container>` / `// expect: ...` (`;`-separated
  entries, `-` for an unknown database; `expect: none` for a line that must produce nothing) so
  tests can derive expectations. Include
  every case quickstart.md lists: merge (readwrite), `partition_key` (none), helper-of-helper,
  inner `archive` instance, `groups` in both databases, excluded `LocalCache`, catalog
  partition-key dict, literal `get_container_client("users")` outside any access class, local
  alias of a container object, C# delegate write, a `docstore` access through a declared-only
  SDK method (SC-007), one module-level access (FR-009), a test file with an access (FR-021,
  contributes nothing), a vendored copy of the catalog under a path the declaration excludes,
  and a helper receiving the container as a parameter (nothing recorded).

---

## Phase 2: Foundational (blocks all stories)

- [x] T003 [P] Write failing unit tests in `internal/config/data_test.go` for the declaration:
  the contracts/config.md example decodes; each validation rule of contracts/config.md
  § Validation fails with an error naming the key path (unknown key, missing `database`,
  bad `direction`, bad `kind`, getter with both `call` and `subscript`, duplicate class,
  `inner` naming an undeclared class, `container_arg: -1`); no `data` key → nil declaration.
- [x] T004 Implement `internal/config/data.go`: `DataDeclaration` and its sub-types, strict
  decode (`yaml.Node` + `KnownFields`-equivalent check for this subtree), `Validate() error`;
  wire `DatastoreConfig.Data *DataDeclaration` (`yaml:"data"`) so `config.Load` returns the
  validation error. Make T003 pass.
- [x] T005 Registry rules (research R10), test first in `internal/workspace/registry_test.go`
  with new testdata files: (a) validation fails when a member's own `config_path` carries
  `datastore.data`, with the message in contracts/config.md; (b) `LoadMemberConfig` for a
  member with its own `config_path` returns the **workspace** config's `Datastore.Data`.
  `config.Load` does not run `DataDeclaration.Validate()`.
- [x] T006 [P] Write failing extractor tests for facts (data-model.md § In-memory facts:
  `Expr`, `Call`, `Assign`, `Constant`) in `internal/syntax/python/extractor_test.go` and
  `internal/syntax/csharp/extractor_test.go`:
  - Python: `self.containers[C.users].query_items(q)` → a `Call{FromSymbol, Expr, Line}` whose
    `Expr` is `call query_items` with `Recv` the subscript of `attr self.containers` and arg
    `attr C.users`;
    `db.query(C.users, x)` args; keyword arg keeps `Key`; `c = self.containers[C.users]` →
    `Assign`; `await` transparent; class-body `users = "users"` in `class C(StrEnum)` →
    `Constant{Class: "<module>.C", Name: "users", Value: "users"}`; module-level call has
    `FromSymbol -1`; depth > 4 → `other`.
  - C#: `containers(Names.Users).UpsertItemAsync(x)`, `await repo.QueryAsync(Names.Users, q)`,
    `var c = GetContainer(Names.Users);` → `Assign`; `this.` transparent;
    `public const string Users = "users";` and `static readonly string` in a nested class →
    `Constant` with `Namespace.Outer.Names`; string literal args unquoted (incl. verbatim `@""`).
  - Existing `Refs` and `Symbols` unchanged (existing tests still pass).
- [x] T007 Implement the facts: types in `internal/syntax/syntax.go`; emission in
  `internal/syntax/python/extractor.go` and `internal/syntax/csharp/extractor.go` within the
  existing walk (no second pass). Make T006 pass; run `go test -bench . ./internal/syntax` and
  record before/after in the task report.
- [x] T008 [P] Storage, test first in `internal/storage/dataaccess_integration_test.go`
  (data-model.md § Edges written by the recogniser, § Lifecycle step 4), then
  `internal/storage/dataaccess.go`: `ReplaceDataAccess(ctx, nodes []DataNode, values
  []CatalogValue, edges []DataEdge) error` in one transaction in the step-4 order (node ids stay
  stable across runs); `ClearDataAccess(ctx)`; `UpsertDatastoreTable`/`GetDatastoreTableByName`
  target `origin='migration'` rows under the new unique key. Tests: replace twice → no
  duplicates and the same node ids; migration rows survive, including a code node
  `(postgres, '', name)` beside a migration row of the same name; edges from file sources
  store; `ClearDataAccess` leaves SQL scanner edges.
- [x] T008b Scope the other `datastore_tables` readers to `origin='migration'` (research R4),
  test first where a test file exists: knowledge `table` anchors (`internal/storage/knowledge.go`),
  hot tables (`internal/storage/inspect.go`), `lens export graph` (`internal/export/graph.go`),
  the TUI count (`internal/tui/store/pg.go`).

**Checkpoint**: `make build test vet`; integration tests for T001 and T008 pass.

---

## Phase 3: User Story 1 — Who reads and writes this container? (P1) 🎯 MVP

**Goal**: one MCP call lists every reader and writer of a container across the workspace.

**Independent test**: the smoke scenario on the fixture (T025) for `users`/`main`, `groups`
ambiguity, merge, and the SQL table on the demo repo.

- [x] T009 [P] [US1] Write failing unit tests in `internal/dataaccess/recognise_test.go`
  driving `Recognise` with hand-built `syntax.FileResult` facts (no tree-sitter), one test per
  rule of data-model.md § Recognition rules and research R7/R8:
  access method by position and by keyword; `none` method → nothing; readwrite → one access
  `readwrite`; container object via subscript, via `call` getter, via C# delegate, via local
  alias; literal getter outside an access class → ambiguous over declared databases (cap 5;
  6 databases → one access with database ''); `self.inner.query(...)` → inner class database;
  same method name on two classes, unresolved receiver → ambiguous with both databases;
  `x = MainDb()` in the same function → that class; reference rule; catalog-own-file uses,
  excluded class and `exclude.paths` → nothing; module-level → `FromSymbol -1`; Python
  `from pkg.catalog import Containers as C` and C# `using` / nested catalog resolve; helper hops
  1, 2, 3 propagate as inferred with `Via`, hop 4 does not, ambiguous call edges never
  propagate, a caller with its own direct access keeps only the direct one; built-in Cosmos
  directions (research R11) and a declared-only kind (`docstore`).
- [x] T010 [US1] Implement `internal/dataaccess/`: `declaration.go` (compile
  `config.DataDeclaration` into lookup maps, merge defaults), `defaults.go` (research R11
  lists), `recognise.go` (`Recognise(files []syntax.FileResult, calls []resolve.Edge,
  decl *Compiled) Result`, types per data-model.md § Recogniser output). No tree-sitter
  imports. Make T009 pass. Add `BenchmarkRecognise` over the fixture's facts.
- [x] T011 [US1] Indexer data step, integration test first, in `internal/indexer/indexer.go`
  (data-model.md § Lifecycle; research R9): after Step 9 and also on the "nothing to do" path
  (before its zero-work `RecordStageRun`; hop edges from an in-memory `resolve.Resolve` there),
  when the workspace declares data (`LoadMemberConfig` supplies it to every member): run
  `Recognise` with the inferred `calls` edges (from `resolveSyntaxEdges`, `sharedScips`-filtered),
  map `FromSymbol` to symbol ids by SCIP
  (`GetSymbolIDsByLanguage`), file sources to file ids, write via `ReplaceDataAccess`; record
  run metrics `data` (data-model.md § Lifecycle step 5). Without a declaration call
  `ClearDataAccess` (also from `completeWithoutSources`) and log
  `data access: no declaration, skipped`. `Options` gains the compiled declaration;
  `cmd/lens/main.go` passes it and adds `{"reads_table","data_access",...}` rows to the
  provenance table. Integration test in `internal/indexer/indexer_integration_test.go`: index
  the fixture's `shop-lib` alone → expected nodes and edges; re-run with no change → same
  rows; remove the declaration → rows gone.
- [x] T012 [US1] Storage queries, integration test first, for answers in `internal/storage/dataaccess.go`:
  `CatalogValues(ctx) ([]CatalogValue, error)`; `DataNodes(ctx, filter) ([]DataNode, error)`;
  `DataAccessLines(ctx, nodeIDs []int64) ([]DataAccessLine, error)` returning per edge: edge
  type, class, provenance, properties, source symbol (name, kind, scip, file, line) or file
  path. Integration tests alongside T008's.
- [x] T013 [US1] Write failing tests for `get_data_context` (contracts/mcp-tools.md) in
  `internal/mcpserver/data_integration_test.go` against a two-member workspace built from the
  fixture: exact payload for `users`/`main` (grouping, ordering, `both` merge, counts,
  references group, `via`, ambiguous lines under each candidate database);
  `groups` without database → `ambiguous` with two candidates; cap 200 with true counts and
  `truncated`; a SQL table from migrations → same readers/writers as `get_table_context` gave
  (FR-015); unresolved catalog member listed; `not_found`. Key-set test in
  `internal/mcpserver/types_test.go` for `DataContextPayload`.
- [x] T014 [US1] Implement `get_data_context` in `internal/mcpserver/{tools,workspace,
  handlers,types}.go`: fan out to members (default every member), map catalog nodes to values
  across members (research R6), merge on `(kind, database, value)`, build the payload and
  text. Remove `get_table_context`, `TableContextPayload` and their tests; move the SQL path
  under the new tool; update `toolnames.go`, the two hook texts in
  `agent/claude/settings-snippet.json` and the suggestion in `internal/report/derive.go`
  (test in `internal/report`). Make T013 pass.

**Checkpoint**: US1 answers on the fixture via an integration test.

---

## Phase 4: User Story 2 — Declare once (P1)

**Goal**: declarations drive recognition; problems surface early or in status.

**Independent test**: no declaration → no containers; malformed → `lens reindex` exits non-zero
before indexing while `lens-mcp` still starts; unmatched → reported by `index_status`.

- [x] T015 [P] [US2] Test in `cmd/lens` (existing CLI test file for index errors, or a new
  `index_config_test.go`): a workspace config with a malformed `datastore.data` makes
  `reindex`, `bootstrap`, `index-all` and `index-datastore` fail before any stage runs,
  printing the key path; exit code per the `docs/operations.md` exit-code table.
- [x] T016 [US2] Make T015 pass in `cmd/lens/*.go`: call `DataDeclaration.Validate()` once per
  command before any member runs.
- [x] T017 [P] [US2] Failing tests for `index_status` additions (contracts/mcp-tools.md
  § index_status) in `internal/mcpserver/status_test.go` and an integration test: member
  `data` block from run metrics; `data_declarations_unmatched` computed as declarations no
  member matched (declaration ids from `Result.MatchedDecls`, research R13); `unresolved`
  computed at query time across members' `data_catalog_values`.
- [x] T018 [US2] Implement T017 in `internal/mcpserver/status.go`, `internal/workspace/status.go`
  and the run-metrics read path; `lens status --json` shows the same `data` block.

---

## Phase 5: User Story 3 — What data does this symbol touch? (P2)

- [x] T019 [P] [US3] Failing test in `internal/mcpserver/data_integration_test.go`:
  `get_symbol_context` on the fixture's C# writer → `data_access` with the write; on a
  helper-of-helper → inferred line with `via`; a Go symbol with SQL scanner edges →
  `data_access` with its table reads/writes. Key-set test update.
- [x] T020 [US3] Implement `SymbolContextPayload.DataAccess` in
  `internal/mcpserver/{handlers,types}.go` (outgoing data edges of the resolved target,
  catalog values mapped across the workspace).

---

## Phase 6: User Story 4 — Workspace container list (P3)

- [x] T021 [P] [US4] Failing test: `list_data_containers` payload on the fixture
  (contracts/mcp-tools.md): `main` and `archive` apart, counts (distinct sources, references
  separate, `both` counted in each), repos, SQL tables listed under `postgres`; filters
  `kind`/`database`; key-set test.
- [x] T022 [US4] Implement `list_data_containers` in `internal/mcpserver/{tools,workspace,
  handlers,types}.go` and `toolnames.go`.

---

## Phase 7: End to end, docs and polish

- [x] T023 [P] `internal/smoketest/data_smoke_test.go` (`//go:build smoke`): build the three
  git repos from `testdata/data-workspace/`, index with the fake Ollama, assert through MCP
  every `expect:` comment of the fixture appears exactly once with its direction and class
  and nothing else for `users`/`main` (SC-001); SC-002 exclusions; SC-007 docstore line;
  SC-004 (edit the catalog value in `shop-lib`, re-index only `shop-lib`, `orders-svc` lines
  follow); existing smoke tests' SQL table assertions switch to `get_data_context` (SC-006).
- [x] T024 Docs (constitution VI, VIII): `docs/operations.md` (declaration config,
  `get_data_context`, `list_data_containers`, `get_symbol_context.data_access`,
  `index_status.data`, changes-table row for the `get_table_context` removal);
  `docs/internals.md` (data-access step, `datastore_tables` columns, `data_catalog_values`,
  provenance); `docs/architecture.md` (data layer line); `agent/skills/use-projectlens/SKILL.md`
  (ask `get_data_context` before changing shared data; ambiguous → pass `database`);
  `docs/AGENT_SETUP.md` (it names `get_table_context` in its tool table and hook table); `CLAUDE.md` Design Decisions
  (data-container model); `configs/workspaces.example.yaml` commented generic example;
  `docs/2026-05-22-confidence-and-provenance-design.md` provenance list.
- [x] T025 `docs/tasks.md`: mark spec 003 Active→Done row linking `specs/003-shared-data-containers/`,
  and add the follow-up rows (P1 spec 004 consumer tracing through another repo's library
  helper; P1 SQL/ORM data access from C#/Python onto the same data nodes — raised from P2
  because relational stores are the common case; P1 cross-service HTTP/REST edges; P2
  TypeScript/JavaScript; P2 Python project roots inside a monorepo; P3 containers in
  `lens export graph` and as knowledge anchors; P3 blob containers; P3 API contracts from
  design documents; P3 honour `.gitignore` in the census).
- [x] T026 Gate: `gofmt -l .` empty; `make build test vet`; `go vet -tags integration ./...`;
  `go vet -tags smoke ./...`; `CGO_ENABLED=0 go build ./cmd/lens-mcp ./cmd/lens-tui`;
  `make test-int`; `make smoke`; quickstart.md § 5 timing recorded in the PR description.

---

## Dependencies

- T001 → T008 → T008b, T011, T012. T003 → T004 → T005, T010, T016. T006 → T007 → T010.
- T002 is needed by T011, T013, T017, T019, T021, T023.
- US1 (T009–T014) before US2's status work (T017–T018), US3 (T019–T020) and US4 (T021–T022).
- T023–T026 last.

## Parallel examples

- Phase 2: T003, T006 and T008 touch different packages and can run side by side.
- After T014: T017, T019 and T021 are independent test-first tasks.

## Implementation strategy

MVP is Phase 1–3: the fixture answers "who reads and writes `users`" through `get_data_context`.
Each later phase adds one surface and keeps the build green.
