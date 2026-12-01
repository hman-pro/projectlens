# Integration tests on scratch schemas, legacy `public` code removed

Closes two `P2` rows in `docs/tasks.md`: "Port integration tests off the `public` schema" and
"Test rot". Background: research R16 in `specs/002-workspaces/`.

## Problem

- About 20 integration test files read and write project tables in `public`, through
  `storage.Connect`, a raw `pgxpool.New`, or a hardcoded DSN
  (`localhost:5433/projectlens`) that ignores `PROJECTLENS_DATABASE_URL`. Nothing migrates
  `public` any more (`DB.Migrate` is gone), so these tests fail on a clean database and pass
  on a dev database only because of leftover rows.
- Five tests depend on that leftover state: `TestKnowledgeRoundtrip` (other rows crowd its
  top-10 vector search) and four `mcpserver` handler tests that need legacy `SupplierFunding`
  data. Most other handler tests skip with "no indexed data".
- The scoped pattern (migrate a schema, pin a pool, drop at the end) has been copied about six
  times. The copies drifted: `db_migrate_integration_test.go` and the `writelock` cross-schema
  test use fixed schema names and `defer root.Close()` before `t.Cleanup`, so the
  `DROP SCHEMA` runs on a closed pool and fails silently. Nine `ri_*` schemas have leaked
  into the dev database this way.
- Production code still carries `public` special cases left over from single-tenant mode:
  - `writelock.LockIDFor("")` and `LockIDFor("public")` return a legacy constant.
  - `report.NewBuilder` defaults its schema to `public`.
  - The TUI Storage view reads table sizes from `public`. This is a live bug: the row
    counts come from the member schema, but the sizes come from `public`.
- CI runs only `make smoke` against Postgres, so nothing would stop this from regressing.

## Decision

Approach A: one shared helper package, `internal/testdb`. Every test gets a fresh, uniquely
named schema. The schema is migrated, a pool is pinned to it, and it is dropped when the test
ends. Tests are isolated because each one starts from an empty schema, not because each one
deletes its own rows afterwards.

No backward compatibility is kept. The project is pre-v1, and the user said to remove all
legacy code.

### `internal/testdb`

| Function | Does |
|---|---|
| `URL(t testing.TB) string` | `PROJECTLENS_DATABASE_URL`, or `t.Skip` when unset |
| `Root(t testing.TB) *storage.DB` | Unscoped pool for DDL only; closed in Cleanup |
| `SchemaName(t testing.TB, prefix string) string` | `it_<prefix>_<unixnano>_<8 hex>`, valid for `projects.ValidateStorageSchema`; prefix at most 24 bytes |
| `Scratch(t testing.TB, prefix string) *storage.DB` | Fresh schema migrated with `migrations.FS`, pool pinned to it, schema dropped in Cleanup |
| `ScratchFrom(t testing.TB, prefix string, m fs.FS) (*storage.DB, string)` | Same, with a chosen migration set (migration tests); returns the schema name |
| `DropOnCleanup(t testing.TB, root *storage.DB, schemas ...string)` | Drops the named schemas (`CASCADE`) in Cleanup, for tests that create schemas themselves (workspaces, catalogs) |

Cleanup order matters. Cleanups run last-in, first-out, so `Root` registers `Close` first and
every drop is registered after it. That way each drop runs before the pool closes.

`internal/storage`'s own tests (`package storage`) cannot import `testdb`, because that would
be an import cycle. They keep one in-package `scratchDB` in
`internal/storage/scratch_integration_test.go`, with the same naming and cleanup order.

### Legacy removal (breaking)

- `storage.Connect` is renamed to `storage.ConnectRoot`, and its doc says "DDL, migrations
  and sync only; never project tables".
- `writelock`: the `public`/empty special case and the exported `LockID` constant are
  removed. Every schema hashes. An empty schema is a programming error: it returns an error
  from `Acquire`, `ForceUnlock` and `IsWriterActive`; `LockID` becomes an unexported seed.
- `report.NewBuilder(db, insp, repoPath, schema, opts)` takes the schema, and `WithSchema`
  is deleted.
- TUI `PG.Storage` reads sizes from `current_schema()`, not `'public'`.
- All hardcoded test DSNs are removed. `make test-int` already supplies the default URL.
- The `mcpserver` handler tests index `testdata/smoke-repo`, which has extra commits to give
  history and coupling data. They use the `Widget` symbol, the `widget` package and the
  `widget/widget.go` path, and a stub embedder instead of live Ollama. No test depends on
  `SupplierFunding` or on Ollama.

### `index_runs` counters (breaking)

`index_runs.files_processed`, `symbols_extracted` and `edges_created` predate the `metrics`
JSONB column (migration 008). Every stage writes its real counts to `metrics`. The code stage
writes `files`, `symbols`, `edges` and `chunks`; datastore writes `tables`; history writes
`commits`; embed writes `chunks`; summarize writes `packages`. The columns are only a shim that
holds one "representative" number per stage. So `files_processed` holds commits for history
and chunks for embed.

- Migration `012_drop_run_counters` drops the three columns. Its down migration adds them back
  with `DEFAULT 0`.
- `storage.CompleteRun(ctx, runID, metrics)` and `RecordStageRun` lose their counter
  arguments. `IndexRunRecord` loses the three fields and gains `Items() int`, which reads the
  stage's primary metric (`storage.StageItemsKey`: code `files`, datastore `tables`, history
  `commits`, embed `chunks`, summarize `packages`).
- `indexstate.StageFreshness.FilesProcessed` (`files_processed`) becomes `Metrics`
  (`metrics`). This is in `index_status`, `lens status --json` and `lens report`. It is an
  agent-facing break: `docs/operations.md`, the `index_status` description in `tools.go` and
  the use-projectlens skill change in the same PR.
- The TUI reads `metrics`. The pipeline cards use `Items()` with a per-stage label
  (`files`, `tables`, `commits`, `chunks`, `packages`). Health and runs show code-stage
  `files`/`symbols`/`edges` from `metrics`.

### Guard

`scripts/test-int-clean.sh` is called by a new `make test-int-clean` target. It:

1. Creates a fresh database `projectlens_it_<pid>`.
2. Runs `make test-int` against it twice.
3. Fails if any schema other than `public` remains, or `public` holds any table.
4. Drops the database.

A new CI job, `integration`, runs this target against the pgvector service. A test that
touches `public` fails on its own, because `public` has no tables.

### Out of scope

- The classifier's legacy substring semantics. That is a config behavior, not schema
  legacy.
- The smoke test, which already creates its own database.

These can be logged as follow-ups if wanted.

### Dev database

After the PR's tests pass, drop the 24 legacy tables in `public` and the leaked `ri_*`
schemas from the local dev database. The user authorized this. `ws_*` schemas and the
`vector` extension stay. This is not part of the PR.

## Done when

- No test reads or writes the `public` schema.
- `make test-int-clean` passes: two full runs on a fresh database, with nothing left behind.
- The five rot tests pass without any skip.
- CI runs the `integration` job.
- Both rows are gone from `docs/tasks.md`.
