# ProjectLens Operations

Last verified against: `make help`, `cmd/lens`, `cmd/lens-mcp`, `cmd/lens-tui`, `internal/mcpserver/tools.go`, `internal/mcpserver/knowledge_tools.go`, `internal/workspace`, `internal/tui/app/keys.go`, `internal/tui/jobs/registry.go`, `configs/index.yaml`, and `configs/workspaces.example.yaml` on 2026-11-30 (multi-language changes follow [`specs/001-multi-language-indexing/`](../specs/001-multi-language-indexing/); workspaces follow [`specs/002-workspaces/`](../specs/002-workspaces/)).

This guide is for daily use: setup, workspaces, indexing, querying, reporting, TUI operation, MCP server operation, Docker, migrations, and common failures.

## Make Targets Vs CLI Commands

`make` targets are repo-local conveniences. They build binaries into `./bin/` and then run them with common flags.

Raw `lens` subcommands are the product surface. Use them directly when you already have `./bin/lens` on disk or installed in `PATH`.

| Use | Make target | Raw CLI |
|---|---|---|
| Build everything | `make build` | `go build ./cmd/...` or targeted `go build` |
| Run index status | `make status` | `lens status [--repo <slug>] [--json]`: per member state, indexed commit vs HEAD, stale, last run, plus the latest workspace run |
| Incremental reindex of one member | `make reindex WORKSPACE=<ws> REPO=<slug>` | `lens reindex --workspace <ws> --repo <slug>` |
| Index every member | `make index-all WORKSPACE=<ws>` | `lens index-all --workspace <ws>` |
| Free-form command | `make cli ARGS="inspect-symbol Foo"` | `lens inspect-symbol Foo` |

## Workspaces

A **workspace** is a named group of repositories, for example the services of one product. Every repository ProjectLens indexes is a **member** of exactly one workspace. A single repository is a one-member workspace; the shipped demo, `projectlens`, is that. Each workspace has a catalog schema `ws_<workspace>` and one schema per member, `ws_<workspace>__<repo>`, in one Postgres database ([architecture](architecture.md#workspace-layer), [internals](internals.md#workspaces-and-storage-schemas)).

ProjectLens 0.1 replaced the old project registry, the `--project`/`--projects`/`--config` flags, the `--repo <path>` flag, the legacy `/mcp` endpoint, and the `public`-schema mode. To move an old setup over, see [Converting From `projects.yaml`](#converting-from-projectsyaml).

### Registry

The registry is `configs/workspaces.yaml`. Start from the example:

```bash
cp configs/workspaces.example.yaml configs/workspaces.yaml
```

`lens`, `lens-mcp`, and `lens-tui` look for it in this order:

1. `--registry <path>` (`lens` and `lens-mcp`; `lens-tui` has no flags);
2. `$PROJECTLENS_REGISTRY`;
3. `./configs/workspaces.yaml` in the current directory;
4. `configs/workspaces.yaml` in the checkout the binary was built from (set by `make build`), so the binaries work from inside any member repository.

Format:

```yaml
database_url: postgres://projectlens:projectlens@localhost:5433/projectlens?sslmode=disable  # optional; never with a real password
default_workspace: projectlens        # optional

workspaces:
  - slug: projectlens                 # the demo: a one-repository workspace
    config_path: index.yaml           # relative to this file's directory
    repos:
      - slug: projectlens
        path: ..                      # the ProjectLens checkout

  - slug: shop
    root: /Users/me/src/shop          # discover git repositories below it
    discover:
      max_depth: 3                    # default 3, range 1-10
      include: ["**"]                 # doublestar globs, relative to root
      exclude: ["archive/**"]
    config_path: /Users/me/src/shop-lens.yaml
    repos:                            # optional: extra members or overrides
      - path: /Users/me/src/legacy-billing
        slug: billing                 # default: the sanitized directory name
        config_path: billing.yaml     # may change include/exclude, not the embedding model or size
```

| Key | Meaning |
|---|---|
| `database_url` | Optional. See [Database URL](#database-url). |
| `default_workspace` | Optional. The workspace used when `--workspace` is not passed. Without it, a registry with one workspace uses that one. |
| `workspaces[].slug` | Lowercase identifier used in flags, URLs, and schema names. Must not contain `__`. |
| `workspaces[].root` | Optional. Every git repository below it (a directory holding `.git`, as a directory or a file) is a member. The walk stops at the first `.git`, skips hidden directories, `node_modules`, and `vendor`, and does not follow symlinks. |
| `workspaces[].discover` | Optional `max_depth`, `include`, `exclude` for the walk below `root`. |
| `workspaces[].config_path` | Optional index config ([Index Configuration](#index-configuration)) for every member. Default: built-in defaults. |
| `workspaces[].storage_schema` | Optional catalog schema override. Default `ws_<slug>`. |
| `workspaces[].repos[]` | Optional explicit members: `path` (required), `slug`, `config_path`, `storage_schema`. An entry whose `path` is a discovered repository overrides that member. A workspace needs `root`, `repos`, or both. |

Rules:

- **Relative paths** (`root`, `path`, `config_path`) resolve against the directory that holds the registry file, not the current directory. That is why the example says `path: ..`.
- **One workspace per repository.** A path that appears in two workspaces is rejected.
- **Slugs** are unique within a workspace; two members that resolve to the same slug ask you to set `slug:` on one. The repo slugs `mcp`, `workspace` and `home` are reserved, and no slug may contain `__`, with `-` read as `_` (so `a--b` is refused).
- **Schema names** must be valid Postgres identifiers of at most 63 bytes and unique across the registry. When a derived name is too long or collides, set `storage_schema:`.
- **One embedding model per workspace.** A member `config_path` whose embedding model or size differs from the workspace's is rejected.

The registry is validated on every load, including discovery, so these errors surface on the first command.

### Database URL

`database_url` is optional. `lens` uses, in order: `--db`, then `$PROJECTLENS_DATABASE_URL`, then the registry's `database_url`. When none is set, a command that connects fails with an error naming the three sources. `lens-mcp` and `lens-tui` take no `--db`; they use `$PROJECTLENS_DATABASE_URL`, else the registry's `database_url`.

> **Secrets:** never put a URL with a real password in `workspaces.yaml`. Keep the URL in the OS keyring and export it only into the process that needs it, for example `export PROJECTLENS_DATABASE_URL="$(security find-generic-password -s projectlens-db -w)"` on macOS or `"$(secret-tool lookup service projectlens-db)"` on Linux. The compose default (`projectlens:projectlens@localhost:5433`) is a local dev credential and is fine in the file. `lens workspace init` writes `database_url` only for a URL without a password, or for that compose default; otherwise it leaves the key out and says so.

### Converting From `projects.yaml`

Any command that finds the old `configs/projects.yaml` format (a top-level `projects:` key), or finds `configs/projects.yaml` where `workspaces.yaml` should be, fails with "the old projects.yaml format; ProjectLens 0.1 uses workspaces" and prints a converted example.

Old:

```yaml
database_url: postgres://...
default_project: projectlens
projects:
  - slug: projectlens
    storage_schema: projectlens
    repo_path: /Users/you/source/projectlens
    config_path: configs/index.yaml
```

New (`configs/workspaces.yaml`):

```yaml
default_workspace: projectlens
workspaces:
  - slug: projectlens
    repos:
      - slug: projectlens
        path: /Users/you/source/projectlens
        config_path: index.yaml        # relative to configs/
```

Put each old project in the workspace it belongs with: several related projects become members of one workspace, unrelated ones separate workspaces. Drop `database_url` if it holds a password (see the Secrets note). Then:

```bash
./bin/lens migrate                     # creates ws_<w> and ws_<w>__<r> schemas
./bin/lens index-all                   # indexes every member into the new schemas
./bin/lens agent install claude        # in each member repository: rewrites the MCP URL
```

The old per-project schemas and the `public` schema are no longer read. Knowledge saved there stays there; re-save what matters, or keep an old schema by naming it as the member's `storage_schema:` (then `lens migrate` brings it up to date; `lens workspace prune` will not drop a schema outside `ws_<w>__`). Drop old schemas you no longer need with `DROP SCHEMA <name> CASCADE;`.

### CLI Scope

The root persistent flags of `lens`:

| Flag | Meaning |
|---|---|
| `--registry <path>` | Registry file; lookup order above. |
| `--workspace <slug>` | Workspace. Default: `default_workspace`, else the only workspace, else an error listing them. |
| `--repo <slug>` | A member slug. The default depends on the command (below). |
| `--db <url>` | Database URL; see [Database URL](#database-url). |

| Command | Without `--repo` | With `--repo` |
|---|---|---|
| `migrate` | Syncs the workspace, then migrates the catalog and every active member schema. | The catalog and that member's schema. |
| `bootstrap`, `reindex`, `index-all`, `index-history`, `index-datastore`, `index-embed`, `index-summarize`, `index-backfill-provenance` | **Every** active member, in slug order, even when run from inside one member. Syncs first, continues past failures, prints one line per member, records a workspace run, and exits 1 if any member failed. A member whose writer lock is busy is recorded `failed` with reason `locked by …`. | That member only. A busy lock exits 75. `bootstrap` also migrates that member first. |
| `census` | Every member, one census block each (reads files only; no database). | That member. |
| `status` | Every member, plus the latest workspace run. | That member. |
| `inspect-symbol`, `inspect-package`, `report`, `export graph`, `unlock`, `knowledge list/show/delete/search` | The member containing the current directory, else the only member, else an error listing the members. | That member. |
| `workspace init/sync/list/prune` | See [Workspace Commands](#workspace-commands). | n/a |
| `agent install/uninstall/status/doctor` | The git repository of the current directory. | That member's directory. See [Agent Setup](#agent-setup). |

A workspace-wide index run prints, last:

```text
alpha: succeeded
beta: failed (locked by pid=4242 ...)
gamma: skipped (missing)
workspace run 12: failed
```

Ctrl+C (or SIGTERM) stops the run, records the remaining members as `skipped (interrupted)`, and exits 1. A second Ctrl+C kills `lens` at once.

Exit codes:

| Code | Meaning |
|---|---|
| 0 | Success. |
| 1 | An error, or any member failed in a workspace-wide run. |
| 75 | Writer lock busy on a single-member run (`--repo`). |

`lens agent` keeps its own codes (usage error 2); see [Agent Setup](#agent-setup).

### Workspace Commands

```bash
./bin/lens workspace init <slug> --root DIR          # or one or more --path DIR
./bin/lens workspace sync [--json]
./bin/lens workspace list [--json]
./bin/lens workspace prune <repo>
```

| Command | What it does |
|---|---|
| `workspace init <slug> [--root DIR] [--path DIR ...]` | Adds a workspace to the registry (`--registry`, else `$PROJECTLENS_REGISTRY`, else `./configs/workspaces.yaml`), creating the file if needed and keeping other entries and comments. Needs `--root` or at least one `--path`; paths are stored absolute. Then migrates and syncs it. A new file gets `database_url` only as described in the Secrets note. |
| `workspace sync` | Runs discovery and updates the catalog: inserts new members, marks members it no longer sees as `missing`, reactivates missing members that reappear, and migrates new members' schemas. Never deletes. `migrate`, `workspace init`, and workspace-wide index commands run it for you. |
| `workspace list` | Every workspace in the registry with its catalog schema and members. Each member shows its schema, path, and status: `active`, `missing` (directory gone; kept until pruned), `undeclared` (an active catalog row no longer declared or discovered; run `sync`), `not_synced` (declared but not in the catalog yet; run `sync` or `migrate`), or `unknown` (catalog unreadable). |
| `workspace prune <repo>` | Drops a **missing** member's schema and its catalog rows (including its workspace-knowledge anchors). Refuses an active member. |

`--json` shapes:

```json
{"workspace": "w", "added": ["d"], "missing": ["c"], "reactivated": [], "unchanged": ["a", "b"]}
```

```json
{"workspaces": [{"slug": "w", "catalog_schema": "ws_w",
  "members": [{"repo": "a", "path": "/src/w/a", "storage_schema": "ws_w__a", "status": "active"}]}]}
```

After `sync` adds members, restart `lens-mcp` so it mounts their endpoints.

### Status

```bash
./bin/lens status                      # every member of the workspace
./bin/lens status --repo billing       # one member
./bin/lens status --json
```

Each member shows its state (`ready`, `not_indexed`, `not_ready`, `missing`), last indexed time, indexed commit vs HEAD, `dirty`, `stale`, and its last run; the latest workspace run follows. `stale` is `indexed_commit != HEAD` or a dirty working tree, and is omitted for a member that is not indexed. When the workspace declares `datastore.data`, each member also has a `data` block ([Data Containers](#data-containers)). Every indexed member has `model_tables`, `null` when it must be indexed again ([Model Tables](#model-tables)).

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

### Workspace Knowledge From The CLI

Knowledge commands read one member by default. `--scope workspace` targets the workspace-wide entries in the catalog instead:

```bash
./bin/lens knowledge list --scope workspace
./bin/lens knowledge show 42 --scope workspace
./bin/lens knowledge search --scope workspace --anchor symbol:Greeter
./bin/lens knowledge search --scope workspace --repo billing --anchor package:internal/tax
```

`--repo` is rejected with `--scope workspace`, except on `search`, where it narrows the anchor match to that member's anchors. The CLI matches the anchor against the stored refs (the canonical ref saved at capture time, or the ref as given then) and does not resolve it in a member, unlike MCP `search_knowledge`; use the SCIP id for symbols. Capture stays MCP-only (`save_knowledge`).

### Make Targets

Make targets take workspace and member slugs and pass them as `--workspace` and `--repo`:

```bash
make index-all                          # default workspace, every member
make index-all WORKSPACE=shop           # every member of shop
make reindex WORKSPACE=shop REPO=billing
make status REPO=billing
make migrate WORKSPACE=shop
```

Empty `WORKSPACE` uses `default_workspace` (or the only workspace); empty `REPO` means every member for index commands. The Makefile exports `PROJECTLENS_DATABASE_URL` (default: the compose URL) to every recipe through the environment, never on a command line, so the URL stays out of make's echo and `ps`. Under `make` the registry's `database_url` is therefore ignored. For `make` targets a value in `.env` overrides the shell environment (the Makefile does `-include .env`), so set the URL in `.env` or pass it as `make PROJECTLENS_DATABASE_URL=...` to point `make` at another database.

## Everyday Commands

### Setup

```bash
cp .env.example .env
make docker-up                                        # Postgres only
cp configs/workspaces.example.yaml configs/workspaces.yaml
make build
./bin/lens migrate
```

The binaries load `.env` from the current directory. Variables:

| Variable | Purpose |
|---|---|
| `PROJECTLENS_REGISTRY` or `--registry` | Workspace registry; default `./configs/workspaces.yaml`, then the build checkout's. See [Registry](#registry). |
| `PROJECTLENS_DATABASE_URL` or `--db` | Postgres connection string; overrides the registry's `database_url`. Make targets default to `postgres://projectlens:projectlens@localhost:5433/projectlens?sslmode=disable`. Keep a real password in the OS keyring, not in a file. |
| `PROJECTLENS_OLLAMA_ENDPOINT` | Optional, default `http://localhost:11434`. Overrides the index config's Ollama endpoints: `embeddings.endpoint`, and `summarization.endpoint` when `summarization.provider` is `ollama`. |
| `PROJECTLENS_MCP_PORT` | Optional `lens-mcp` port, default `8484`. |

Which repositories are indexed, and with which index config, comes from the registry, not from environment variables.

ProjectLens is local-first: embeddings come from Ollama and summarization is disabled by default. The public alpha ships no remote provider integrations, so no API keys are required.

### Build And Test

```bash
make help
make build
make build-lens
make build-lens-mcp
make build-lens-tui
make test
make test-int
make test-int-clean
make smoke
make fmt
make vet
make clean
```

`make install` runs `go install ./cmd/...` into `$GOBIN`.

`make test-int` runs the `//go:build integration` tests with `-count=1`. Each test creates its own scratch schema through `internal/testdb` and drops it at the end, so a run leaves nothing behind. Leftovers come only from a killed run: `it_*` schemas, or `ws_it*` workspace schemas from the workspace tests; `DROP SCHEMA it_… CASCADE` removes them. `make test-int-clean` runs the suite twice on a fresh database and fails if any non-system schema, or any table in `public`, is left over. CI runs it as the `integration` job.

The spec 004 speed check is behind its own `perf` tag, so neither `make test-int` nor CI runs it. It generates a workspace of 5 Python repositories × 500 functions (one library, four consumers), checks that `get_data_context` and `list_data_containers` answer within 1 s, and compares full index times, with and without a data declaration, against the commit before spec 004 (extracted with `git archive`; `PROJECTLENS_PERF_BASE` picks another): at most 10% longer. It takes a few minutes:

```bash
go test -tags 'integration perf' -count=1 -timeout 30m -run TestDataLinksPerf -v ./internal/indexer/
```

**C compiler prerequisite.** `lens` links the tree-sitter C# and Python grammars through cgo, so building it (`make build`, `make build-lens`, `make install`, or `go install ./cmd/lens`) needs a C compiler: Xcode Command Line Tools on macOS (`xcode-select --install`), `build-essential` or `gcc` on Debian/Ubuntu, `gcc musl-dev` on Alpine. `make build-lens` checks for one first and prints this hint if it is missing. `lens-mcp` and `lens-tui` stay pure Go (`CGO_ENABLED=0`) and need no compiler; the reason is in [`architecture.md`](architecture.md#parser-seam-and-cgo-boundary). Indexing a C#/Python repository needs no .NET or Python toolchain, and the target is never built or restored.

`make smoke` is the end-to-end check: it builds `bin/lens` and `bin/lens-mcp`,
creates a throwaway database, and runs its scenarios against a deterministic
fake Ollama. The first indexes the fixture repo in `testdata/smoke-repo/` as a
one-member workspace and calls every MCP tool. The second builds a workspace of
three git repositories under one root and covers `index-all`, `status`, a
broken member, `repo` scoping, non-home member queries, workspace knowledge, and
`workspace sync`/`prune`. The third indexes `testdata/data-workspace/` for the
data containers; the fourth runs `lens eval-http` and `eval-http candidates` on
`testdata/http-workspace/`. It needs a reachable Postgres (`make docker-up`
locally) and takes a few seconds. The database comes from
`PROJECTLENS_SMOKE_DATABASE_URL`, falling back to `PROJECTLENS_DATABASE_URL`;
the test fails (not skips) if neither is set. CI runs it as the `smoke` job. An
interrupted run (Ctrl-C or timeout) can leave a `smoke_<hex>` database behind;
drop it with
`DROP DATABASE smoke_<hex> WITH (FORCE);`. Source: `internal/smoketest/`.

### Index

Each target takes optional `WORKSPACE=<slug>` and `REPO=<member slug>`. Without `REPO`, it runs every member of the workspace ([CLI Scope](#cli-scope)).

```bash
make bootstrap                          # migrations + full initial index, every member
make reindex REPO=billing               # incremental code reindex of one member
make reindex-full REPO=billing          # full code reindex
make reindex-dry REPO=billing           # show changed-file work only
make index-all                          # code + datastore + history + summarize + embed
make index-datastore REPO=billing       # migrations + SQL references
make index-history REPO=billing         # git history + coupling
make index-embed                        # chunks missing embeddings
make index-summarize                    # packages missing summaries
make cli ARGS="index-backfill-provenance" # edge provenance backfill
```

Raw equivalents:

```bash
./bin/lens bootstrap
./bin/lens reindex --repo billing
./bin/lens reindex --full --repo billing
./bin/lens reindex --dry-run --repo billing
./bin/lens index-all --workspace shop
./bin/lens index-history --full --repo billing
./bin/lens index-backfill-provenance
```

After upgrading to a build with receiver types from declarations (migration 014), run `lens reindex --full` once per workspace member. The migration's defaults are today's behaviour; typed answers and `symbols.abstract` need a re-index, and a re-indexed consumer whose library is still stale can lose a fallback link until the library is re-indexed too.

After upgrading to a build with interface dispatch (migration 016), the next code run of each member rebuilds its C#/Python edges and stores its dispatch facts, changed files or not. Until every member of the workspace has run, answers name the others in `reindex_needed` and call no dispatch certain.

After upgrading to a build with model tables (migration 017), run `lens migrate`, then `lens reindex` once per member, changed files or not; until then its [model tables](#model-tables) are unknown. `lens reindex` on a member without that migration stops before it stores anything and names `lens migrate`. Restart `lens-mcp` after the upgrade, and do not index with an older `lens` binary afterwards; if you did, run `lens reindex --full` with the new one.

After upgrading to a build with exact Go edge matching, run `lens reindex --full` once per member. A run that finds no changed files exits early and never rebuilds the Go edges, and methods on receivers with several type parameters in unchanged files keep their old symbol ids until a full reindex.

Mutating indexer commands acquire the member's writer lock: `bootstrap`, `reindex`, `index-datastore`, `index-history`, `index-embed`, `index-summarize`, `index-all`, and `index-backfill-provenance`. Each member has its own lock, so two members can index at the same time.

One code index run covers Go, C#, and Python files together. Go keeps its type-checked `go/packages` + CHA path; C# and Python are parsed with tree-sitter and resolved best-effort from source text (pipeline: [`internals.md`](internals.md#syntax-pipeline-c-and-python)). A failure in one language marks that language `degraded` in the run's metrics and `index_status.languages`; the others still index. Known limitation: if one language's extractor cannot start (status `failed`), syntax edges for all languages are rebuilt without that language's files, so that language has no syntax edges until the next good run. Not covered for C#/Python: cross-service edges (HTTP, gRPC, queues, generated clients), import edges, test code (for any language), SQL strings and ORMs other than Django in C#/Python code (migration-file schemas still index), `.pyi` stubs, and notebooks. Tables reached through Django models are recorded without configuration ([Model Tables](#model-tables)). Document-database access from C#/Python is recorded only when the workspace declares it ([Data Containers](#data-containers)).

The code stage logs one info line per language and project that has C#/Python symbols, sizing what the resolver could not type ([Typed receivers](internals.md#typed-receivers)). It is diagnostic: not stored, not in `index_status`, and free to change.

```text
INFO syntax resolution language=python project=<key> typed=<n> typed_outside=<n> kept=<n> dispatch=<n> by_name=<n> no_edge=<n>
```

(The logger prefixes a timestamp.)

Each call with a source symbol counts in exactly one field:

| Field | Meaning |
|---|---|
| `typed` | Resolved through the receiver's type (declaration or constructor), with an edge. |
| `typed_outside` | Typed, no edge because the type is outside the project. |
| `kept` | Typed, but the name-based answer was kept: a C# call whose candidates are all extension methods, or an outside type a project type derives from. |
| `dispatch` | Typed as an interface or abstract class: resolved to the declared type's own method ([Interface dispatch](#interface-dispatch)). |
| `by_name` | Not typed (untyped receiver, bare or constructor call) and resolved by the name-based steps. |
| `no_edge` | Every other call left with no edge: untyped with no candidate or more than the ambiguity cap, typed but over the ambiguity cap, or typed with the method missing from the project type. |

### Index Configuration

The `index` and `resolution` blocks of the config file (the workspace's or member's `config_path` in the registry; the demo uses `configs/index.yaml`) control which files are indexed and how C#/Python references resolve. Before multi-language support the `index` block was ignored; it now takes effect.

```yaml
index:
  include_patterns: ["**/*.go", "**/*.cs", "**/*.py"]
  exclude_patterns: ["**/vendor/**", "**/third_party/**", "**/testdata/**", "**/node_modules/**"]
  generated_markers: ["Code generated", "DO NOT EDIT", ".pb.go", "_gen.go", "_generated.go", "_grpc.go", "_string.go", "zz_generated"]
resolution:
  ambiguity_cap: 5
```

> **Existing configs:** if a config lists only `"**/*.go"` under `index.include_patterns`, C# and Python files are now filtered out. Add `"**/*.cs"` and `"**/*.py"` to index them.

| Key | Meaning |
|---|---|
| `index.include_patterns` | Globs on the slash-separated repo-relative path, with `**` support. A file is indexed only if its extension is `.go`, `.cs`, or `.py` **and** it matches one (when set). Unset: all three extensions. |
| `index.exclude_patterns` | Globs; replaces the global default list when set. Exclude wins over include. Unset: `**/vendor/**`, `**/third_party/**`, `**/testdata/**`, `**/node_modules/**`, `**/.git/**`, plus hidden directories. |
| `index.generated_markers` | Substrings; replaces Go's default markers when set. An entry that looks like a filename suffix (`.pb.go`) matches the path; anything else matches the first 512 bytes of the file. Content markers such as `DO NOT EDIT` therefore also apply to C# and Python. |
| `resolution.ambiguity_cap` | Integer ≥ 1, default 5. A C#/Python reference with 2..cap candidates is stored as one `ambiguous` edge per candidate; more than the cap stores nothing. Invalid values fail config loading. |
| `python.projects[]` | Python projects whose import roots marker files do not show: `path` (relative to the repository) and `import_roots` (relative to `path`, in search order). See [Python import roots](#python-import-roots). |

Rules worth knowing:

- **User lists are global.** They apply to every language.
- **Built-in per-language rules always apply on top, to their own language only**, and cannot be turned off: C# excludes `**/bin/**` and `**/obj/**` and treats `*.g.cs`, `*.g.i.cs`, `*.Designer.cs`, `*.AssemblyInfo.cs`, and `<auto-generated` headers as generated; Python excludes `**/.venv/**`, `**/venv/**`, `**/__pycache__/**`, and `**/site-packages/**` and treats `*_pb2.py`, `*_pb2_grpc.py`, `# Generated by`, and `@generated` headers as generated. A Go file under `obj/` or with an `@generated` header is still indexed.
- **Test code is skipped and not configurable:** Go `*_test.go`; Python `test_*.py`, `*_test.py`, `conftest.py`, and anything under `tests/` or `test/`; C# files under a test project (a `.csproj` named `*.Tests`/`*.Test`, or one that sets `<IsTestProject>true` or references a test framework or test SDK by its exact package id; otherwise `<IsTestProject>false` keeps it production; rule and ids in [spec 001 R10](../specs/001-multi-language-indexing/research.md#r10-test-project-detection-for-c)).
- **Directory pruning:** the census never descends into hidden directories or into directories a global exclude pattern covers. The built-in C#/Python excludes never prune, because a Go file under `bin/` must still be found.
- **Legacy entries still work:** a pattern with no glob metacharacter, such as `vendor/`, matches as a path-segment substring, as before.
- **Project boundaries** for resolution come from the tree, not config: the nearest `*.csproj` for C#, the nearest `pyproject.toml`/`setup.py`/`setup.cfg` for Python (module paths are relative to its `src/` when present). `setup.py` is read only as a project marker; it is not indexed as Python source. Django's `manage.py` also marks its directory, and stays indexed, when the file names `django.core.management` or `DJANGO_SETTINGS_MODULE`, has no `__init__.py` beside it, and is not in a `src/` that module paths already leave out. Calls and other symbol links never cross a project boundary, so they are not recorded between `backend/` (with a `manage.py`) and a package beside it. To make a directory an import root that this rule misses, [declare it](#python-import-roots) or put a `pyproject.toml` in it. To stop a `manage.py` from making its directory one, for code that imports `backend.shop.models` rather than `shop.models`, put an `__init__.py` beside it; a `pyproject.toml` higher up does not, because the nearest marker wins.

### Python Import Roots

A Python file's module name, and what its imports reach, depend on the directories Python searches. ProjectLens takes them from the nearest `pyproject.toml`, `setup.py`, `setup.cfg` or Django `manage.py`. A service that has none of these, or that runs with more than one `PYTHONPATH` entry, needs its roots declared, or most of its own imports do not resolve:

```yaml
# In the config_path of the member that holds the service.
python:
  projects:
    - path: services/api          # relative to the repository; "." is its root
      import_roots: [".", "app"]  # relative to path; here PYTHONPATH=./:./app
```

- **What it does.** `path` becomes a Python project, and a marker file in it or in an import root no longer counts; a marker file in any other directory inside still starts a project of its own. An absolute import is looked up in the import roots in order. A module file or a package with an `__init__.py` wins over a plain folder, at every level of the import, and a plain folder counts only when the import reaches a module in it. An import no root holds is a library's, and so is a module Python finds before any root, such as `time` or `io`.
- **Names.** A file gets the longest name an import reaches it by: `services/api/app/db.py` is `app.db`, and `from db import x` and `from app.db import x` both reach it. A file no import reaches, because it lies under no root or something else has the name, is named by its path behind `/.`: `services/api/scripts/run.py` is `/.scripts.run` when `app` is the only root. The `src/` rule for marker files does not apply here; list `src` as a root. When other members of the workspace import the project as a library, list only the directories that are on their path: with `[".", "src"]` the package `src/shop_lib` is `src.shop_lib`, which their `import shop_lib` does not match.
- **Taking effect.** A plain `lens reindex` picks up a new or changed declaration; `--full` is not needed. `--dry-run` compares file contents only and does not show the change. Module names and symbol ids of the service change, with the [same leftovers](#model-tables) as for `manage.py`.
- **Limits.** Calls between a declared project and code beside it are not recorded, as for every project boundary. Roots outside `path` (`PYTHONPATH=../shared`) cannot be declared. ProjectLens does not know which libraries are installed: a module in a plain folder named like one (`redis/client.py` without an `__init__.py`) is linked although Python prefers the library.
- **Errors.** Loading the config fails on a missing, repeated or absolute path and on one that leaves its base with `..`. Indexing fails, before anything is stored, when a declared directory does not exist or none of a project's import roots holds a Python file of it; a single root without one is a warning. A workspace `config_path` serves every member without its own, so give the member its own `config_path` when only one of them has the service.
- `lens status --json` shows the declaration the last code run used, with a digest of the modules its roots offered, as the metric `python_projects`.

A coding agent can find the roots and write this block: see [`AGENT_SETUP.md`](AGENT_SETUP.md#let-your-agent-declare-python-import-roots).

### Data Containers

Readers and writers of shared data containers (for example the containers of a document database that several services use) are recorded only when the workspace declares how its code reaches them. The declaration is `datastore.data` in the config named by the **workspace's** `config_path` in the registry, and applies to every member. A member's own `config_path` must not carry it: registry validation fails with `member <m> of workspace <w>: datastore.data belongs in the workspace config_path`. The shipped `configs/index.yaml` has none; without a declaration, indexing behaves as before and clears rows an earlier declaration left.

```yaml
datastore:
  data:
    stores:
      - kind: cosmos                  # built-in SDK defaults; any other kind declares its own
        databases: [main, archive]    # candidates when a database cannot be determined
    catalogs:                         # classes whose string constants name containers
      - { language: python, class: shop_lib.catalog.Containers, kind: cosmos }
    access_classes:                   # wrappers bound to one database
      - language: python
        class: shop_lib.db.MainDb
        kind: cosmos
        database: main
        methods:
          - { name: query,  container_arg: 0, direction: read }
          - { name: upsert, container_arg: 1, direction: write }
        container_getters:
          - { subscript: containers }  # self.containers[X]
    exclude:
      classes: [shop_lib.local.LocalCache]
      paths: ["**/vendored/**"]
```

| Key | Meaning |
|---|---|
| `stores[]` | Per store kind (`[a-z0-9_]+`): `databases`, `sdk_methods.read`/`.write`/`.ignore` (method names called on a container object), `container_getters`. Kind `cosmos` has built-in SDK methods and getters; a declared name replaces its default direction, `ignore` drops one. |
| `catalogs[]` | `language` (`python` or `csharp`), qualified `class` (`module.Class`, `Namespace.Class`, nested `Namespace.Outer.Inner`), `kind`. Each string constant of the class names a container (a Python `Enum` member also as `Catalog.member.value`). |
| `access_classes[]` | `language`, `class`, `kind`, `database`; optional `inner` (attribute → another access class), `methods[]` (`name`, `container_arg` as position or keyword, `direction` one of `read`, `write`, `readwrite`, `none`) and `container_getters`. |
| `container_getters[]` | Exactly one of `call: <name>` (with `arg`, default 0) or `subscript: <name>`. |
| `exclude` | `classes`, `modules` (Python module or C# namespace prefixes) and `paths` (globs on repo-relative paths) that contribute nothing. |

Full contract and rules: [`contracts/config.md`](../specs/003-shared-data-containers/contracts/config.md).

- **Trust.** A direct access is `extracted`. A caller up to three helper hops away is `inferred` and names the helper (`via`). An access whose database cannot be determined (the receiver is a parameter, or a literal SDK call outside any access class) is `ambiguous` and lists its candidate databases. A use of a catalog constant that is not an access is a `reference`. Nothing is recorded for a guess: a call no declaration describes, a string literal given to a declared method name on an object not bound to an access class, a container passed in as a parameter, test code, the catalog's own file, and excluded classes, modules and paths contribute nothing.
- **Catalogs across repositories.** A member stores the catalog values it defines; consumers store the catalog member, and answers map it to its value when asked. Re-indexing the repository that defines a catalog changes every consumer's answer without re-indexing them.
- **Linked consumers (spec 004).** A consumer in one member that reaches a container only through a helper defined in **another** member is listed too, as `inferred` (`hops` counts across the boundary). The join runs when a tool answers, so indexing order does not matter and re-indexing the library alone updates every consumer's answer. It needs the same `datastore.data` declaration and no extra config. A call is linked only when exactly one definition in the workspace matches it:
  - *What links:* a name imported from another project (Python `from m import x`, an alias, or a re-export through a library package or module, a wildcard `from .m import *` included), a C# `Type.Method(...)` resolved through `using` or `using static`, a local or module-level name built with `T(...)` / `new T(...)`, a parameter, function-local or module-level name with a declared type, and a method on a field, `self.x` / `this.x` or module-level name the file's imports can type, a declared field included (rules and fallback: [Typed receivers](internals.md#typed-receivers)). Parameters and function-local names with neither a declared type nor a constructor are neither linked nor counted, and a consumer's own `from m import *` binds no bare name. Same-named C# overloads count as one helper when they reach the same containers and directions.
  - *What does not:* a call with several candidate helpers (including a receiver bound to two or more types: conditional constructors, unions, reassignment), a call on an interface or abstract method that several types implement ([Interface dispatch](#interface-dispatch)), a method on a field or name bound only to a literal, a builtin collection, the consumer's own class or a third-party type, a helper in an excluded path, module or class, an `ambiguous` access, a `reference`, and a second library (consumer, library A, library B).
  - *Reading a linked line.* It means the consumer **may** access the container: lines are flow-insensitive, so a helper that reads a container only under a flag still links its callers. `via` is the method that touches the container, `via_scip` its id, `via_repo` the member that defines it, and `calls` the function the consumer calls when that is not `via`. Callers of the consumer's symbol inside its own project get the line too, up to 3 hops in all.
  - *Unresolved calls.* `unresolved_calls[]` (at most 20, `unresolved_call_count` the total) lists calls that several candidate helpers match, one of which reaches this container: `repo`, `symbol`, `file_path`, `line`, `name`, `candidates`. None is attributed. `list_data_containers` returns `unresolved_call_count` for the whole workspace, also counting a call that matches no definition when a member defines the type or module it names, and only without a `kind` or `database` filter. This is **not** `unresolved` / `unresolved_count`, which count catalog members no member gives a value.
  - *Cost.* With a declaration, each code run also stores the member's outbound calls and Python re-exports, and `metrics.data` gains `outbound_calls` and `reexports`; without one they are cleared. The speed check is under [Build And Test](#build-and-test). Design: [`specs/004-cross-repo-data-consumers/`](../specs/004-cross-repo-data-consumers/).
- **Validation.** `reindex`, `bootstrap`, `index-all` and `index-datastore` validate the declaration before any stage runs and exit 1 with the key path (`datastore.data.catalogs[1]: unknown key "kinds"`). `lens status`, `lens-tui` and `lens-mcp` still start with a bad declaration. A declaration that matches nothing is not an error: `index_status` and `lens status` (text and `--json`) list it under `data_declarations_unmatched`, judged over every member whatever `repo`/`--repo` says: `[]` when everything matched, absent when a member is missing, not ready, not indexed, or last indexed before the declaration.
- **Status.** `lens status --json` and `index_status` show each member's `data` block: `accesses`, `extracted`, `inferred`, `ambiguous`, `references`, `unresolved` ([MCP](#mcp)).

### Model Tables

Django model classes and Entity Framework Core entities give a member its SQL tables, and the code that queries a model reads or writes that model's table (specs 013 and 014). This section describes Django first; what differs for C# is under [EF Core](#ef-core-entities). It needs no configuration and does not depend on `datastore.data`: with or without a declaration the answers are the same, and the declaration's `exclude` does not apply. Mechanism: [`internals.md`](internals.md#model-tables-step).

- **Tables.** Each concrete model maps one table: `Meta.db_table`, else Django's default `<app label>_<model name>`. A table is listed even when no code uses it, and goes when a code run no longer finds a model for it. Django's own models (`auth_user` and others) are listed for a member that uses them. A model whose table name the source does not show is counted as a model without a table name; no name is guessed. A mapped table belongs to its member and has kind `sql` and no database.
- **One table from two sources.** When a `.sql` migration of the same member creates the table, both are one table: it shows the migration's kind, name and columns, and the lines of all languages. `kind: "sql"` and the migration's kind both find it. A name without a schema joins a schema-qualified one only when the member has that table name in one schema; names match exactly, case included. A mapped table never merges with a declared container of the same name, nor with another member's table.
- **Go lines need `index-datastore` after the code stage.** The SQL scanner's lines hang on Go symbols. A code run that replaces a Go file's symbols (`reindex --full`, or a change to that file) drops its lines until `index-datastore` runs again; `index-all` runs both in order. The Python lines and the join do not depend on the order.
- **Directions.** A chain that starts at a model's manager (`Order.objects.filter(...).delete()`) is one access of the function that starts it, and its last deciding call sets the direction. `save()` and `delete()` on an instance are writes when the function itself shows the model. A call to a method the project defines on a manager, query set or model takes its direction from that method's body and names the method in `via`.
- **Trust.** Every line from a model has `provenance: "orm"`. For Django:

  | Class | Meaning |
  |---|---|
  | `extracted` | The code names the model, and the table name is stated in `Meta.db_table` or is one of Django's own. |
  | `inferred` | The table name is Django's default, or the model is known through a variable, a declared type, `self` or a project method. |
  | `ambiguous` | The code allows several models. There is one line under each candidate table, up to `resolution.ambiguity_cap`; above it the access is unattached. |
  | direction `reference` | The table is used, but the direction is unknown: a project method whose body shows no access, cannot be found, or calls `save()`, `delete()` or the like on something it does not show, or `raw()`. Treat it as a possible writer. |

- **Status.** `lens status` and `index_status` show `model_tables` for each indexed member, declaration or not:

  ```json
  {"tables": 12, "models_without_table": 1, "accesses": 40, "unattached": {"unknown_model": 3}}
  ```

  The text line is `model tables: 12 (1 model without a table name), 40 accesses, 3 unattached (unknown_model=3)`. `accesses` counts stored edges, one per function (or file), table and edge type. `unattached` counts accesses in the source. They are not parts of one total, so do not compute a share from them. `tables` counts the table names the models map, before the join with migration tables, so it can exceed the number of tables a list shows.

  An access in a symbol whose SCIP id several files declare, or that has no stored row, is not stored. The code run logs the number (`model tables: skipped accesses`), and it is in neither `accesses` nor `unattached`.

  | Reason | The access was not attached because |
  |---|---|
  | `unknown_model` | The name leads to no model of this member. |
  | `no_table_name` | The model's table name is not readable. |
  | `abstract_model` | The code names only an abstract model (`cls.objects` in one, for example). |
  | `too_many_models` | More models are possible than `resolution.ambiguity_cap`. |
  | `generic_entity` | C#: the entity is a type parameter that no subclass and no use gives a type, a method's own type parameter (`Get<T>()`), or the set of an object of a subclass, seen through its generic base. An access in a generic base class that is not abstract counts even when subclasses close it, because the class can also be used without one ([below](#generic-base-classes)); it stops counting once such a use is listed. |
  | `raw_sql` | C#: the rows of a set come from a SQL string (`FromSql`, `FromSqlRaw`, `FromSqlInterpolated`). |
  | `no_table` | C#: the entity maps to a view, a query or nothing. |
  | `unknown_instance` | `save()` or `delete()` on a name that holds a model instance in one place and something unknown in another, or on what a manager method of the project returns when its body does not show a row of the model. |

- **Members indexed before this feature** have no model facts: `model_tables` is `null` (text: `model tables: unknown, re-index`), and the same holds for members last indexed before EF Core (spec 014), its generic base classes (spec 015) or generic repositories used without a subclass (spec 016) were read, and `get_data_context` and `list_data_containers` name those that hold Python or C# files in `model_tables_missing[]`. Unknown does not mean no tables. Run `lens migrate`, then `lens reindex` for each; `--full` is not needed.
- **Django projects marked only by `manage.py`**, in a member indexed before `manage.py` counted, change module names and symbol ids (`backend.shop.models` becomes `shop.models`). The next `lens reindex` stores them again; `--full` is not needed. Saved under the old names, these stay behind: knowledge on one of those symbols, workspace knowledge on one of those packages, and package summaries (run `lens index-summarize` for the new names, if summarization is on).
- **Limits.** Not covered (for C#, see also [EF Core](#ef-core-entities)):
  - SQLAlchemy, EF6, Dapper, and raw SQL in C#/Python (cursors, and the SQL inside `raw()`).
  - Columns, keys and relations from model fields; Django migrations are not replayed, so a table known only from a model has no `columns`.
  - Tables reached through a relation (`select_related`, `order.items`, `filter(user__name=...)`) and the join tables of many-to-many fields.
  - Callers of an accessing function. Only the code that makes the access is listed.
  - A model defined in another member (its accesses are `unknown_model`), and a class whose only model base comes from an installed library (it is not listed as a model).
  - Imports that name the directory of a `manage.py` project (`from backend.shop.models import Order` when `backend/manage.py` marks `backend/`), wherever they are written: the module is `shop.models`, so these accesses are missing. An `__init__.py` beside `manage.py` changes that ([project boundaries](#index-configuration)). Accesses to a model of a package beside `backend/`, imported by its own name, are listed.
  - Telling a declared `sql` container without a `database` from a mapped table of the same name in one member: the answer is ambiguous, and no second call picks one.
  - Which database: `using(...)` and routers are ignored, and services that share one database each show their own table.
  - Tests and Django `migrations` packages.
  - Some instances. `save()` or `delete()` on a name that nothing in the function ties to a model is neither listed nor counted.
  - A change to `resolution.ambiguity_cap` alone takes effect for model tables on the next code run that finds a changed file, or with `--full`.

#### EF Core Entities

A class is a context when its bases reach EF Core's `DbContext`, or one of ASP.NET Identity's contexts. An interface that a context of the member implements stands for it.

- **Table names.** EF Core's model snapshot (`*ModelSnapshot.cs`, written by `dotnet ef migrations add`) is read first: it states every table after all conventions. With several snapshots of one context, the ones closest to the code count. A base context without a snapshot, used for one derived context per database provider, takes the tables of theirs. A snapshot stays out of every other answer (`search_code`, symbols). For a context or entity without a snapshot the name comes from the mapping code: `ToTable`, `[Table]`, configuration classes and `ModelBuilder` extension methods, else the name of the `DbSet` property, else the class name. A name that is computed, or that depends on a condition (`if (Database.IsNpgsql())`), is not guessed: the entity counts as a model without a table name. A derived entity without a table of its own is in its base's table.
- **A new or changed snapshot** is picked up by the next `lens reindex`, also when no other file changed.
- **Readers and writers.** Queries on a set or on `Set<Order>()`, in method chains or query expressions, are reads; `Add`, `Update`, `Remove`, `Attach` with a state, `ExecuteUpdate`, `ExecuteDelete` and their variants are writes, on the set or on the context. **A function that changes a loaded row is a writer** (a property set, or a method of the entity that sets one), shown as `both`, whether or not it calls `SaveChanges` itself. A row loaded with `AsNoTracking`, or a `[NotMapped]` property, does not count. A call to a project method that takes the query or the row gets its direction from that method's body, named in `via`.
- **Trust.** `extracted`: the code names the set or the entity, and the table name is stated in a snapshot or in the mapping code. `inferred`: the table name is EF Core's default, or the entity is known through a variable, a loaded row, a type or a project method. `ambiguous` and `reference` are as above; an unknown extension method on a set is a `reference`.
- <a id="generic-base-classes"></a>**Generic base classes** (`class OrderRepository : Repository<Order>`), `inferred`, or `ambiguous` when the entity itself has several candidate tables:
  - A function of the subclass that uses the set it inherits is a reader or writer of the entity's table.
  - A function of the base (`Repository<T>.DeleteAsync`) has one line under each table, ending in `for OrderRepository, ArchiveRepository`: the subclasses whose base list gives `T` that entity (`for_classes`). A function that also touches the table for itself has no `for`.
  - A subclass that overrides the function is left out, unless its code calls the base's version (`base.DeleteAsync(order)`).
  - **Callers through a subclass are not split by table.** `orders.DeleteAsync(order)` on an `OrderRepository`, or on an `IOrderRepository` of its own, makes nobody a writer of the orders table; `get_symbol_context` on the base function lists the callers for all its tables together.
- <a id="generic-repositories"></a>**Generic repositories used without a subclass** (`IRepository<Order>` from the container, `new Repository<Order>(db)`), `inferred`, or `ambiguous` when the entity has several candidate tables:
  - The declared type names the entity, so **the function that calls the repository is the reader or writer**: `repository.Remove(order)` is a write of the orders table by the function that holds the call, with `via Repository.Remove`. The repository's own function gets no line for that table.
  - A query, set or loaded row the repository hands back is followed in that function: `repository.Query().Where(...).ToList()` is a read, and a change to a row loaded that way is a write.
  - An interface leads to the class registered for it (`AddScoped(typeof(IRepository<>), typeof(Repository<>))`, `AddScoped<IRepository<Order>, OrderRepository>()`, a `ServiceDescriptor`, Autofac's `RegisterGeneric(...).As(...)`), else to the classes of the member that implement it. When several are possible, only what all that touch the table have in common is listed, a `reference` when that is nothing.
  - A caller is listed also when `IRepository<Order>` is registered to a subclass. A function that the subclass itself writes for the entity (an override) is not followed: it has a line of its own.
- **Not covered.**
  - A query a member hands out (`IQueryable<Order> Open()`), except by a [generic repository used without a subclass](#generic-repositories): the member is listed as a `reference`, what its callers do with the query is not, a write included.
  - Type parameters of methods, generic contexts (`ShopContext : TenantContext<Order>`), and a generic base in a library or another member.
  - Raw SQL, Dapper, stored procedures, EF6 (`System.Data.Entity`), linq2db without EF Core, and library services over a context such as `UserManager`.
  - Tables reached only through a relation (`Include`, `order.Items`), and accesses to many-to-many join tables. Join tables a snapshot names are listed.
  - Rows that arrive as a parameter and are changed without a call on a context; the function that loads them is listed.
  - Contexts and entities of another member, and generated files other than snapshots.
  - Bracketed names (`[dbo].[Order]`) in `.sql` migrations: such a table is not joined with its entity.

### Inspect And Query

```bash
make status
make cli ARGS="census --repo billing"
make cli ARGS="inspect-symbol ReserveInventory"
make cli ARGS="inspect-package github.com/example/project/pkg/foo"
make cli ARGS="knowledge list --limit 20"
make cli ARGS="knowledge show 123"
make cli ARGS='knowledge search --anchor symbol:ReserveInventory'
make cli ARGS='knowledge list --scope workspace'
```

Read commands target the member containing the current directory, else the only member; pass `--repo <slug>` otherwise ([CLI Scope](#cli-scope)). `knowledge search` vector search is MCP-only today; the CLI supports anchor search. Natural-language code search is MCP-only (`search_code`).

`census` applies the same classifier as indexing (including your `index` config), counts `.go`, `.cs`, and `.py` files, and prints `Total source files` followed by handwritten, test, generated, and excluded counts. Non-UTF-8 or binary files with a source extension are skipped with a warning. `inspect-package` accepts a Go package, C# namespace, or Python module and uses the stored `exported` flag.

### Report And Export

```bash
make cli ARGS="report --top 10"
make cli ARGS="report --format json --out /tmp/projectlens-report.json"
make cli ARGS="report --out /tmp/projectlens-report.md"
make cli ARGS="export graph --edges all --out /tmp/projectlens-graph.json"
make cli ARGS="export graph --edges calls,implements --include-evidence"
```

`report --format` accepts `markdown` or `json`; without `--format`, it is inferred from `--out` or defaults to Markdown on stdout.

Each stage is rendered under `## Stages` with status, last run age, the provider identity used (e.g. `embed=ollama:qwen3-embedding:0.6b@1024 sum=disabled`), a sorted `key=value` metrics summary, and the (sanitized, 200-char-clipped in Markdown / full in JSON) `error_text` from the most recent failure. Stage trust comes from migration 008; see [`docs/internals.md`](internals.md) for the schema.

`export graph --edges` accepts `all` or a comma-separated edge type list. `--include-evidence` includes `properties.evidence` blobs.

Convenience Make targets wrap the export and Gephi conversion:

```bash
make graph-export                                            # writes projectlens-graph.json
make graph-export GRAPH_EDGES=calls,implements GRAPH_JSON=calls.json
make graph-gephi                                             # projectlens-graph.json -> projectlens.graphml
make graph-gephi EDGES=calls,implements GRAPH_OUT=calls.graphml
make graph-gephi GRAPH_FORMAT=gexf GRAPH_OUT=graph.gexf
```

`graph-gephi` calls `scripts/graph_to_gephi.py`, which converts the JSON export to GraphML (default) or GEXF for Gephi, Cytoscape, or any GraphML-aware viewer. Variables:

| Variable | Default | Purpose |
|---|---|---|
| `GRAPH_JSON` | `projectlens-graph.json` | Input/output path for `graph-export`; input for `graph-gephi`. |
| `GRAPH_OUT` | `projectlens.graphml` | Output path for `graph-gephi`. |
| `GRAPH_FORMAT` | `graphml` | `graphml` or `gexf`. |
| `GRAPH_EDGES` | `all` | Edge types passed to `export graph --edges`. |
| `EDGES` | unset | Edge-type filter applied during conversion (comma list, e.g. `calls,implements`). |
| `PYTHON` | `python3` | Python interpreter. Use a venv with `PYTHON=.venv/bin/python`. |

Requires `pip install networkx`. The script drops nodes with no edges after filtering; pass `--keep-isolated` (via direct invocation) to retain them.

Once a `.graphml` or `.gexf` is written, open it in Gephi (`File -> Open`) and start with a filtered view instead of the full graph:

- Layout with ForceAtlas2 or OpenOrd.
- Color nodes by `type` or `attr_package`.
- Size nodes by degree or PageRank.
- Hide low-degree nodes before labeling.
- Label only selected or high-degree nodes.

Useful slices:

| Edge filter | Shows |
|---|---|
| `calls,implements,inherits` | Code dependency shape (`inherits` comes from C#/Python). |
| `co_changes` | Historical coupling. |
| `knowledge_about` | Agent memory and knowledge anchors. |
| `reads_table,writes_table` | Code-to-datastore access, when those edges are present in the export. Tables known only from [models](#model-tables), and every `orm` edge, are left out. |

For docs, pair a Gephi screenshot with a small legend:

| Shape | Edge types |
|---|---|
| `symbol -> symbol` | `calls`, `implements`, `inherits` |
| `file -> file` | `co_changes` |
| `symbol -> table` | `reads_table`, `writes_table` |
| `knowledge -> target` | `knowledge_about` |

### Cross-service HTTP links

Which service calls which HTTP endpoint across the members of a workspace (spec 009; design: [`specs/009-cross-service-http-links/`](../specs/009-cross-service-http-links/), mechanism: [`internals.md`](internals.md#http-link-step)). Each member's code run stores its HTTP endpoints, outbound calls and tracked URL-like config values; a workspace **link step** reads those facts, settles each call by rules and then by a model, and replaces the workspace's link set in the catalog. Nothing is read from a member checkout by the link step.

**Run it.** The step runs by itself after `bootstrap`, `reindex` and `index-all` (workspace-wide or `--repo`), and alone with `lens index-links`:

```bash
./bin/lens index-links --workspace shop
./bin/lens index-links --workspace shop --json
```

| `lens index-links` | |
|---|---|
| Scope | The whole workspace. `--repo` is refused (`index-links is workspace-wide; drop --repo`). `--registry`, `--workspace` as for other commands. `--json` prints the summary below. |
| Exit 0 | A summary was produced, including when the model is unavailable or off. |
| Exit 1 | The workspace cannot be opened, the catalog is unmigrated (`lens migrate`), the database is unreachable, the `http_links` config is invalid, or writing the link set fails. |

Text output is the counts, `decisions: <n> sent, <n> reused, <n> errors`, the model line (`model <name>: available, cutoff <c>` or `no cutoff`, `unavailable: <reason>` or `off`), one `<repo>: paths <n> resolved, <n> partial, <n> unresolved` line per member (with `; no path sources, re-index` when its facts predate path sources), a `host map: declared, <n> entries` or `host map: none declared` line, and one `<repo>: no HTTP facts, re-index` line per member without facts. `--json` (the same object is stored in `http_link_runs.summary`):

```json
{"workspace": "w", "run_id": 12, "trigger": "index-links",
 "counts": {"matched": 4, "model_linked": 0, "possible": 1, "unresolved": 2, "external": 1},
 "decisions": {"sent": 3, "reused": 0, "errors": 0},
 "model": {"name": "nimble:9b", "digest": "sha256:…", "enabled": true, "available": true, "reason": "", "cutoff": null},
 "redaction": {"config_dropped": 1, "stripped": 2, "masked": 1},
 "host_map": {"declared": true, "entries": 2},
 "members": {"storefront": {"facts_commit": "abc1234",
                            "path_states": {"resolved": 40, "several": 9, "partial": 12, "unresolved": 31},
                            "open_reasons": {"unknown_binding": 20, "library_call": 8, "no_call_site": 9, "too_many_values": 1, "ambiguous_call": 2, "go": 3},
                            "path_sources": true, "value_sets": true},
             "legacy": {"no_facts": true}},
 "duration_ms": 2412}
```

- `trigger` is the command that ran the step (`index-links`, `bootstrap`, `reindex`, `index-all`). `model.reason` is set when the model is enabled but unavailable: `cannot connect`, `model not found`, `no /v1/systemone route` (an Ollama without the systemone route), or `3 consecutive timeouts or connection failures` (the breaker, see [internals](internals.md#http-link-step)). `model.cutoff` is `null` when no cutoff is recorded for the model's name and digest.
- `host_map` says whether the workspace declares `http_links.members` and how many entries. A member's `path_states` counts its calls by path state (see Labels below); `open_reasons` counts its open calls by reason (every reason present, zeros included); `path_sources` is `false` when its facts predate path sources and `value_sets` is `false` when they predate value sets (re-index it once). `open_reasons`, `path_sources` and `value_sets` are written with `path_states`. A member with no facts has only `no_facts`.
- `duration_ms` runs from the start of the step to just before the final write transaction, so it excludes that write.
- A **failed** run is stored too (`http_link_runs.status = 'failed'`); its stored summary adds an `error` key and holds whatever counts were reached. The previous link set stays in place. `lens index-links` itself prints no summary for it: it exits 1 with the error.
- `redaction` sums what the facts and this run dropped or masked (config values dropped by the secret-key rule, URL userinfo/query stripped, excerpt spans masked).

**After the index commands.** `bootstrap`, `reindex` and `index-all` validate the `http_links` config before indexing (a bad block fails the command at once), run the link step after the index body, and print one line to stderr: `http links: matched 4, model_linked 0, possible 1, unresolved 2, external 1 (model available)`, or `(model unavailable: <reason>)`, or `(model off)`, or `http links: failed: <error>`. The command's exit status is the index body's: a failing link step never changes it. The step still runs when some members failed (exit 1) and is skipped for `reindex --dry-run`, a cancelled run, or any other error. No other command runs it. After upgrading to a build with this feature, run `lens migrate` (catalog tables, migrations `c002`, and `c003` for path states) and re-index each member once so it stores HTTP facts (`reindex` stores them for a member with none, even when no file changed). Spec 011 adds migration `c004` (`lens migrate`) and facts version 4: re-index each member once more to get value sets (until then its status shows `value_sets: false` and the callers answer lists it in `members_without_value_sets`). The extractor version bump (path states) changes the facts version in the model decision cache key, so the first link run after upgrading re-asks the model about every call, and the labels of `possible` links can change.

**Config.** The workspace config (`configs/index.yaml` shape) takes one block; every key is optional:

```yaml
http_links:
  decider:
    enabled: true                     # off switch: no model is contacted
    endpoint: http://localhost:11434  # an Ollama with /v1/systemone
    model: nimble:9b
    timeout_seconds: 120              # per decision
  members:                            # optional host map, see below
    - member: billing-api             # a member slug of this workspace
      hosts: [billing.internal, "http://billing-api:8080"]
      config_keys: [services.billing.base_url]
```

`PROJECTLENS_HTTP_DECIDER_ENDPOINT` overrides `endpoint`; it is separate from `PROJECTLENS_OLLAMA_ENDPOINT` so the decider and the embeddings can live on different hosts. A negative `timeout_seconds` fails config validation (exit 1); 0 or unset means the default 120, and an empty or unset `model` means the default `nimble:9b`. With `enabled: false` no model is contacted and every call the rules leave open is `unresolved` with note `model_off`. **Host map (`http_links.members`, optional, spec 010).** It tells the link step which member a host or config key belongs to. A call whose base host or config key is listed is placed in that member: its shortlist and the rules see only that member's endpoints, and the callers answer rules it out for every other member's endpoints. Declared hosts are workspace hosts, so calls to them are never `external`. Without it, every answer says `host_map_declared: false` and nothing is placed.

- It is read only from the workspace's `config_path` (the file that may also hold `datastore.data`). A member's own config carrying it fails registry load.
- `member` must be a member of the workspace. Each entry needs at least one `hosts` or `config_keys` value. A URL in `hosts` is reduced to its lower-cased host, without the port; hosts compare case-insensitively.
- `config_keys` are dotted paths of two or more segments from a member's YAML or JSON config, compared exactly with the keys the extractor tracks; a key without a dot is rejected at load.
- A host or key listed in two entries is an error naming both.
- Do not list a gateway host that fronts several members: every call through it would be confined to one member's endpoints.

Each key's rules and error texts: [`specs/010-honest-http-callers/contracts/config.md`](../specs/010-honest-http-callers/contracts/config.md). What is sent to the model: [privacy design](2026-05-21-privacy-egress-and-redaction-lessons.md).

**Labels.** Each call gets one label, stored with provenance and confidence class (table: [Edge Trust](internals.md#edge-trust)):

| Label | Meaning |
|---|---|
| `matched` | The rules matched the call to one endpoint (confidence 1.0). |
| `model_linked` | The model chose an endpoint with a probability at or above the cutoff measured for that model build. |
| `possible` | The model chose an endpoint below the cutoff, or no cutoff is recorded: a candidate, not a link. |
| `unresolved` | No link. The call keeps its shortlist (at most 20 candidates, rank order) so you can check it; `model_note` says why (`none` when the model chose no endpoint, an error reason, `model_unavailable`, `model_off`). |
| `external` | The call's resolved host is named by no member's config. |

**Path state and what cannot be ruled out.** Each call also carries how much of its URL path the extractor knows (`path_state`) and, when it is not all of it, where the unknown part comes from. The callers answer uses this so that a call with an unknown path is never silently dropped.

| `path_state` | Meaning |
|---|---|
| `resolved` | The path text is known from the code, starting at `/` or a host. A link on it can still be wrong (a lookalike route): weigh `measured`. |
| `several` | The member's own code shows every value the path can take (a closed set of at most 16 values, [internals](internals.md#caller-value-sets-spec-011)) and it is not one literal in the calling function. `path_values` counts them and `path_patterns` lists them, sorted, with `*` for each unknown part. |
| `partial` | Some literal segments are known, the rest is not; also a path with no leading `/` and no host (relative to a base the client adds at run time). |
| `unresolved` | No literal segment is known. |

`path_source` says where the first unknown part came from (for a `several` call, the first form followed to its values): `parameter` (a function parameter), `local` (a local variable), `field` (an attribute or property), `call_result` (the result of another call) or `unknown`; `path_source_name` is the variable or field name when one is visible in `url_expr`. Both are left out for a `resolved` call. A call from a member whose facts predate path sources has `path_source: unknown` and no name, and the member is listed in `members_without_path_state` until it is re-indexed.

**Open calls say why (`path_open_reason`).** A `partial` or `unresolved` call is open: the member's code did not show every value. `path_open_reason` is `unknown_binding` (a name, field or parameter the code binds in a way the extractor cannot list: a loop variable, an augmented assignment, a variadic, a field set outside the member, no binding at all), `library_call` (the whole value is a call into a library), `no_call_site` (a parameter no call in the member passes), `too_many_values` (more than 16 values), `ambiguous_call` (the hand-off found no single matching call, or the call may go through another wrapper of the same name) or `go` (Go members have no value sets). An open call from a member whose facts predate value sets shows `path_open_reason: no_value_sets`; the answer lists that member in `members_without_value_sets` until it is re-indexed once. A closed set (`several`, or `resolved` from a value set) carries `path_values` and `path_patterns` instead of a reason. A closed set means every value *the member's code shows*; a value set can still be filled from outside that code (configuration, another service), so a closed set narrows the search and never proves a call is not a caller.

A call **cannot be ruled out** as a caller of an endpoint when its path is not fully resolved, it is not `external`, the host map does not place it in another member, its method is compatible, and its known path segments still allow the route, also as the tail of a longer path, since a stored route may lack a mount prefix the extractor did not compose (`MayReach`, [internals](internals.md#http-link-step)). A call linked elsewhere by the model (`possible` or `model_linked`) that lists this endpoint among its candidates also cannot be ruled out. A call is in at most one part of the answer (an open call that cannot reach the route is in none), checked in this order: linked to this endpoint (`callers`), `unresolved` with this endpoint among its candidates (`unresolved`), cannot be ruled out (`not_ruled_out`), or **visible values do not fit** (`not_fit`): every rule above passes except that the call's closed value set has no pattern that can reach the route. A call with a closed set can still be on an endpoint's shortlist for an endpoint its values cannot reach (the shortlist puts reachable endpoints first and keeps the rest); it then appears in that endpoint's `unresolved` part, not `not_fit`.

The cutoff is measured per model and digest (`internal/httplink/cutoff.go`, method and data in [`bench/eval-http-oss/`](../bench/eval-http-oss/README.md)); a model build without a recorded cutoff produces `possible` links and no `model_linked` ones. Links are `inferred` or `ambiguous`, never certain.

**MCP: `get_http_links`.** Reads the catalog only. Args: `mode` (required), `repo`, `symbol`, `method`, `route`, `unresolved_repo`, `not_fit_repo`.

| `mode` | Args | Answer |
|---|---|---|
| `callers` | `symbol` (a handler SCIP id or name) with optional `repo`; or `repo` + `route` (template `/invoices/{id}` or a concrete path `/invoices/42`) with optional `method` | `endpoint`, `callers.{matched,model_linked,possible}`, `unresolved` (calls whose shortlist names the endpoint, ordered by `rank`, capped at 50 unless `unresolved_repo` names one member or `*`) with `unresolved_total` and `unresolved_capped`; `not_ruled_out` (the calls that cannot be ruled out, see above), `not_ruled_out_total`, `not_ruled_out_by_member`, `not_ruled_out_capped`, `not_fit_total`, `not_fit_by_member`, `not_fit` (empty unless `not_fit_repo` is given), `host_map_declared`, `members_without_path_state` and `members_without_value_sets`. Several matching endpoints: `ambiguous: true` and `candidates`; none: `not_found: true`. |
| `dependencies` | `repo` (the home member by default) | The calls `repo` makes: `endpoints[]` (`endpoint`, `calls[]`), `external[]` (`host`, `calls[]`), `unresolved[]` (`call`, `candidates[]`). Includes calls to the member's own endpoints. |
| `dependents` | `repo` | Which members call `repo`: `members[]` (`repo`, `counts` of matched, model_linked, possible) and `unresolved_candidates`. Leaves out the member's calls to its own endpoints; they are in `map.self`. |
| `map` | none | `edges[]` (`from`, `to`, `counts`), `self[]`, `external[]` (`from`, `host`, `calls`), `unresolved[]` (`repo`, `calls`). |

**The callers answer is not closed while `not_ruled_out` is non-empty.** The `not_ruled_out` part lists at most 50 calls, ordered by literal segments shared with the route (most first), then member, file, line; each carries its current `label` and, when linked elsewhere, its `endpoint`. `unresolved_repo` (a member, or `*`) narrows both `unresolved` and `not_ruled_out` to that member and lifts the cap of 50; the totals then count that member only. The text form adds a `Cannot be ruled out (...)` block after the unresolved block, and, when the part is non-empty, the line `This answer is not closed`. Declaring `http_links.members` shortens the part.

**The not-fit part.** `not_fit_total` and `not_fit_by_member` count the calls whose values in their own member's code cannot reach the endpoint; the calls themselves are listed only when `not_fit_repo` names a member (or `*`), uncapped, each with its `path_patterns`. The text form says `Visible values do not fit (37: storefront 30, billing-api 7)` and how to list them. These calls could still reach the endpoint through a value set outside that code, so for a change that matters to a member's counted calls, list that member's part with `not_fit_repo` and check the ones whose patterns look close. `members_without_value_sets` names members that have no value sets yet, so their open calls are not in `not_fit` at all.

Every answer carries `link_run` (the latest run: `run_id`, `trigger`, `status`, `error` when failed, `started_at`, `completed_at`, `counts`, `model`, `members`) and `members_without_facts`. A member without stored HTTP facts is **unknown**, not callerless: the text says `<repo>: no HTTP facts, re-index`. After a failed latest run the answer is the last completed run's links, and the text says so; before the first run it says to run `lens index-links`. An unmigrated catalog is a tool error naming `lens migrate --workspace <ws>`. A handler lookup (`symbol`) without `repo` searches only the home member, as `get_symbol_context` does; pass `repo: "*"` to search every member. A route lookup needs `repo`. `dependencies` and `dependents` take one member, not `*`.

A caller (`HTTPCaller`) has `repo`, `file`, `line`, `symbol`, `scip_symbol`, `method`, `url_expr`, `label`, `provenance`, `confidence_class`, `confidence`, `facts_commit`, and, when they apply: `endpoint` (the identity `<member>|<route>|<handler>` of the endpoint a matched, model_linked or possible call reaches), `external_host`, `rank` (unresolved lists), for model outcomes `model`, `model_digest`, `evidence` (the redacted material the model saw) and `model_note`, and `path_source` and `path_source_name` (not for a `resolved` path), `path_values` and `path_patterns` (a closed set: `several`, or `resolved` from a value set; one pattern for an open call), `path_open_reason` (an open call). Always present: `path_state`. On a linked caller (`matched`, `model_linked`, `possible`) `measured` is the measured precision of that label for the decider that made the link: `{"precision", "n", "low", "high", "source"}`, with a 95% interval, from the public benchmark ([`bench/eval-http-oss/RESULTS.md`](../bench/eval-http-oss/RESULTS.md)); `{"status": "not_measured"}` when fewer than 10 links were measured (`model_linked` has no entry yet). `confidence` is unchanged and is a different thing: the score the decider gave, not a measured rate. An endpoint (`HTTPEndpoint`) has `identity`, `repo`, `methods`, `route`, `handler`, `scip_symbol`, `file`, `line`, `facts_commit`. Keys are pinned by `internal/mcpserver/types_test.go`.

**`get_symbol_context.http`** (omitted when the symbol neither serves an endpoint nor makes a call): `serves[]` (`endpoint`, `counts` of matched, model_linked, possible, unresolved candidates, `not_ruled_out`, `not_fit`, and up to 10 linked `callers`, matched first), `calls[]` (the symbol's own calls, with `path_state`, its source, and the value-set keys above), and `members_without_facts` (omitted when empty). `mode=callers` lists them all. Like every `get_symbol_context` lookup, one without `repo` searches only the home member, so on a member endpoint a symbol that lives in another member needs `repo` or `repo: "*"`.

**Status.** `index_status` and `lens status` (`--json`) carry `http_links`, the latest link run (`run_id`, `trigger`, `status`, `started_at`, `completed_at`, `counts`, `model`, `members`), omitted before the first run; for a failed run it adds `error` and the counts of the last completed run. Both also carry `host_map` (`declared`, `entries`) and, per member, `path_states` (`resolved`, `several`, `partial`, `unresolved`), `open_reasons`, `path_sources` and `value_sets`; the run summary above has the same keys. `lens status` text adds `http links: run <id> <status> at <time>: <counts>; model <name> <available|unavailable|off>`, and for a failed run appends ` (<error>)` after the time.

**Known limits.** One hop of wrapper functions, within one member; HTTP/REST only (no gRPC or queues); the model sees at most the 20 best-ranked candidates of a call, so a call whose true endpoint is not on that shortlist cannot be linked to it (it can only be `unresolved` or linked wrongly). Open items are rows in [`tasks.md`](tasks.md).

### HTTP evaluation (experimental)

`lens eval-http` scores ways of linking an HTTP client call in one member to the endpoint it reaches in another, against cases labelled by hand, so the HTTP cross-service resolver can pick a decider on evidence (spec 006). It is hidden from `lens --help`. It reads the index and the member checkouts and stores nothing: no ProjectLens table, no file in a member repository, no migration.

A public benchmark that runs it on three open-source codebases (pinned checkouts, adjudicated cases, `run.sh`, `analyze.py`, results) lives in [`bench/eval-http-oss/`](../bench/eval-http-oss/README.md).

```bash
./bin/lens eval-http candidates --out ~/eval/http-cases.yaml --sample 60
# set each case's expect: to an endpoint id from the comment lines above it, or none
./bin/lens eval-http --cases ~/eval/http-cases.yaml
./bin/lens eval-http --cases ~/eval/http-cases.yaml --deciders rules,qwen,autotrust --json
```

- **`eval-http candidates`** writes a labelling file: every HTTP caller the workspace shows, each with a comment line giving its method and redacted URL expression, a comment line with its path state and, when the path is not resolved, its source (`# path: unresolved parameter`), its shortlist of at most 20 endpoints as comment lines, and an empty `expect:`. The hidden `--shortlist-size N` changes the 20 (0 lists every endpoint, for the benchmark's recall-by-depth curve). `--sample N` lists N callers drawn at random, spread across members; the seed (`--seed`, else random) is written into the file. No decider runs and no model is asked. Like `eval-http`, it reads each member's stored HTTP call facts, so each shortlist is the one the link step stores (a call with a closed value set lists the endpoints its values may reach first), and a member whose facts are missing or built with another facts version fails the command with a message naming it: re-index it. `--reextract` lists callers and shortlists from the checkout text instead (no value sets).
- **`eval-http`** runs the deciders on every case of `--cases` and prints, per decider, correct, wrong, missed and false links, correct `none`, errors, precision, recall, latency, valid evidence and calibration; `--json` prints the same as JSON. Each case also reports the call's `path_state` and `path_source`, whether the case is `covered` by the callers answer (the endpoint is the call's link, on its candidate list, or the call cannot be ruled out for it, using the workspace's host map when it declares one) and the size `not_ruled_out` of that endpoint's cannot-be-ruled-out part (path facts for every case, the rest for link cases), and `wrong_rule_match_resolved` (rules linked another endpoint on a resolved path); the totals carry `link_cases`, `wrong_rule_match_resolved`, `covered` and the median and p90 of `not_ruled_out` (spec 010). By default the run scores each member's stored HTTP call facts, the ones the link step reads (value sets included, spec 011), so a member whose facts are missing or built with another facts version fails the run with a message naming it: re-index it. `--reextract` keeps the earlier text path (calls re-extracted from the checkout, no value sets; the report says `value_sets: false`). Each case also reports `path_state` (which may be `several`), `path_values` (a closed set's patterns), `path_open_reason` and `not_fit` (the call is in the expected endpoint's not-fit part); the totals add `value_sets` (true when any member's stored calls carry value sets; a fresh index without a value source reports false), `path_states` and `open_reasons` (counts over the link cases), `not_fit_link_cases`, and `wrong_rule_match_several` (rules linked another endpoint on a `several` path, per case too; `wrong_rule_match_resolved` keeps its resolved-only meaning). The stored endpoints are folded by identity, so a case labelled on a later line of a fold group is moved to the stored representative line (the number moved is printed on stderr); stored mode takes endpoint lines and config from the facts, not the checkout, so a file changed since indexing still counts, with only its indexed line as the endpoint span. A case with an empty `expect:` stops the run with an error naming its caller. A stale case (its caller or expected endpoint no longer found) is counted and not asked about; a cases file labelled for another workspace gets a stderr warning. Ctrl-C or SIGTERM stops the run with `eval-http: interrupted`, exit 1 and no report.
  `--json` also gives each decider a `cases` array, one entry per live case in case order with the keys `caller`, `expect`, `choice`, `score`, `outcome` and `tags` (`choice` is `""` when unanswered or errored; `score` is the chosen option's probability, `null` when the decider reports none), so a score cutoff can be measured per score; empty for an unavailable decider. The text report does not print it.
- **Deciders.** `--deciders` defaults to `rules`, a matcher that needs no model; no model request is made unless `qwen` or `autotrust` is named. `qwen` (`--qwen-model`, default `qwen3-coder:30b`) and `autotrust` (`--autotrust-model`, default `autotrust-jev:9b`) are asked once per case (autotrust once more, smaller, after a size rejection; see Input limits). `--qwen-endpoint` and `--autotrust-endpoint` default to `PROJECTLENS_OLLAMA_ENDPOINT`, else the `embeddings.endpoint` of the workspace's `config_path` (`http://localhost:11434` when unset); they are separate because `autotrust-jev` needs Apple's MLX runtime and may run on another host. `--timeout` (default `120s`) bounds each decision. Model requests go only to those endpoints: a redirect is not followed.
- **Unavailable decider.** When a model decider's service does not answer, the decider is asked nothing more, one stderr line names it with the reason, the report shows it unavailable (`"available": false`, zero counts), and the run still exits 0. Not answering means: the route is missing (Ollama answers `404 page not found`), or, before the service's first reply, the model is missing (Ollama's JSON 404 `model … not found`), the connection is refused or the host unreachable, or the host name does not resolve. A model or host lost after the first reply makes the remaining cases `error`s (`model not found`, `cannot connect`) and keeps the answers already given; nothing is retried.
- **Decision errors.** A timeout, a server error (5xx) or another status, and a malformed answer or one naming an option not listed are an `error` for that case only. After the run, stderr gets one line per decider with errors, each reason with its count (`qwen: 3 decision errors: status 500 (2), no answer within the time limit (1)`); the reasons are fixed text, never prompt or reply text.
- **Option limit.** `autotrust` sends at most the model's option limit (none included, so one candidate fewer), keeping the first, best-ranked candidates of the shortlist: 16 for `autotrust-jev`, 26 for `nimble`, 24 for `tev1`, 16 for any other model. A dropped candidate cannot be chosen; when that happened, stderr gets one line after the run saying for how many questions (`autotrust: shortlist capped at 15 candidates for 40 of 40 questions (model limit 16 options)`).
- **Input limits (spec 007).** Each question is fitted to its decider's input limit by leaving out configuration values only; the caller, wrapper excerpt and candidates are never cut, and a question that fits is sent unchanged. The size is estimated at 2.5 bytes per token. `qwen` always sends `options.num_ctx` (`--qwen-num-ctx`, default `32768`, must be above the 1024-token reply reserve); its input limit is `num_ctx` minus that reserve, and a reply that reports a prompt of at least that many tokens is an `error` (`prompt may have been cut`). `autotrust` fits to `--autotrust-input-limit` tokens (default 8192 for every model in the table, must be greater than 0 when given) and to a 65536-byte request body; a size rejection (HTTP 413, or an HTTP 400 naming the token count) is retried once with a smaller question, and a question that cannot fit is an `error` (`question too large for the model`). Values sharing no name segment with the call's URL expression, symbol, excerpt or wrapper fields go first, then the least related; ties drop the later value first, and the values kept keep their order. The segments too common to count are listed in [research R4](../specs/007-http-eval-input-fit/research.md#r4-relatedness-and-common-segments) (`fit.go` holds the list). The rules decider and the shortlist always use the full configuration.
- **Fit report (spec 007).** The JSON report adds per-decider run settings and fit counts (keys in the contract linked below), and stderr gets one line when any fit count is non-zero (`autotrust: fitted 83 of 83 questions to the input limit (8192 tokens, 65536 bytes); refitted 2; too large 0`).
- **Oracle shortlist (spec 008).** `--oracle` guarantees each live endpoint case's expected endpoint is among the first 15 candidates every decider sees: it stays where it is when retrieval already ranked it 0–14, otherwise it is moved or added at an index derived from the caller id. The JSON totals add `oracle` (true for an oracle run) and `oracle_placed` (answers moved or added, one per caller), and the text report adds `Oracle shortlist: N answers placed in the first 15 candidates (shortlist recall is retrieval's own)` after `Cases:`. `shortlist_recall` stays retrieval's own, measured before placement. Read a normal and an oracle run as a pair: the difference comes only from the cases retrieval missed or ranked 15–19, so it measures the decider with retrieval held out. A caller named by two live cases with different answers is refused (exit 1, naming the caller, before any model request), in oracle runs only. `candidates` does not take the flag.
- **Path completion.** Caller side: path constants resolve into the caller's path (Python module and class constants, keywords of a call assigned to a name, dict literals; C# `const`, `static readonly` and property values; relative paths such as `items/me` count, media types do not). A bare name the calling function assigns or takes as a parameter is never read as a constant, and `self.`/`this.` names look in the enclosing class first. A wrapper's own URL tail, a constant built from interpolation or concatenation, and a local variable assigned once in the calling function only help rank the shortlist; the rules decider never uses them. Model deciders are shown the resolved path (the one the rules decider uses, with `{param}` for each value filled in at run time) when there is one, or the path with the base left unchecked, marked `(host not found in config)`, when only that resolves, or else the literal path after a base variable with no known value (`path after an unresolved base`). Endpoint side: the extractor also reads FastAPI `add_api_route`, `path=` decorators, ASP.NET `MapHealthChecks` and `MapMethods`, and joins router prefixes onto templates within a file (FastAPI routers, Flask blueprints, `MapGroup`) and across files (`include_router`, `register_blueprint`, Django `include()`), matched by module name; commented-out code is ignored, and a Flask `register_blueprint(url_prefix=...)` replaces the blueprint's own prefix. Anything ambiguous is left as written: a name with two values (or a path and anything else), a router reached by two prefix chains, or a router declared twice in one scope. Base forms: [research R3](../specs/006-http-eval/research.md#r3-pattern-extraction-instead-of-tree-sitter).
- **Fresh index.** Source text comes from the indexed files that are not test or generated code, read from the checkout; a file whose content no longer matches its indexed checksum is skipped and counted, so reindex first. Members not ready are skipped with a stderr line.

Flags, exit codes, JSON keys and both file formats: [`contracts/cli-eval-http.md`](../specs/006-http-eval/contracts/cli-eval-http.md), extended by spec 007's [contract](../specs/007-http-eval-input-fit/contracts/cli-eval-http.md) (`--qwen-num-ctx`, `--autotrust-input-limit`, the run-settings and fit keys) and spec 008's [contract](../specs/008-http-eval-oracle/contracts/cli-eval-http.md) (`--oracle`, the oracle totals), which is the current one. The JSON keys and exit codes are an agent-facing contract. The fixture workspace [`testdata/http-workspace/`](../testdata/http-workspace/) with its labelled `cases.yaml` is a worked example; `make smoke` runs it.

**What is read and masked.** Configuration values come only from files git tracks in each member (`appsettings*.json`, `*.yaml`, `*.yml`, `*.toml`, outside hidden, `vendor`, `node_modules`, `bin` and `obj` directories); `.env*`, untracked files and symlinks are never read. Only values under URL-like keys are kept (the key path's last segment names a URL, URI, host, endpoint, address, server or base, such as `url`, `base_url`, `OrdersUrl`, `api_base`), and a key that looks like a secret (`secret`, `password`, `passwd`, `token`, `key`, `credential`) or a value carrying a connection-string credential or an ambiguous `@` is dropped. Every URL loses its userinfo, query and fragment, and code excerpts lose private-key blocks, `Bearer` tokens, JWT-shaped strings, quoted 32+ character base64/hex strings, and connection-string password values (the resolved path shown to model deciders also loses any path segment of 32+ base64/hex-like characters, unless it is words joined by - or _), before anything reaches a prompt, the report or a file; the report counts each (`config_dropped`, `urls_stripped`, `excerpt_redactions`). The exact rules, and the shapes the excerpt masking does not cover: research [R5](../specs/006-http-eval/research.md#r5-configuration-values-and-secrets) and [R6](../specs/006-http-eval/research.md#r6-redaction-before-any-prompt-or-output).

**Keep the files private.** The cases file, the candidates file and saved JSON reports hold private paths and URLs: keep them outside every member repository and do not commit or share them. `--cases` and `--out` are refused (exit 1) when they resolve inside a member repository (one the registry declares or the catalog still knows), with symlinks followed and directories compared by identity, so on a case-insensitive file system `…/orders` is refused for a member at `…/Orders`. `candidates` creates its file with mode `0600` in a directory that must exist, and never overwrites one: remove it or choose another `--out`.

**Live model test.** `PROJECTLENS_EVAL_LIVE=1 go test -tags integration ./internal/httpeval/ -run TestLive` asks both model deciders two fixture-shaped questions on real endpoints and checks the answers are well formed. The endpoints come from `PROJECTLENS_EVAL_QWEN_ENDPOINT` and `PROJECTLENS_EVAL_AUTOTRUST_ENDPOINT`, each falling back to `PROJECTLENS_OLLAMA_ENDPOINT`, then `http://localhost:11434`. Without `PROJECTLENS_EVAL_LIVE=1` the test skips, so `make test-int` and CI never call a model.

### Agent Setup

```bash
lens agent install <claude|codex> [--dry-run] [--force] [--url URL] [--port N] [--assets DIR]
lens agent uninstall <claude|codex|all> [--dry-run] [--force]
lens agent status [claude|codex] [--json] [--assets DIR]
lens agent doctor [claude|codex] [--json] [--url URL] [--assets DIR]
```

Run from inside a member repository: install finds the workspace member
whose path is the repository's git root and writes
`http://localhost:<port>/<workspace>/<repo>/mcp`. The root flags
`--workspace` and `--repo` pick a member instead of the current directory,
and `--registry` names the registry. A repository that belongs to no
workspace fails with guidance to add it (`root:` or `repos:`) and run
`lens workspace sync`, or to pass `--url`. `lens agent` never opens the
database.

| Flag | Commands | Purpose |
|---|---|---|
| `--dry-run` | `install`, `uninstall` | Show what would change; write nothing. |
| `--force` | `install`, `uninstall` | `install`: overwrite items you changed, and take over items lens does not manage. `uninstall`: remove recorded items even if you changed them; it never touches anything lens did not record. Neither writes a tracked file or through a symlink. |
| `--url` | `install`, `doctor` | MCP server URL (`http` or `https`, with a host; an explicit port must be 1-65535). Default for `install`: derived from the workspace registry and port. For `doctor`: check this URL instead of the installed one. |
| `--port` | `install` | MCP server port, 1-65535 (default `$PROJECTLENS_MCP_PORT` or 8484). Range-checked even when `--url` is given. |
| `--assets` | `install`, `status`, `doctor` | Path to the ProjectLens `agent/` directory. Default: the checkout the binary was built from. |
| `--json` | `status`, `doctor` | Print machine-readable output. |

With `--json`, stdout is a JSON array and nothing else. Every key is always
present; unset strings are `""`.

| Command | Element keys |
|---|---|
| `status` | `agent`, `kind`, `id`, `path`, `state`, `owned`, `tracked`, `detail` |
| `doctor` | `name`, `agent` (`""` when not per agent), `result`, `detail`, `next` |

Exit codes: `status` exits 1 when any item is not current, nothing is
installed, or wiring is still on disk that no manifest owns; `doctor` exits 1
when a check fails or nothing is installed; a usage error exits 2; `install`
and `uninstall` exit 0 even when items were skipped, blocked, or need a manual
step, so run `lens agent status` afterward.

For the walkthrough, item states, worktrees, and limitations, see
[`AGENT_SETUP.md`](AGENT_SETUP.md).

### Architecture dashboard

`make understand-dashboard` serves the Understand-Anything knowledge-graph
dashboard for this repo: an interactive view of architectural layers,
components, and edges produced by the `/understand` Claude Code skill. This is
contributor tooling for exploring structure, distinct from `make tui` (the
operational product TUI).

```bash
make understand-dashboard
```

Prerequisites:

- Run the `/understand` skill in Claude Code once to generate
  `.understand-anything/knowledge-graph.json` (gitignored, local only). The
  target aborts with a hint if the graph is missing.
- The understand-anything plugin must be installed; the target resolves its
  bundled Vite dashboard under `~/.claude/plugins/cache/` (newest version
  wins). Override with `UNDERSTAND_GLOB=/path/to/packages/dashboard` if it
  lives elsewhere.

The dev server prints a tokenized URL (e.g. `http://127.0.0.1:5173/?token=...`);
open it in a browser — the `?token=` is required or the dashboard shows an
access gate. Stop the server with `Ctrl+C`.

### TUI

```bash
make tui
```

The TUI builds `./bin/lens` and `./bin/lens-tui`, then runs the dashboard. It reads `.env` through the Go autoload path used by the binaries.

The TUI shows one workspace member, picked at start-up; the header shows `workspace/repo`. There is no in-TUI picker yet.

| Variable | Effect |
|---|---|
| `WORKSPACE` | Workspace slug. Default: `default_workspace`, else the only workspace. |
| `REPO` | Member slug. Default: the member containing the current directory, else the first member. |
| `PROJECTLENS_REGISTRY` | Registry path; default `./configs/workspaces.yaml`, then the build checkout's. |

```bash
WORKSPACE=shop REPO=billing make tui
```

Every job it launches passes `--registry`, `--workspace`, and `--repo`, and sets `PROJECTLENS_DATABASE_URL` in the child's environment (not `--db`, so a password never shows in argv, `ps`, or the job header), so writer-lock and migration behavior match the CLI.

Views:

| View | Purpose |
|---|---|
| Health | Database and overall state of the latest run (any stage); Files, Symbols and Edges come from the latest code run's `metrics`, so they stay visible when a later stage ran last, and show `—` only when no code run exists. |
| Pipeline | Stage freshness and action shortcuts; each card shows the stage's primary count with its label (files, tables, commits, chunks, packages). |
| Storage | Table sizes and indexed-state shape. |
| Runs | Recent `index_runs`. |
| Config | Repository, database, MCP URL, provider config/probes. |
| Jobs | Live and historical TUI-launched subprocess runs. |

Navigation keys:

| Key | Action |
|---|---|
| `up`/`k`, `down`/`j` | Move selection. |
| `enter` | Focus selected section. |
| `esc`/`h` | Back. |
| `tab`, `shift+tab` | Next/previous section. |
| `r` | Refresh focused section. |
| `?` | Help. |
| `q`, `ctrl+c` | Quit. If a job is running, quit requests cancellation and drains completion. |

Indexer action keys:

| Key | Subcommand | Confirmation |
|---|---|---|
| `R` | `reindex` | `y/N` after changed-file preflight. |
| `F` | `reindex --full` | Type `reindex`. |
| `E` | `index-embed` | `y/N` after pending-chunk preflight. |
| `S` | `index-summarize` | `y/N` after pending-package preflight. |
| `H` | `index-history` | `y/N` after new-commit preflight. |
| `D` | `index-datastore` | `y/N` after datastore-table preflight. |
| `A` | `index-all` | Type `all`. |
| `c` | Cancel running job | No confirmation. |
| `J` | Jump to Jobs | No confirmation. |

TUI operational details:

| Topic | Behavior |
|---|---|
| Main TUI log | `PROJECTLENS_TUI_LOG_FILE`, default `/tmp/projectlens-tui.log`. |
| Subprocess logs | `PROJECTLENS_TUI_RUNS_DIR`, default `~/.projectlens/tui-runs`, fallback `/tmp/projectlens-tui-runs`. |
| Binary resolution | `PROJECTLENS_BINARY` first, then sibling `lens` next to `lens-tui`, then `PATH`. |
| Missing binary | Blocking error modal with hint to set `PROJECTLENS_BINARY`, place sibling binary, or add to `PATH`. |
| Writer lock busy | The launched CLI exits with code 75; the Jobs view and drawer show the log tail containing the holder line. |
| Refresh after actions | Successful terminal messages refresh the action's configured sections plus Jobs. |

### MCP

```bash
make mcp
# or
make build-lens-mcp && ./bin/lens-mcp [--registry PATH]
```

One `lens-mcp` process serves every workspace in the registry (`--registry`, else `$PROJECTLENS_REGISTRY`, then the usual [lookup order](#registry)) on port `$PROJECTLENS_MCP_PORT` (default `8484`). It reports server version `0.1.0-alpha`.

| Endpoint | Home | Default scope |
|---|---|---|
| `http://localhost:8484/<ws>/<repo>/mcp` | `<repo>` | That member. Agents installed in a member repository use this one. |
| `http://localhost:8484/<ws>/mcp` | none | Every member. |

| Request | Response |
|---|---|
| A mounted endpoint | Streamable HTTP MCP. |
| `/<ws>/...` for a workspace whose catalog cannot be opened (not migrated, database down at start-up) | HTTP 503 with a JSON `hint`: `lens migrate --workspace <ws>`. The other workspaces keep serving. |
| Anything else, including the old `/mcp` and `/<slug>/mcp` | HTTP 404. |

Endpoints are mounted at start-up for every member in the catalog (active or missing). After `lens workspace sync` adds a member, **restart `lens-mcp`**; until then a call naming it returns "added after the server started; restart lens-mcp". A member that is not ready (schema missing) is logged at start-up and skipped by its calls.

The MCP server is local-only and unauthenticated; do not expose it to a network you do not control.

#### The `repo` Argument

Every tool takes an optional `repo` string:

| `repo` | Scope |
|---|---|
| omitted | The home member, or every member on `/<ws>/mcp`. |
| a member slug | That member only. |
| `"*"` | Every member. |

- A slug not in the catalog is a tool error: `unknown repo "x"; members: a, b, c`.
- Fan-out tools (`find_symbol`, `search_code`, `get_package_summary`, `search_knowledge`, `index_status`) return a `scope` object: `requested` (`home`, a slug, or `*`), `members`, `counts` (matches per member before the cap), `skipped` (`{repo, reason}` with reason `missing`, `not_indexed`, `not_ready`, or `error: <msg>`), and `truncated`. Scored lists merge by score; ties go to the home member, then slug order. The cap is the requested count or the tool default.
- Under `repo: "*"` (or no home), a `not_indexed` member is skipped. Named directly (home or slug), it answers like an unindexed repository always did.
- Single-member tools (`get_symbol_context`, `get_change_history`, `get_coupling`) with `repo: "*"` or no home ask every eligible member: one match returns that member's payload; none returns `not_found` with `scope`; several return `AmbiguousMemberPayload` `{query, ambiguous_repo: true, candidate_repos, hint}`, and the agent should call again with `repo`.
- `get_data_context` and `list_data_containers` ask every member by default, even on a member endpoint, because a container's readers and writers usually live in several repositories; `repo` limits whose accesses are listed. Their answers merge code containers across members (below), and catalog values always come from every member. A SQL table, from a migration or a model, is its member's own: the same table name in two members is two tables, never merged.
- Text output tags every hit with its member, `[repo]`; knowledge hits are tagged `[repo]` or `[workspace]`. A cross-member text answer ends with the skipped members and a truncation note when they apply.

MCP tools, from `internal/mcpserver/tools.go` and `internal/mcpserver/knowledge_tools.go`:

| Tool | Purpose |
|---|---|
| `find_symbol` | Find a symbol (Go, C#, or Python) by name, optionally filtered by kind and language. |
| `search_code` | Natural-language search for relevant code in any indexed language, optionally filtered by language. Renamed from `search_go_context` in 0.1. |
| `get_symbol_context` | Symbol, callers, callees, implementors, bases, and derived types. Calls through an interface or abstract class are followed to the implementations ([Interface dispatch](#interface-dispatch)). Takes `name` or `scip_symbol` (below). `data_access[]` lists the containers and tables the symbol reads, writes, or references (`direction`, `kind`, `database`, `name`, `line`, `confidence_class`, `provenance`, `via`, `candidate_databases`; `catalog`/`member` when no member defines the value; `hops`, `via_scip`, `calls`, `via_repo` for a container reached through a helper in another member; `through` for one reached through an interface), sorted by kind, database, name; the key is absent when there are none. A table a Django model or an EF Core entity maps has the name and kind `get_data_context` gives it, and its text line ends the name with `(model table)`, which tells it from a declared container of the same kind and name ([Model Tables](#model-tables)). |
| `get_http_links` | Cross-service HTTP links read from the workspace catalog: `mode` `callers`, `dependencies`, `dependents` or `map`. Args, payload keys and labels: [Cross-service HTTP links](#cross-service-http-links). `get_symbol_context` also returns an `http` block. |
| `get_package_summary` | Purpose, exports, and dependencies of a Go package, C# namespace, or Python module. |
| `get_data_context` | Who reads and writes one data container or SQL table, across every member by default. Args: `name` (container or table name; `edges` or `public.edges`), optional `database`, `kind`, `repo`. Lines are grouped by `repos[]` (`readers`, `writers`, `references` are full counts; `lines[]` and `reference_lines[]` capped at 200 in all, `truncated` then true); each line has `direction` (`read`, `write`, `both`, `reference`), `symbol` (empty for module-level code), `scip_symbol`, `file_path`, `line`, `confidence_class`, `provenance` (`data_access`, `sql_scanner` or `orm`), plus `via`/`hops` when inferred and `candidate_databases` when ambiguous (an `orm` line has neither `hops` nor `candidate_databases`, and `via` only for a project method). SQL tables from a migration also return `columns`; a table Django models or EF Core entities map returns `models[]` (`repo`, `model`, `file_path`, `line`, `name_source` `explicit`, `default` or `builtin`; `file_path` is empty for Django's own). `model_tables_missing[]` lists members in scope whose model tables are unknown ([Model Tables](#model-tables)). A name in several databases returns `ambiguous: true` with `candidates[]` (`kind`, `database`, and `repo` for a SQL table) and no lines: call again with `database`, or with `repo` when the same SQL table name exists in several members. For SQL names, an exact table name in any member wins over `.<name>` suffix matches. `unresolved[]` (capped at 20, `unresolved_count` the total) lists catalog-named accesses whose catalog member no indexed member defines: they might be the container. It is also returned with `not_found` and `ambiguous` answers (of `kind` when given, else any kind). Consumers that reach the container through a helper in another member are listed too, with optional `via_scip`, `calls` and `via_repo` beside `via` and `hops`, and `unresolved_calls[]` + `unresolved_call_count` list calls that several helpers match ([Linked consumers](#data-containers)). A call with `repo` set answers for the containers that repo's linked lines reach. SQL readers and writers come from the Go SQL scanner (`datastore.sql_scan_paths`) and from Django models and EF Core entities; other ORMs and SQL strings in C#/Python are not detected. Contract: [`contracts/mcp-tools.md`](../specs/003-shared-data-containers/contracts/mcp-tools.md). |
| `list_data_containers` | Every data container and SQL table the workspace knows, as `databases[]` (`kind`, `database`, `containers[]` with `name`, `readers`, `writers`, `references`, `repos`), sorted by kind, database, name; `database: ""` holds SQL tables and containers whose database is unknown. Each member's SQL tables, from migrations, Django models or EF Core entities, are listed on their own, with `repo` naming the member, also when no code uses them; code containers merge across members and carry no `repo`. Optional `kind`, `database`, `repo`. `unresolved_count` counts catalog members no member gives a value. `readers`, `writers` and `repos` include linked consumers (a container a repo reaches only through a library is listed for it, also with `repo` set); `unresolved_call_count` counts unresolved calls ([Linked consumers](#data-containers)). `model_tables_missing[]` is as in `get_data_context`. |
| `index_status` | Index freshness per member, the latest workspace run, and provider health. The home member by default; `repo: "*"` (or no home) lists every member. Each member's `stages.<stage>` is `{status, age_minutes, completed_at, metrics}`; stage counts live in `metrics`. Fields: the workspace changes table below, or [`contracts/mcp-tools.md`](../specs/002-workspaces/contracts/mcp-tools.md). When the workspace config declares `datastore.data`, each member also reports a `data` block (access counts by class, `references`, `unresolved`), and `data_declarations_unmatched` lists declarations no member matched, judged over every member whatever the scope (`[]` when all match; absent unless every member has a code run that recorded its matches). `lens status` shows the same block and list. Declaration and validation: [Data Containers](#data-containers). Each indexed member also reports `model_tables`, with or without a declaration ([Model Tables](#model-tables)). |
| `get_change_history` | Recent commits for a file or symbol. Takes `name` (a file path is tried first) or `scip_symbol` (below). |
| `get_coupling` | Files that frequently change with a target file. |
| `save_knowledge` | Persist durable lessons, conventions, decisions, and similar entries, for one member (`scope: "repo"`, default) or the whole workspace (`scope: "workspace"`). |
| `search_knowledge` | Search captured knowledge by query, category, or anchor. Workspace-wide entries are always included. |

`get_symbol_context` and `get_change_history` resolve one symbol exactly. They never pick among several matches:

| Argument or answer | Rule |
|---|---|
| `scip_symbol` | The exact symbol id, from a `find_symbol` hit or a `candidates` list. When set, it is the only lookup, and `name` may be omitted. One of the two is required. |
| `name` | Go spellings `*T.N`, `(*T).N`, `(T).N` and `T.N()` are normalized to `T.N`. A dotted `Q.N` matches `N` with receiver `Q` (`*` ignored) or package `Q` (last path or namespace segment), case-sensitive, then case-insensitive. Otherwise, symbols named exactly `name`, case-sensitive, then case-insensitive. A C# type that matches with only its own constructors resolves to the type. Mechanism: [`internals.md`](internals.md#mcp-query-flow). |
| `file_path` | Keeps only candidates declared in that repo-relative file. If none remain, the answer is not found. |
| One match | The normal answer. Its `target` carries `scip_symbol`. |
| Several matches | `ambiguous: true`, `candidates` (`SymbolHit`s with `scip_symbol`, sorted by path then line, at most 20), and `candidate_count` (the total). No callers, callees, or history. The text lists `scip_symbol kind file:line` per candidate. Call again with one candidate's `scip_symbol` (and `repo`, from a workspace endpoint). When all candidates share one `scip_symbol` (several Go `func init` in a package), narrow with `file_path` instead. |
| No match | `not_found`. |

Across members (`repo: "*"` or no home), an ambiguous member answer counts as a match, so the [`repo` rules](#the-repo-argument) apply.

#### Interface dispatch

A C#/Python call whose receiver is declared as an interface or abstract class is stored as a call to that type's own method. When a tool answers, ProjectLens works out which methods implement it, across every member of the workspace, so indexing order does not matter ([how](internals.md#interface-dispatch)).

| Answer | Rule |
|---|---|
| One implementation, and nothing hidden | The hit is `inferred`. |
| Several, or one that may not be the only one | Each hit is `ambiguous`, up to `resolution.ambiguity_cap`. |
| More than the cap | None is listed; `dispatch_over_cap[]` names the interface method and the count. |

| Tool or field | Meaning |
|---|---|
| `callers[]`, `callees[]` hits: `dispatch` | `through`, `through_scip`, `through_repo` (the interface method and its member) and `implementations`. Absent on a direct call. A callee may be in another member (`repo`); a caller never is. |
| `get_symbol_context`: `dispatch_over_cap[]` | Same four keys, one entry per interface method above the cap, for the symbol's calls and for the symbol as an implementation. |
| Data lines (`get_data_context`, `data_access[]`): `through` | The access passes this interface method. Only a certain dispatch gives a line. |
| `unresolved_calls[]`: `through` | The candidates are implementations of this method, so none is attributed. |
| `reindex_needed[]` | Members without current dispatch facts: run `lens reindex` for each. |

Not followed: overrides of a concrete virtual method, interfaces no member defines, and dependency-injection registration (it does not pick among several). Generic arguments are ignored: `IHandler<OrderPaid>` counts every `IHandler` implementation. The `lens` CLI and `search_code` read stored edges only, so they show the call to the interface method and no implementation. Contract: [`contracts/mcp-tools.md`](../specs/012-interface-dispatch/contracts/mcp-tools.md).

Shared data container changes (breaking; contract: [`contracts/mcp-tools.md`](../specs/003-shared-data-containers/contracts/mcp-tools.md)):

| Tool or field | Change |
|---|---|
| `get_table_context` | Removed, no alias. Use `get_data_context` with the table name: the same SQL readers and writers (`provenance: sql_scanner`) and `columns`, now as `repos[].lines[]` instead of `read_by[]`/`written_by[]`, across every member by default. |
| `get_data_context` | New (above). |
| `list_data_containers` | New (above). |
| `get_symbol_context` | Additive: `data_access[]`. |
| `index_status` | Additive: `members[].data` and `data_declarations_unmatched` when the workspace declares `datastore.data`. |
| Edges | New `provenance: data_access` on `reads_table`, `writes_table`, and the new `references_table`. |

Interface dispatch (spec 012): the keys above are additive. **Behavior correction:** a call on a declared interface or abstract type no longer lists same-named methods of unrelated types, and a data line that rested on such a name match with several implementations is now an unresolved call.

Cross-repository data consumers (additive, spec 004; contract: [`contracts/mcp-tools.md`](../specs/004-cross-repo-data-consumers/contracts/mcp-tools.md)):

| Tool or field | Change |
|---|---|
| `get_data_context` | Lines gain optional `via_scip`, `calls`, `via_repo`; payload gains `unresolved_calls[]` and `unresolved_call_count`. |
| `list_data_containers` | Counts include linked consumers; new `unresolved_call_count`; the text ends with an unresolved-call line when it is not 0. |
| `get_symbol_context` | `data_access[]` hits gain optional `hops`, `via_scip`, `calls`, `via_repo`. |
| `index_status` | `metrics.data` of the code stage gains `outbound_calls` and `reexports`. |
| Edges | Syntax `calls` edges gain a `line` property (the first call site of the pair). |

Model tables (additive, spec 013; contract: [`contracts/mcp-tools.md`](../specs/013-django-model-tables/contracts/mcp-tools.md)):

| Tool or field | Change |
|---|---|
| `get_data_context` | Answers for tables Django models map; new `models[]` and `model_tables_missing[]`. |
| `list_data_containers` | Lists those tables, with `repo`; new `model_tables_missing[]`. |
| `get_symbol_context` | `data_access[]` includes those tables; the text marks them `(model table)`. |
| `index_status`, `lens status` | New `members[].model_tables`: counts, `null` (re-index), or absent (not indexed). |
| Edges | New `provenance: orm` on `reads_table`, `writes_table` and `references_table`. |

EF Core entities (additive, spec 014; contract: [`contracts/mcp-tools.md`](../specs/014-efcore-model-tables/contracts/mcp-tools.md)): the same tools and fields also answer for tables EF Core entities map; `model_tables_missing[]` also names members with C# files; `unattached` has the new reasons `generic_entity`, `raw_sql` and `no_table`. Every indexed member shows `model_tables: null` until its next `lens reindex`.

Generic base classes in EF Core (additive, spec 015; contract: [`contracts/mcp-tools.md`](../specs/015-efcore-generic-bases/contracts/mcp-tools.md)): the lines of `get_data_context` and the `data_access[]` of `get_symbol_context` have the new optional `for_classes[]`. `get_symbol_context` lists at most 200 `data_access[]` entries; `data_access_count` is the full number when some are cut. Indexed members show `model_tables: null` until their next `lens reindex`.

Generic repositories used without a subclass in EF Core (additive, spec 016; contract: [`contracts/mcp-tools.md`](../specs/016-efcore-open-repositories/contracts/mcp-tools.md)): the same fields also list the functions that use `IRepository<Order>`, with the repository's function in `via`; `unattached.generic_entity` is smaller. Indexed members show `model_tables: null` until their next `lens reindex`.

Exact symbol resolution changes (breaking; design: [`2026-11-30-exact-symbol-resolution-design.md`](2026-11-30-exact-symbol-resolution-design.md)):

| Tool or field | Change |
|---|---|
| `get_symbol_context`, `get_change_history` | **Behavior correction:** a name that matches several symbols returns `ambiguous` with `candidates`. Before, the top lexical hit was used and ties went to the first file path, so the agent could silently get the wrong symbol. `file_path` now filters every exact match, not only the top 10 hits. |
| `get_symbol_context`, `get_change_history` | New optional `scip_symbol`. `name` is no longer required when `scip_symbol` is set. |
| `SymbolHit` | New `scip_symbol` field: `find_symbol` and `search_code` hits, `get_symbol_context` targets, candidates, and graph lists. |
| `get_symbol_context` | Top-level `scip_symbol` removed; read `target.scip_symbol`. |

Workspace changes in 0.1 (breaking; contract: [`contracts/mcp-tools.md`](../specs/002-workspaces/contracts/mcp-tools.md)):

| Tool or field | Change |
|---|---|
| Endpoints | `/mcp` and `/<slug>/mcp` are gone; use `/<ws>/<repo>/mcp` or `/<ws>/mcp`. |
| Every tool | New optional `repo` argument (above). |
| `search_go_context` | Renamed `search_code`; payload type `SearchCodePayload`. `degradation` stays, and a degraded member's reason is prefixed with its slug. |
| `SymbolHit` | New `repo` field on every hit. |
| `find_symbol`, `search_code` | Payload adds `scope`. |
| `get_package_summary` | Payload becomes `{package_name, language?, packages[], scope}`; each package carries `repo`, home first, then by slug. |
| `get_symbol_context`, `get_change_history`, `get_coupling`, `get_table_context` (removed since; see above) | Payload adds `repo`; `scope` when the call fanned out; `AmbiguousMemberPayload` when several members match. |
| `index_status` | Payload becomes `{workspace, home?, members[], workspace_run?, providers, scope}`. Each member: `repo`, `state` (`ready`, `not_indexed`, `not_ready`, `missing`), `last_indexed_at`, `indexed_commit`, `head`, `dirty`, `stale`, `last_run`, `stages`, `languages`. The home member by default; `repo: "*"` (or no home) lists every member, including missing and not-indexed ones. |
| `save_knowledge` | New `scope` (`repo` or `workspace`) and `repo` (the owning member; required on `/<ws>/mcp` for repo scope; `"*"` rejected); anchors take an optional `repo`. A repo-scoped entry whose anchors name another member is rejected: "anchors span repos a, b: save with scope workspace". Payload adds `knowledge_scope` and `repo`. |
| `search_knowledge` | Default scope is the home member plus workspace-wide entries; a slug gives that member plus workspace-wide; `"*"` gives everything. Each entry adds `knowledge_scope` and `repo` (omitted for workspace entries). Payload adds `scope`. |

Multi-language changes (all additive; tool names as of 0.1; contract: [`contracts/mcp-tools.md`](../specs/001-multi-language-indexing/contracts/mcp-tools.md)):

| Tool or field | Change |
|---|---|
| `find_symbol`, `search_code`, `get_package_summary` | New optional `language` parameter: `go`, `csharp`, or `python`. The payload echoes it as `language`. |
| `find_symbol` `kind` | Adds `type`, `class`, `record`, `enum`, `delegate`, `constructor`, `property`, `field`, `event`, `module_var`. |
| `SymbolHit` (`find_symbol`, `search_code`) | New `language` field. |
| `search_code` semantic hits | **Behavior correction:** now returns multiple semantic hits; before, a deduplication bug collapsed them into one. |
| `search_code` routing | snake_case and dotted identifiers (`save_widget`, `Widget.Save`) route to exact-symbol lookup, like Go identifiers, except file names whose last segment is a common extension (`main.go`, `index.yaml`, `Billing.csproj`), which keep semantic + lexical search. In that lookup and in `find_symbol`, a dotted name matches its last segment inside the named type, namespace, or module (`Widget.Save` finds `Save` in `Widget`; `reports.service.build_rows` finds `build_rows` in `reports.service`). |
| `get_symbol_context` `callers`, `callees` | **Behavior correction:** now `calls` edges only. Before, any symbol-to-symbol edge leaked in, including `implements` and `imports`. Same shape. |
| `get_symbol_context` `callers`, `callees` of Go symbols | **Behavior correction:** now exact. Each Go edge is matched to its symbol by exact SCIP id, so same-named functions and methods in other packages no longer appear; reindex fully once after upgrading (see [Index](#index)). Same shape. |
| `get_symbol_context` `implementors` | Returned for any type with incoming `implements` edges, not only interfaces. |
| `get_symbol_context` `bases`, `derived` | New: `bases` are targets of outgoing `inherits`/`implements` edges, `derived` are sources of incoming `inherits` edges. `trust.worst_class` covers them. |
| Relationship hits | C#/Python edges carry `provenance: syntax` and `confidence_class` `inferred` (one candidate) or `ambiguous` (one of 2..cap candidates). |
| `get_package_summary` `package_name` | Accepts a C# namespace (`Acme.Billing`) or Python dotted module (`billing.service`). Exact match first, then last-segment match. |
| `index_status` | New `languages` map (per member since 0.1: `members[].languages`): `{files, symbols, edges, status, reason?, dropped_edges?}` per language with files, `status` one of `ok`, `degraded`, `failed`; `dropped_edges` (only when nonzero) counts C#/Python edges skipped because two files declare the same SCIP id. |
| `lens report` | The code stage `metrics` (JSON) include `languages`; Markdown adds a per-language line. `lens status` JSON is unchanged. |

`get_change_history`, `get_coupling`, `save_knowledge`, and `search_knowledge` are unchanged and work for C# and Python paths and SCIP ids (`csharp services/billing/Billing.csproj Acme.Billing . InvoiceService#Charge(Invoice).`).

Agent-specific MCP wiring belongs in `docs/AGENT_SETUP.md`.

### Docker

Docker runs **Postgres only**. ProjectLens itself (`lens`, `lens-mcp`, `lens-tui`) runs on the host, because one process serves repositories from anywhere on disk.

```bash
make docker-up       # postgres (pgvector/pgvector:pg16)
make docker-logs
make docker-down
make docker-clean    # DESTRUCTIVE: docker compose down -v, deletes the data volume
```

Docker environment:

| Variable | Purpose |
|---|---|
| `PROJECTLENS_DB_PASSWORD` | Postgres password, default `projectlens`. |
| `PROJECTLENS_DB_PORT` | Host Postgres port, default `5433`. |

### Migration

```bash
make migrate                            # default workspace
make migrate WORKSPACE=shop
# or
./bin/lens migrate [--workspace shop] [--repo billing]
```

`migrate` syncs the workspace, migrates the catalog `ws_<w>` (the repository chain `migrations/*.up.sql`, then the catalog chain `migrations/catalog/*.up.sql`), then every active member schema `ws_<w>__<r>` (only `--repo`'s when set). Each schema keeps its own `schema_migrations`, and the run is idempotent. The `pgvector` extension is database-global and created once. `bootstrap`, `workspace init`, and workspace-wide index commands migrate too; use `migrate` to catch up a database without reindexing.

`index-backfill-provenance` is an idempotent post-migration repair command for edge rows that pre-date migration 006 or were written by older/broken producers. It performs partial-field repair via `COALESCE` — rows are touched when **either** `provenance` or `confidence_class` is NULL, and an already-set value on the other column is preserved. Per-edge-type defaults live in `cmd/lens/main.go::edgeProvenanceDefaults`; see `docs/2026-05-22-confidence-and-provenance-design.md` for the design rationale and full vocabulary. Re-runs on a fully-filled set update zero rows.

Verify the trust invariant after the backfill:

```bash
psql "$PROJECTLENS_DATABASE_URL" -c \
  "SELECT COUNT(*) FROM edges WHERE provenance IS NULL OR confidence_class IS NULL;"
```

A non-zero result indicates a writer that is not yet attaching trust fields; add it to the writer table in `docs/internals.md` and re-run the backfill.

## Troubleshooting

| Symptom | Check | Fix |
|---|---|---|
| No registry | `no workspaces.yaml found (pass --registry, set PROJECTLENS_REGISTRY, ...)`. | `cp configs/workspaces.example.yaml configs/workspaces.yaml`, or pass `--registry`. See [Registry](#registry). |
| Old registry format | `... is the old projects.yaml format; ProjectLens 0.1 uses workspaces`. | Convert it: [Converting From `projects.yaml`](#converting-from-projectsyaml). |
| No database URL | `no database URL: pass --db, set PROJECTLENS_DATABASE_URL, or set database_url in the registry`. | Set one of the three; see [Database URL](#database-url). |
| Several members, no `--repo` | `several members and the current directory is in none of them: pass --repo (members: ...)`. | Run from inside a member, or pass `--repo <slug>`. |
| Member not usable | `member X of workspace W is not usable: not_ready: schema ... does not exist`. | `lens migrate --workspace W`. |
| Unknown repo from an agent | Tool error `unknown repo "x"; members: ...`, or "added after the server started; restart lens-mcp". | Use a listed slug; restart `lens-mcp` after `workspace sync` adds members. |
| DB connection failure | `connecting to database` error. | Start Docker Postgres (`make docker-up`), verify `PROJECTLENS_DATABASE_URL`, and confirm port `5433` is reachable. |
| Provider failure | Ollama probe failure or `connection refused` when embedding. | Confirm Ollama is running (`ollama serve`), the configured model is pulled, and `PROJECTLENS_OLLAMA_ENDPOINT` is reachable. |
| Stale index | `index_status` or `lens status` shows a member `stale`, old stage ages, or `not_indexed`. | Run `make reindex REPO=<slug>` for code changes or `make index-all` for all stages and members. |
| Writer lock busy | Exit code 75 (single member) or `failed (locked by ...)` in a workspace run, plus `another writer holds the lock: pid=<n> host=<h> cmd="<c>" started=<RFC3339>`. | Wait for the holder to finish. Use `lens unlock --force` only after confirming auto-recovery failed. |
| `make build` fails: `no C compiler found` | `lens` links tree-sitter through cgo. | Install a C compiler: `xcode-select --install` (macOS), `apt install build-essential` (Debian/Ubuntu), `apk add gcc musl-dev` (Alpine). |
| C# or Python files missing from the index | `lens census` counts them as excluded, or `index_status.languages` lacks the language. | Check `index.include_patterns` in the member's config lists `**/*.cs` and `**/*.py`, and that no global exclude covers them. See [Index Configuration](#index-configuration). |
| Missing TUI binary | TUI says `lens binary not found`. | Run `make build-lens`, set `PROJECTLENS_BINARY`, keep `lens` next to `lens-tui`, or add it to `PATH`. |
| Agent does not use ProjectLens | Agent sees no tools or greps first. | Confirm MCP server is running, agent config points at `/<ws>/<repo>/mcp` (`lens agent doctor`), and skills/hooks from `docs/AGENT_SETUP.md` are installed. |
| HTTP link step: model unavailable | `http links: ... (model unavailable: cannot connect)`, `model not found`, `no /v1/systemone route`, or `3 consecutive timeouts or connection failures` in the summary or on stderr; unresolved calls carry note `model_unavailable`. | Start the model service, pull the model, or point `http_links.decider.endpoint` (or `PROJECTLENS_HTTP_DECIDER_ENDPOINT`) at a host that has it, then `lens index-links`. `no /v1/systemone route` means the service is a stock Ollama: point the endpoint at an Ollama build that serves `/v1/systemone`. Rule matches and external links are written anyway; decisions already made are reused from the cache. |
| HTTP links say `no HTTP facts, re-index` | `<repo>: no HTTP facts, re-index` in `lens index-links` or an MCP answer, and the repo in `members_without_facts`. | The member has no stored facts: it was indexed before this feature, its facts step failed, its schema lacks the HTTP fact tables, or it is not ready to read (`lens status` says why). Run `lens migrate --workspace <ws>` if its schema is behind, then `make reindex REPO=<slug>`; the reindex runs the link step itself (`lens index-links` alone does not extract facts). Treat the member as unknown, not as having no callers. |
| Turn the model step off | You want no model contacted during indexing. | Set `http_links.decider.enabled: false`. Rules and external links still run; the rest is `unresolved` with note `model_off`. |
| `get_http_links` says the catalog has no HTTP link tables | Tool error naming `lens migrate --workspace <ws>`. | Run `lens migrate --workspace <ws>`, then `lens index-links`. |
| Model tables unknown | `model tables: unknown, re-index` in status, a repo in `model_tables_missing`, or a code run that fails with `the schema is not migrated`. | Run `make migrate REPO=<slug>`, then `make reindex REPO=<slug>`. See [Model Tables](#model-tables). |
| Go readers or writers of a SQL table are gone | `get_data_context` lists no `sql_scanner` lines after a code run. | Run `make index-datastore REPO=<slug>`; it must run after the code stage. See [Model Tables](#model-tables). |
| Edge trust NULLs in report | Edge Trust section shows non-zero `Unknown` column, or the NULL-count psql query above returns > 0. | Run `lens index-backfill-provenance`. If non-zero rows remain, a writer is not attaching trust fields — add it to the writer table in `docs/internals.md`. |
| Edge CHECK constraint violation | INSERT fails with `edges_confidence_class_check` or `edges_provenance_check`. | First check that the schema is migrated: after an upgrade, an unmigrated schema rejects new values (`make migrate REPO=<slug>`). On a migrated schema, a writer is emitting a value outside the documented vocabulary. Fix the writer or extend the CHECK in a new migration (and document the new producer). |

## Docs Review Checklist

After changing any of these, update the owning doc in the same PR:

| Changed surface | Owning doc |
|---|---|
| Make target or CLI subcommand/flag | `docs/operations.md` |
| Workspace registry key or lookup rule | `docs/operations.md` |
| `index` or `resolution` config key | `docs/operations.md` |
| MCP tool name, parameters, or behavior | `docs/operations.md` and `agent/skills/use-projectlens/SKILL.md` |
| TUI key, view, action, log, or binary behavior | `docs/operations.md` |
| Runtime component or data layer | `docs/architecture.md` |
| Index pipeline, schema, storage relationship, or query internals | `docs/internals.md` |
| Agent installation instructions | `docs/AGENT_SETUP.md` |
| Maintainer convention | `CLAUDE.md` |
