# Contract: `lens` CLI (breaking, v0.1.0-alpha)

Source of truth: `cmd/lens/*.go`. The scope rules are in research R14.

## Root persistent flags

| Flag | Replaces | Meaning |
|---|---|---|
| `--registry <path>` | `--projects` | registry file; lookup order in research R1 |
| `--workspace <slug>` | `--project` | defaults to `default_workspace`, or the only workspace |
| `--repo <slug>` | `--repo <path>` | a member slug; the default depends on the command |
| `--db <url>` | (same) | database URL; the effective URL is `--db`, else `PROJECTLENS_DATABASE_URL`, else the registry's optional `database_url` |

`--config` and `--project` are removed. Passing a removed flag is a cobra "unknown flag" error.

## Commands

| Command | Without `--repo` | With `--repo` |
|---|---|---|
| `migrate` | runs sync, then migrates the catalog and every active member schema | that member only, plus the catalog |
| `bootstrap`, `reindex`, `index-all`, `index-history`, `index-datastore`, `index-embed`, `index-summarize`, `index-backfill-provenance` | runs sync, then every active member in slug order. Continues past failures, prints a per-member summary, records a `workspace_runs` row, exits 1 if any member failed. A busy member (lock held) is recorded `failed` with reason `locked by …`. | that member; today's single-repo behavior, exit codes unchanged (75 when locked) |
| `census` | every active member, one census block each (reads files only; no workspace run row) | that member |
| `status` | every member: state, last indexed, commit, HEAD, stale, last run, plus the latest workspace run | that member |
| `inspect-symbol`, `inspect-package`, `report`, `export graph`, `unlock` | the member containing the current directory, else the only member, else an error listing members | that member |
| `knowledge list/show/delete/search` | as the row above; `--scope workspace` targets the catalog | that member |
| `workspace init <slug> [--root DIR] [--path DIR …]` | creates or appends the registry entry (a new file gets `database_url` from `--db`, the env, or the compose default, but only when that URL has no password or is the compose default; otherwise the key is omitted with a notice), then migrate and sync | n/a |
| `workspace sync` | discovery, then upserts `repos`; prints added, missing and reactivated members; migrates new members | n/a |
| `workspace list` | the registry's workspaces with members, each member's catalog status, and its schema | n/a |
| `workspace prune <repo>` | drops a **missing** member's schema and catalog rows; refuses active members | n/a |
| `agent install/uninstall/status/doctor` | target: the git root of the current directory, or `--workspace`/`--repo`. URL: `/<ws>/<repo>/mcp` | the named member |

`lens projects` is removed.

## `--json` outputs (contract; pinned by key-set tests)

`lens status --json`:

```json
{"workspace": "w",
 "members": [{"repo": "a", "state": "ready", "last_indexed_at": "…", "indexed_commit": "…",
              "head": "…", "dirty": false, "stale": false,
              "last_run": {"stage": "code", "status": "completed"}}],
 "workspace_run": {"id": 1, "command": "index-all", "status": "completed",
                   "started_at": "…", "completed_at": "…",
                   "members": {"a": {"outcome": "succeeded"}}}}
```

Empty fields are omitted (`last_run.error`, `last_run.completed_at`, `workspace_run.completed_at` while running, `members.<repo>.reason`).

`lens workspace sync --json`: `{"workspace": "w", "added": ["d"], "missing": ["c"], "reactivated": [], "unchanged": ["a", "b"]}`

`lens workspace list --json`: `{"workspaces": [{"slug": "w", "catalog_schema": "ws_w", "members": [{"repo": "a", "path": "…", "storage_schema": "ws_w__a", "status": "active|missing|undeclared|not_synced|unknown"}]}]}`

| `status` | Meaning |
|---|---|
| `active` | declared, and the catalog row is active |
| `missing` | the catalog row is missing (its directory is gone); kept until `workspace prune` |
| `undeclared` | an active catalog row that is no longer declared or discovered (sync has not run since) |
| `not_synced` | declared, but no catalog row yet (or the catalog is not migrated): run `lens workspace sync` or `lens migrate` |
| `unknown` | the catalog could not be read (database unreachable or no database URL) |

Workspace-wide index runs print, last, one line per member, `<repo>: succeeded|failed (<reason>)|skipped (<reason>)`, followed by `workspace run <id>: completed|failed`. An interrupted run (Ctrl+C) stops, records the remaining members as `skipped (interrupted)`, and ends `failed` (exit 1).

## Exit codes

| Code | Meaning |
|---|---|
| 0 | success |
| 1 | an error, or any member failed in a workspace-wide run |
| 75 | lock busy on a single-member run (unchanged) |

## Makefile

Targets take `WORKSPACE=` and optional `REPO=` slugs and pass `--workspace`/`--repo`. The targets
`docker-build`, `docker-rebuild` and `docker-index` are removed, and `docker-up` starts postgres
only.

## Environment

| Variable | Status |
|---|---|
| `PROJECTLENS_REGISTRY` | replaces `PROJECTLENS_PROJECTS` (used by `lens`, `lens-mcp` and `lens-tui`) |
| `WORKSPACE`, `REPO` | read by `lens-tui` |
| `PROJECTLENS_CONFIG` | removed (legacy `lens-mcp` mode) |
