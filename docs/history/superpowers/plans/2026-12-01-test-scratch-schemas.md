# Integration Tests On Scratch Schemas Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Every integration test runs in its own dropped-at-the-end schema. Legacy `public`-schema code is removed. A guard proves two runs on a fresh database leave nothing behind.

**Architecture:** A shared `internal/testdb` package migrates a uniquely named schema per test and drops it in Cleanup. `internal/storage` keeps one in-package copy, because importing `testdb` there would be a cycle. The `mcpserver` handler tests index `testdata/smoke-repo` instead of reading leftover rows. A script runs `make test-int` twice on a fresh database and checks for leftovers, and CI runs that script.

**Tech Stack:** Go, pgx/v5, Postgres 16 + pgvector, GitHub Actions.

**Spec:** `docs/history/superpowers/specs/2026-12-01-test-scratch-schemas-design.md`

**Branch:** `test-scratch-schemas` from up-to-date `main`.

## Global Constraints

- No backward compatibility. Callers are changed in the same task that changes an API.
- Every scratch schema name starts with `it_`. That makes a leak from a killed run easy to spot.
- No test reads or writes a project table through an unscoped pool. `storage.ConnectRoot` in tests comes only from `testdb.Root`, or from `internal/storage`'s in-package helper.
- No hardcoded DSN in any test. The URL comes only from `PROJECTLENS_DATABASE_URL`.
- Fixture names stay generic (`Widget`, `widget`, `alpha`). No `SupplierFunding` or other customer-shaped names anywhere.
- Errors are wrapped as `fmt.Errorf("context: %w", err)`. Schemas are quoted via `storage.QuoteSchema`.
- Commit messages are one line, with no body and no trailer.
- Per-package check: `go test -tags integration -count=1 ./<pkg>/...` with `PROJECTLENS_DATABASE_URL` set (the Makefile default is fine). `go vet ./...` and `gofmt -l .` must be clean before each commit.

## Review Focus

1. **Packages run concurrently on one database.** `go test ./...` does this. On a fresh database two pools can race on `CREATE EXTENSION vector` and one fails with a duplicate-key error. `testdb.Root` creates the extension under `pg_advisory_lock`, so the race can't happen. Task 1 test: `TestRootCreatesVectorConcurrently` (8 goroutines, no error).
2. **A long prefix pushes the schema name past 63 bytes.** Postgres truncates it, and the drop then misses. `SchemaName` fails the test when a prefix is longer than 24 bytes. Task 1 test: `TestSchemaNameValidAndUnique`.
3. **Cleanup order.** A drop registered before the root pool's `Close` runs on a closed pool and leaks silently. Task 1 test: `TestScratchDroppedAfterTest` checks from a separate pool that the schema is gone.
4. **The TUI reads table sizes from the wrong schema.** The pool's search path is `<schema>,public`. Task 4 test: `TestPGStore_StorageSizesFromMemberSchema` asserts a non-zero size for `files` in the scratch schema.
5. **A test that skips looks like a pass.** The five rot tests must run on the fixture, not skip. Task 5 asserts concrete values and removes every "no indexed data" skip.

---

### Task 1: `testdb` package, `ConnectRoot` rename, in-package storage helper

**Files:**
- Create: `internal/testdb/testdb.go`, `internal/testdb/testdb_integration_test.go`
- Create: `internal/storage/scratch_integration_test.go`. Move `scratchDB` here from `edges_integration_test.go:465-492`.
- Modify: `internal/storage/db.go:21-28`, renaming `Connect` to `ConnectRoot`. Doc: "unscoped pool for migrations, sync and DDL; never for project tables".
- Modify: every `storage.Connect(` caller (`cmd/lens/scope.go:139` and all test files). This is a mechanical rename. The tests are ported properly in later tasks.

**Interfaces (Produces):**
```go
package testdb
func URL(t testing.TB) string                                            // env or t.Skip
func Root(t testing.TB) *storage.DB                                      // ConnectRoot; ensures vector ext under pg_advisory_lock; Close in Cleanup
func SchemaName(t testing.TB, prefix string) string                      // "it_<prefix>_<unixnano>_<8 hex>"; t.Fatal if len(prefix) > 24
func Scratch(t testing.TB, prefix string) *storage.DB                    // migrations.FS
func ScratchFrom(t testing.TB, prefix string, m fs.FS) (*storage.DB, string)
func DropOnCleanup(t testing.TB, root *storage.DB, schemas ...string)    // DROP SCHEMA IF EXISTS … CASCADE, registered after root's Close
```
In-package (`package storage`): `func scratchDB(t *testing.T, prefix string) *DB` with the same rules.

- [ ] **Step 1: Write failing tests in `testdb_integration_test.go`.**
  - `TestSchemaNameValidAndUnique`: 1000 names. All are unique, all pass `projects.ValidateStorageSchema`, all start with `it_`.
  - `TestScratchDroppedAfterTest`: in `t.Run("inner", …)`, capture the schema from `ScratchFrom`. After the subtest returns, query `pg_namespace` through a fresh `Root` and expect 0 rows.
  - `TestScratchIsMigratedAndPinned`: `SELECT current_schema()` equals the name, and `SELECT count(*) FROM files` is 0.
  - `TestRootCreatesVectorConcurrently`: 8 goroutines call the extension-ensure path, and none returns an error.
- [ ] **Step 2: Run them.** Run `go test -tags integration -count=1 ./internal/testdb/`. Expected: FAIL (package missing).
- [ ] **Step 3: Implement `testdb.go`, the `ConnectRoot` rename and `scratch_integration_test.go`.** `testdb.go` carries no build tag, so `go vet ./...` type-checks it.
- [ ] **Step 4: Run.** Run `go build ./... && go vet -tags integration ./... && go test -tags integration -count=1 ./internal/testdb/`. Expected: PASS.
- [ ] **Step 5: Commit.** `git commit -m "test: add testdb scratch-schema helper and rename storage.Connect to ConnectRoot"`

### Task 2: Port `internal/storage` tests

**Files:** every `internal/storage/*_integration_test.go`.
- Delete: `connectForIntegration` (`history_integration_test.go:22-40`), `dbURL` (`knowledge_integration_test.go:19`), `openIntegration` (`inspect_integration_test.go:14`), `migrateScratchSchema`/`scratchSchemaName` (`db_migrate_integration_test.go`), `cleanupContextMarker`, and every marker-based `DELETE` cleanup.
- `package storage` files use `scratchDB`. `package storage_test` files use `testdb`.
- Replace fixed schema names (`ri_proj_a`, `ri_iso_*`, `ri_reuse`, `ri_scopetest`, …) with `testdb.SchemaName`, plus `DropOnCleanup` where a test creates schemas itself.
- `TestConnectScopedFailsOnMissingSchema` uses `testdb.SchemaName` for a schema it never creates.

**Interfaces (Consumes):** Task 1.

- [ ] **Step 1: Port `TestKnowledgeRoundtrip` to `scratchDB`.** Assert that the seeded entry is the top hit of its vector search, with exactly the seeded row count (no leftover rows).
- [ ] **Step 2: Port the remaining files.** `inspect`: delete the "wipes test tables" step from `seedInspectFixture` and assert exact counts.
- [ ] **Step 3: Run.** Run `go test -tags integration -count=1 ./internal/storage/`. Expected: PASS, no skips. `grep -rn 'ri_\|ConnectRoot' internal/storage/*_test.go` shows only `scratch_integration_test.go`, and `db_scoped`, which tests `ConnectRoot` itself.
- [ ] **Step 4: Commit.** `git commit -m "test: run storage integration tests in scratch schemas"`

### Task 3: `writelock`: drop the `public` lock id, port tests

**Files:**
- Modify: `internal/storage/writelock/lock.go:16-38`. Remove the exported `LockID`; it becomes an unexported `lockSeed` with the same value. `LockIDFor(schema string) (int64, error)` returns an error for `""`, hashes every other schema, and has no `public` case.
- Modify: `acquire.go`, `force.go`, `active.go` to propagate that error.
- Modify: `lock_test.go`, and port `integration_test.go` (`newTestDB` becomes `testdb.Scratch`, with no `DELETE FROM index_locks`), `active_integration_test.go`, `knowledge_race_test.go`, `cross_schema_integration_test.go` (unique names via `SchemaName`) and `cli_integration_test.go`.

- [ ] **Step 1: Rewrite `TestLockID_IsStableNonZero` as `TestLockIDFor`.**
  - It is deterministic for a schema.
  - It differs across `project_a` and `project_b`.
  - `LockIDFor("")` returns an error.
  - `LockIDFor("public")` returns a hash, not the seed.
  - Add `TestAcquireRejectsEmptySchema` (integration): `Acquire(ctx, db, "x", "")` errors.
- [ ] **Step 2: Run.** Run `go test ./internal/storage/writelock/`. Expected: FAIL.
- [ ] **Step 3: Implement it and port the integration tests.**
- [ ] **Step 4: Run.** Run `go build ./... && go test -tags integration -count=1 ./internal/storage/writelock/`. Expected: PASS.
- [ ] **Step 5: Commit.** `git commit -m "refactor(writelock): remove the public-schema lock id; tests on scratch schemas"`

### Task 4: Report schema, TUI sizes, port the other packages' tests

**Files:**
- Modify: `internal/report/report.go:70-81`. `NewBuilder(db, insp, repoPath, schema string, opts Options)`. Delete `WithSchema`. Update the caller in `cmd/lens/report.go:50`.
- Modify: `internal/tui/store/pg.go:144`, changing `n.nspname = 'public'` to `n.nspname = current_schema()`.
- Port to `testdb`:
  - `internal/history/indexer_integration_test.go`
  - `internal/report/builder_integration_test.go`
  - `internal/export/graph_integration_test.go`
  - `internal/tui/store/pg_integration_test.go`
  - `internal/indexer/indexer_integration_test.go`
  - `internal/retrieval/*_integration_test.go` (delete its `scratchDB`)
  - `internal/workspace/fixture_integration_test.go`
  - `cmd/lens/*_integration_test.go` (`interrupt`, `migrate_embed`, `status`, `workspace_index` and `knowledge` use `testdb.Root` and `DropOnCleanup`; keep `dropWorkspaceSchemas` if it drops by slug)
  - `internal/mcpserver` files other than `handlers_integration_test.go`: `data`, `multilang`, `workspace`, `workspace_perf`, `knowledge_workspace`, `knowledge_concurrency`
  - Remove the `testDB` constant and every `localhost:5433` literal in tests.

- [ ] **Step 1: Write `TestPGStore_StorageSizesFromMemberSchema` in `pg_integration_test.go`.** On a `testdb.Scratch` schema with one seeded file, `Storage(ctx)` reports a `files` size greater than 0. Port `TestPGStore_AllSnapshots` to a scratch pool in the same edit.
- [ ] **Step 2: Run.** Run `go test -tags integration -count=1 ./internal/tui/store/`. Expected: FAIL (size 0).
- [ ] **Step 3: Implement the `pg.go` and `report.go` changes, then port the listed tests.**
- [ ] **Step 4: Run.** Run `go build ./... && go test -tags integration -count=1 ./internal/history/ ./internal/report/ ./internal/export/ ./internal/tui/... ./internal/indexer/ ./internal/retrieval/ ./internal/workspace/ ./cmd/lens/ ./internal/mcpserver/ -skip 'TestIntegration_'`. Expected: PASS. `handlers_integration_test.go` tests (all named `TestIntegration_*`) wait for Task 5.
- [ ] **Step 5: Commit.** `git commit -m "fix: read TUI sizes and report locks from the member schema; tests on scratch schemas"`

### Task 5: `mcpserver` handler tests on the smoke fixture

**Files:**
- Modify: `internal/mcpserver/handlers_integration_test.go`. Replace `setupIntegrationServer`, `setupKnowledgeServer` and the inline `storage.Connect` sites at `:626`, `:708` and `:920`. Delete the Ollama client.

**Interfaces:**
- Consumes: `testdb.Scratch`, plus `copyFixtureRepo` from `multilang_integration_test.go`, `indexer.New`, `history.IndexHistory` and `newTestServer`.
- Produces: `func handlersServer(t *testing.T, opts fixtureOpts) *testServer` with `type fixtureOpts struct{ embedder bool; repoPath bool }`. `embedder` wires `stubEmbedder` into both the indexer and the server. `repoPath` passes the fixture repo path to the server.

**Fixture:**
1. Copy `testdata/smoke-repo`.
2. Add 3 commits, each touching both `widget/widget.go` (a comment line) and `main.go`.
3. Index it with `stubEmbedder`. Give `stubEmbedder` an `EmbedIdentity()` if it lacks one.
4. Run `history.IndexHistory` with `CouplingMinCoChanges: 2`.

**Inputs to swap:**

| Old input | New input |
|---|---|
| `SupplierFunding` | `Widget` |
| `supplierfunding` | `widget` |
| `pkg/datamodel/tables/supplier_funding.go` | `widget/widget.go` |
| `Store` | a Go symbol from `main.go` or `widget` |
| semantic query | any text; the stub returns the same vector for every input |

- [ ] **Step 1: Rewrite the five rot tests.** Each asserts concrete values, not "contains or not found":
  - `TestIntegration_SearchGoContext_Lexical`: some hit is in `widget/widget.go`.
  - `TestIntegration_GetSymbolContext_StructuredShape`: `Target.Evidence.FilePath == "widget/widget.go"`.
  - `TestIntegration_GetChangeHistory_BySymbol_NoRepoPath`: at least 4 commits (fixture plus 3).
  - `TestIntegration_GetChangeHistory_Structured`: `TargetKind == "file"` and at least 4 commits.
  - `TestKnowledgeRoundtrip` is already done in Task 2.
- [ ] **Step 2: Rewrite the remaining tests in the file onto the fixture.** Delete every "no indexed data", "no candidate … in the current index" and "no SupplierFunding symbol" skip. `GetCoupling*` asserts the `widget/widget.go` and `main.go` pair. The `SaveKnowledge*` tests use `handlersServer(t, fixtureOpts{embedder: true})`, or `false` where they test the no-embedder path.
- [ ] **Step 3: Run.** Run `go test -tags integration -count=1 -v ./internal/mcpserver/ 2>&1 | grep -E '^(--- (FAIL|SKIP)|ok|FAIL)'`. Expected: `ok`, and no `SKIP` lines with Ollama unreachable.
- [ ] **Step 4: Commit.** `git commit -m "test: mcpserver handler tests index the smoke fixture instead of leftover data"`

### Task 6: Leftover guard and CI job

**Files:**
- Create: `scripts/test-int-clean.sh` (bash, `set -euo pipefail`). It:
  1. Builds an admin URL from `PROJECTLENS_DATABASE_URL` and creates the database `projectlens_it_$$`. Use `psql "$URL" -c 'CREATE DATABASE …'`.
  2. Sets a trap that drops that database on exit.
  3. Runs `make test-int` twice with `PROJECTLENS_DATABASE_URL` pointing at it.
  4. Fails, printing what is left, if `SELECT nspname FROM pg_namespace WHERE nspname NOT LIKE 'pg\_%' AND nspname NOT IN ('public','information_schema')` returns rows, or if `public` holds any table (`information_schema.tables`).
- Modify: `Makefile`. Add `test-int-clean: ## Run integration tests twice on a fresh database and fail on leftovers (requires DB)` and add it to `.PHONY`.
- Modify: `.github/workflows/ci.yml`. Add job `integration`, copying the smoke job's service, env and setup, with the step `make test-int-clean` and `timeout-minutes: 20`.

- [ ] **Step 1: Temporarily add a test that creates `it_leak` without dropping it, then run `make test-int-clean`.** Expected: FAIL naming `it_leak`. Remove the test.
- [ ] **Step 2: Run `make test-int-clean`.** Expected: exit 0, two full runs.
- [ ] **Step 3: Commit.** `git commit -m "ci: run integration tests twice on a fresh database and fail on leftovers"`

### Task 7: Delete unreachable code

These were found by `deadcode -test ./...`. A grep confirmed that each has no caller in any file, integration tests included.

**Files:**
- `cmd/lens/scope.go`: `CmdStorage.Catalog` (`:172`), `openWorkspace` (`:215`)
- `internal/logger/logger.go:43`: `Error`
- `internal/mcpserver/workspace.go:116-120`: `Workspace.Slug`, `Workspace.Members`
- `internal/retrieval/lexical.go:235-265`: `symbolRecordToSearchResult`, `deref`
- `internal/tui/components/jobdrawer/jobdrawer.go:38`: `Model.Toggle`
- `internal/agentsetup/resolve_test.go:46`: `evalDir`

- [ ] **Step 1: Delete them, plus any import that becomes unused.**
- [ ] **Step 2: Run.** Run `go build ./... && go vet ./... && go vet -tags integration ./... && go test ./...`. Expected: PASS.
- [ ] **Step 3: Commit.** `git commit -m "chore: delete unreachable functions"`

### Task 8: Drop the `index_runs` legacy counters

**Files:**
- Create: `migrations/012_drop_run_counters.{up,down}.sql`
- Modify: `internal/storage/indexruns.go`, `internal/indexer/indexer.go:640-652`, `cmd/lens/main.go:455-615,720-790` (`stageOutcome` loses `FilesProcessed`), `internal/indexstate/types.go:29`, `internal/workspace/status.go:233`, `internal/report/report.go:106`, `internal/tui/store/{types,pg}.go`, `internal/tui/sections/{pipeline/card.go,health/view.go,runs/update.go,runs/view.go}`, `internal/mcpserver/tools.go:180`
- Tests: `internal/storage/records_test.go`, `internal/report/stage_test.go`, `internal/mcpserver/types_test.go`, TUI `model_test.go` files, the integration tests in the file list from `grep -rln 'FilesProcessed\|SymbolsExtracted\|EdgesCreated' --include='*.go' .`

**Interfaces:**
- Produces: `func (db *DB) CompleteRun(ctx context.Context, runID int64, metrics map[string]any) error`; `RecordStageRun(ctx, commitSHA, stage, status string, started, completed time.Time, providers RunProviders, metrics map[string]any, errText string) error`; `var StageItemsKey = map[string]string{"code":"files","datastore":"tables","history":"commits","embed":"chunks","summarize":"packages"}`; `func (r IndexRunRecord) Items() int` (0 when the key is absent or not a number; handles `int` and `float64` from JSON); `func MetricInt(m map[string]any, key string) int` (the shared reader). `indexstate.StageFreshness.Metrics map[string]any \`json:"metrics,omitempty"\``. TUI `StageStat.Items int` and `StageStat.ItemsLabel string`; `HealthSnapshot` and `IndexRun` carry `Metrics map[string]any`.

- [ ] **Step 1: Write the failing tests.** `TestIndexRunItems` (unit, `records_test.go`): `{Stage:"history", Metrics:{"commits":float64(7)}}.Items() == 7`; `{Stage:"code", Metrics:{"files":3}}.Items() == 3`; an unknown stage or missing key gives 0. `TestMigrationDropsRunCounters` (integration, `internal/storage`): after `scratchDB`, `information_schema.columns` for `index_runs` has none of the three columns. Update the pipeline card test: a history stage with `Items: 4` renders `commits: 4`.
- [ ] **Step 2: Run.** `go test ./internal/storage/ -run TestIndexRunItems`. Expected: FAIL (undefined).
- [ ] **Step 3: Implement.** Migration up: `ALTER TABLE index_runs DROP COLUMN files_processed, DROP COLUMN symbols_extracted, DROP COLUMN edges_created;`. Down adds them back `INTEGER NOT NULL DEFAULT 0`. Change the signatures and every caller. TUI SQL selects `metrics` and derives the numbers in Go via `storage.MetricInt` (no `metrics->>` SQL). Pipeline card shows `<label>: N` and the "N files indexed" subtitle for code; the zero-hint subtitles key off `Items`. Health and runs read `files`/`symbols`/`edges` from code-stage metrics and show "—" for non-code stages instead of 0. `tools.go:180`: `stages.<stage>.{status, age_minutes, completed_at, metrics}`.
- [ ] **Step 4: Run.** `go build ./... && go vet ./... && go vet -tags integration ./... && go test ./...`, then `go test -tags integration ./internal/storage/ ./internal/workspace/ ./internal/report/ ./internal/tui/... ./cmd/lens/ ./internal/indexer/ ./internal/mcpserver/`. Expected: PASS. `grep -rn 'files_processed\|symbols_extracted\|edges_created\|FilesProcessed' --include='*.go' . | grep -v 'indexer.Stats\|stats\.FilesProcessed\|s\.FilesProcessed'` shows only `indexer.Stats` (the in-memory run stats keep their names).
- [ ] **Step 5: Commit.** `git commit -m "feat!: drop the index_runs legacy counters; stage counts come from metrics"`

### Task 9: Docs and task list

**Files:**
- `docs/tasks.md`: delete the two rows at `:47` and `:54`.
- `docs/operations.md` (Make targets near `:287`): add `make test-int-clean`. Add one sentence: integration tests create and drop their own `it_*` schemas, and leftovers come only from a killed run, which `DROP SCHEMA it_… CASCADE` removes.
- `docs/internals.md:327`: change `storage.Connect` to `storage.ConnectRoot`. `docs/internals.md:205` (`index_runs` row): drop the `files_processed` shim sentence; counts live in `metrics` (migration 012).
- `docs/operations.md` and `agent/skills/use-projectlens/SKILL.md`: wherever `index_status` / `lens status --json` stage fields are described, `files_processed` becomes `metrics` (Task 8 break).
- `AGENTS.md`, Code Conventions: add "Integration tests get their database from `internal/testdb` (a scratch schema per test, dropped at the end); never the `public` schema or a hardcoded DSN."
- `.specify/memory/constitution.md`: add the same rule only if it already lists test rules; otherwise leave it.
- Move the design and this plan to `docs/history/superpowers/` in the same PR, since the work ships with it.

- [ ] **Step 1: Make the edits.** `grep -rn 'storage\.Connect\b\|LockID\b\|WithSchema' docs AGENTS.md` returns nothing.
- [ ] **Step 2: Commit.** `git commit -m "docs: integration tests use scratch schemas; close the two test-debt rows"`

### Finish (controller)

1. Run `make fmt vet test`, `make test-int-clean` and `make smoke`, all green.
2. Whole-branch review.
3. Push and open the PR (no attribution line). Watch CI until both `build-and-test` and `integration` pass.
4. Clean the dev database. The user authorized this.
   - List the targets first: tables in `public`, and schemas matching `ri\_%` or `it\_%`.
   - Then `DROP TABLE … CASCADE` for each `public` table, and `DROP SCHEMA … CASCADE` for each listed schema.
   - Keep `ws_*`, `public` itself and the `vector` extension.
   - Report what was dropped.
