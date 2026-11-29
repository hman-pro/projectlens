---
description: "Task list for 002-workspaces"
---

# Tasks: Workspaces

**Input**: design documents in `specs/002-workspaces/`: [plan.md](plan.md), [spec.md](spec.md),
[research.md](research.md), [data-model.md](data-model.md), [contracts/](contracts/) and
[quickstart.md](quickstart.md).

**Tests**: required. Constitution IV (test-first) means each behavior task is preceded by a test
that fails first. Integration tests use `//go:build integration`; the end-to-end test uses
`//go:build smoke`.

**Build stays green**: the old `internal/projects` registry and runtime stay in place until every
consumer has moved (T048). Each phase ends with `make build test vet` passing.

## Format: `[ID] [P?] [Story] Description`

---

## Phase 1: Setup

- [X] T001 Create `migrations/catalog/c001_catalog.up.sql` and `.down.sql` with the `repos`,
  `workspace_runs` and `knowledge_member_anchors` tables. Columns, CHECKs and the index follow
  data-model.md (`repos.status`, `workspace_runs.status`, `workspace_runs.members`,
  `knowledge_member_anchors.anchor_type`, `knowledge_member_anchors` PK and index).
- [X] T002 [P] Add `configs/workspaces.example.yaml`: the one-repository `projectlens` demo
  workspace (FR-029), with `path: ..` and `config_path: index.yaml`, per
  contracts/registry.md.

---

## Phase 2: Foundational (blocks all stories)

- [X] T003 [P] Write failing unit tests in `internal/workspace/registry_test.go` with fixtures in
  `internal/workspace/testdata/`. Cover:
  - parsing, and relative paths resolving against the registry directory (R1);
  - default workspace selection;
  - the old `projects:` format rejected with the conversion message (R15);
  - every validation row in contracts/registry.md: data-model.md `Workspace.Slug`
    (ValidateSlug, no `__`), `RepoDecl.Slug` (default, unique, not `mcp`), `RepoDecl.Path`
    (must hold `.git`), `RepoDecl.ConfigPath` (embedding model and dimensions must match, FR-005),
    `Registry.DatabaseURL` required, `Registry.DefaultWorkspace` must exist, a path in two
    workspaces (FR-004), and duplicate or over-63-byte schemas.
- [X] T004 [P] Write failing unit tests in `internal/workspace/discover_test.go`. Use temp trees
  with `.git` dirs and files and nested repos (FR-002), cover data-model.md
  `Workspace.Discover.MaxDepth` (default 3, range 1–10), include/exclude globs, hidden,
  `node_modules` and `vendor` skipping, not following symlinks, and explicit entries overriding
  discovered ones (R3).
- [X] T005 [P] Write failing unit tests in `internal/workspace/schema_test.go`. Cover:
  - `CatalogSchema` (`ws_<w>`) and `MemberSchema` (`ws_<w>__<r>`), with `-` mapped to `_`;
  - the explicit `storage_schema` override;
  - `projects.ValidateStorageSchema` and the 63-byte limit (R2).
- [X] T006 Implement `internal/workspace/schema.go`, `registry.go` (`LoadRegistry`, `FindRegistry`
  lookup order per R1, `Validate`, `Workspace(slug)`, `Members()` after discovery) and
  `discover.go`, so that T003–T005 pass.
- [X] T007 [P] Add `storage.PoolOptions{MaxConns, MaxConnIdleTime}` to `storage.ConnectScoped` in
  `internal/storage/db.go`. An explicit `pool_max_conns` in the URL takes precedence. Update the
  existing callers to pass zero options (today's behavior). Add a unit test in
  `internal/storage/db_test.go` for how the options apply.
- [X] T008 Write a failing integration test in `internal/storage/catalog_integration_test.go`.
  It migrates a catalog (the repo chain plus `migrations/catalog`) and covers repo
  upsert/mark-missing/reactivate/delete, workspace run start/finish/latest, and member-anchor
  insert, lookup by (repo, type, ref) and delete-by-repo.
- [X] T009 Implement `internal/storage/catalog.go` (repos, workspace runs, member anchors) and
  `(*storage.DB).MigrateCatalog(ctx, migrationsDir, schema)`, which runs the repo chain and then
  `catalog/` in the schema, so that T008 passes.
- [ ] T010 Write a failing integration test in `internal/workspace/runtime_integration_test.go`
  for `Open(ctx, reg, ws)`. It opens the catalog pool (MaxConns 4) and one pool per catalog member
  (MaxConns 2, idle 60s, R5). A member whose schema is missing gets `DB == nil` and a `NotReady`
  reason. `Close` releases every pool.
- [ ] T011 Implement `internal/workspace/runtime.go` (`Runtime`, `MemberRuntime`, `Open`,
  `OpenMember`, member config loading with workspace defaults) so that T010 passes.
- [ ] T012 Write a failing integration test in `internal/workspace/sync_integration_test.go`.
  Cover added, missing (directory gone or no longer declared, per clarification 3), reactivated
  and unchanged members, migration of new member schemas, and that data is never deleted (FR-006).
- [ ] T013 Implement `internal/workspace/sync.go` (`Sync(ctx, root *storage.DB, reg, ws,
  migrationsDir) (SyncReport, error)`) and `Migrate`, which migrates the catalog plus every active
  member, so that T012 passes.

**Checkpoint**: the workspace registry, catalog and runtime exist. No binary uses them yet.

---

## Phase 3: User Story 1: declare and index a workspace (P1) 🎯 MVP

**Goal**: one command indexes every member; one member can be indexed alone; failures are
isolated.

**Independent Test**: run the three-repository fixture through `lens index-all`; each member is
indexed in its own schema, and the summary reports each one.

- [ ] T014 [P] [US1] Write failing tests in `cmd/lens/scope_test.go`. Cover:
  - workspace selection (`--workspace`, then the default, then the only workspace, else an error
    listing workspaces);
  - member selection for read commands (`--repo`, then the member containing the current
    directory, then the only member, else an error listing members) (R14);
  - unknown `--repo` gives an error listing members;
  - `--project`, `--projects` and `--config` are unknown flags.
- [ ] T015 [US1] Implement `cmd/lens/scope.go`. Add root flags `--registry`, `--workspace`,
  `--repo` and `--db` in `cmd/lens/main.go`. Provide `openWorkspace` and `openMember` (which
  returns a single-member `CmdStorage` with the same accessors as today). Remove
  `cmd/lens/projectctx.go` and its tests, and the legacy `loadCmdConfig` and public paths, so that
  T014 passes.
- [ ] T016 [P] [US1] Write a failing test in `cmd/lens/runner_test.go` for `runMembers` (stubbed
  members). It runs in slug order and continues past a failure. It prints `<repo>:
  succeeded|failed (<reason>)|skipped (<reason>)` lines and `workspace run <id>: …`. It returns an
  exit-1 error when any member failed. A busy lock gives `failed (locked by …)`. Outcomes follow
  data-model.md `workspace_runs.members`.
- [ ] T017 [US1] Implement `runMembers` in `cmd/lens/runner.go`. It records a `workspace_runs` row
  only for workspace-wide runs (R12), takes the per-member write lock inside the loop, and makes
  `cmd/lens/lock.go` wrappers member-aware (with `--repo`: today's behavior, exit 75 when busy).
  T016 passes.
- [ ] T018 [US1] Rewire `migrate`, `bootstrap`, `reindex`, `index-all`, `index-history`,
  `index-datastore`, `index-embed`, `index-summarize` and `index-backfill-provenance`
  in `cmd/lens/main.go` to `--repo` (one member) or `runMembers` (all members, after an implicit
  sync, R4). `census` iterates members without a run record. `migrate` uses `workspace.Migrate`. `findMigrationsDir` adds the baked-checkout
  fallback.
- [ ] T019 [US1] Rewire the single-member read commands (`inspect-symbol`, `inspect-package`,
  `report`, `export graph`, `knowledge *`, `unlock`) in `cmd/lens/{main,report,export,knowledge,lock}.go`
  to `openMember`. Update `cmd/lens/cli_mutex_test.go` (replace the mutex test with flag-removal
  tests) and `report_test.go`/`export_test.go` as needed.
- [ ] T020 [P] [US1] Write failing tests in `cmd/lens/workspace_cmd_test.go` for `workspace init`
  (creates the registry with `database_url`; appends to an existing file while keeping the other
  entries; rejects a duplicate slug) and `workspace list --json` keys per contracts/cli.md.
- [ ] T021 [US1] Implement `cmd/lens/workspace_cmd.go` (`init`, `sync`, `list`; `prune` follows in
  US5). Remove `cmd/lens/projects_cmd.go`. Register the command in `main.go`.
- [ ] T022 [US1] Write an integration test in `cmd/lens/workspace_index_integration_test.go`. It
  builds a three-repository temp root, runs `lens migrate` and `lens index-datastore` (no Ollama
  needed) across the workspace, and asserts separate schemas plus a recorded workspace run. It
  then re-indexes one member and asserts the other members' `index_runs` are unchanged (FR-010,
  SC-002). A broken member (a corrupt `.git`) fails alone (FR-011).
- [ ] T023 [US1] Update the `Makefile` indexer targets to `WORKSPACE=`/`REPO=` (`--workspace
  $(WORKSPACE) $(if $(REPO),--repo $(REPO))`), and the `migrate` and `status` targets, per
  contracts/cli.md § Makefile.

**Checkpoint**: `lens` is workspace-native; US1 is testable on its own.

---

## Phase 4: User Story 2: query from a home repository (P1)

**Goal**: an agent at `/{ws}/{repo}/mcp` gets the home scope by default, `repo` for one member,
`"*"` for all.

**Independent Test**: on the indexed fixture, `find_symbol Greeter` with the default scope, with
`repo: beta` and with `repo: "*"` returns correctly labelled hits.

- [ ] T024 [P] [US2] Write failing key-set tests in `internal/mcpserver/types_test.go` for the new
  shapes in contracts/mcp-tools.md: `SymbolHit.repo`, `ScopeReport`, `FindSymbolPayload`,
  `SearchCodePayload`, `PackageSummaryListPayload`, `AmbiguousMemberPayload`, and `repo` on
  `SymbolContextPayload`, `ChangeHistoryPayload`, `CouplingPayload` and `TableContextPayload`.
- [ ] T025 [P] [US2] Write failing unit tests in `internal/mcpserver/fanout_test.go`. Cover the
  bounded concurrency (8); skip reasons `missing|not_indexed|not_ready|error: …` (FR-020); scored
  merge with ties going home first, then slug; unscored ordering; the cap, counts and truncated
  flag (R8).
- [ ] T026 [P] [US2] Write failing unit tests in `internal/mcpserver/memo_embedder_test.go`: one
  inner call for repeated text, and eviction at 256 (R10).
- [ ] T027 [P] [US2] Write failing unit tests in `internal/mcpserver/workspace_test.go` for `repo`
  resolution:
  - omitted with a home gives home; omitted without a home gives all; a slug gives that member;
    `"*"` gives all;
  - an unknown slug gives an error listing members (FR-019);
  - a slug in the catalog but not served gives "restart lens-mcp" (FR-021).
- [ ] T028 [US2] Split `internal/mcpserver` (R6):
  - `member.go`: the per-member state from today's `Server`.
  - `handlers.go`: refactor each tool into `func (m *member) <tool>(ctx, args) (Payload, string,
    error)` that sets `repo`.
  - `workspace.go`: `Workspace`, `NewWorkspace`, `Handler(home)` and `MCPServer(home)` for tests.
  - `fanout.go` and `memo_embedder.go`.
  - `server.go`: hooks, with logging scoped to workspace/repo.
  - `toolnames.go`.

  T025–T027 pass. Keep the per-member results identical to today (the existing
  `handlers_integration_test.go` and `multilang_integration_test.go`, ported to a one-member
  `Workspace`).
- [ ] T029 [US2] Add the `repo` argument to every tool in `internal/mcpserver/tools.go`. Rename
  `search_go_context` to `search_code` (`SearchCodePayload`). Make `find_symbol`, `search_code`
  and `get_package_summary` fan-out tools. Make `get_symbol_context`, `get_change_history`,
  `get_coupling` and `get_table_context` single-member tools with the R9 probe and
  `AmbiguousMemberPayload`. T024 passes.
- [ ] T030 [US2] Write a failing integration test in
  `internal/mcpserver/workspace_integration_test.go`. Set up three member schemas plus a catalog,
  seeded through the storage API with the same symbol name in each and a call graph in `beta`.
  Assert acceptance scenarios 1–6 of US2, plus R9: no home with a symbol in only one member
  answers; a symbol in several members returns candidates. Then make it pass.
- [ ] T031 [US2] Rewrite `cmd/lens-mcp/main.go`:
  - `workspace.FindRegistry`/`LoadRegistry` (an old format or a missing file is an error with
    guidance, and there is no legacy mode);
  - for each workspace, `workspace.Open`, then build `mcpserver.Workspace` (one embedder plus a
    memo per workspace) and mount `/{ws}/{repo}/mcp` for each catalog member and `/{ws}/mcp`;
  - a catalog failure mounts `NotReadyHandler` with the hint `lens migrate --workspace <ws>`
    (`internal/mcpserver/not_ready.go`);
  - the version constant `0.1.0-alpha` in `internal/mcpserver/version.go` (R20).

**Checkpoint**: an agent can query across the workspace. US1 + US2 make up the MVP.

---

## Phase 5: User Story 3: freshness per member (P2)

- [ ] T032 [P] [US3] Write failing unit tests in `internal/mcpserver/status_test.go` for
  `memberStatus`. Cover the data-model.md `MemberStatus.state` values
  (`ready|missing|not_indexed|not_ready`), stale = indexed commit ≠ HEAD or dirty (R13), stale
  omitted unless ready, and `last_run` showing a failed run's error.
- [ ] T033 [US3] Implement the `index_status` fan-out payload `{workspace, home, members[],
  workspace_run, providers, scope}` in `internal/mcpserver/handlers.go` and `types.go`, listing
  missing and not-indexed members (FR-022, FR-022a). T032 passes. Add a key-set test.
- [ ] T034 [US3] Implement `lens status` (all members, or `--repo`) with `--json` per
  contracts/cli.md in `cmd/lens/main.go`, reusing a shared status builder in
  `internal/workspace/status.go`, which `mcpserver` also uses. Add a key-set test in
  `cmd/lens/status_test.go`.

---

## Phase 6: User Story 4: workspace knowledge (P2)

- [ ] T035 [P] [US4] Write a failing integration test in
  `internal/mcpserver/knowledge_workspace_integration_test.go` for acceptance scenarios 1–4 of
  US4:
  - a workspace entry is found from homes A and B;
  - an entry saved for A is not found by B's default scope, and is found with `repo: A`;
  - saving for B from home A with `repo: B` stores it in B;
  - anchors spanning repos with `scope: repo` are rejected;
  - workspace anchors are stored in `knowledge_member_anchors` (data-model.md
    `knowledge_member_anchors.anchor_type`, `.ref`, `.raw_ref`) and are searchable by anchor.
- [ ] T036 [US4] Implement `scope` and `repo` on `save_knowledge` and `anchors[].repo`
  (`internal/mcpserver/knowledge_tools.go`, `knowledge_handlers.go`). Implement scoped
  `search_knowledge`: home or named member + catalog, or all, merged by score, with
  `knowledge_scope` and `repo` on each hit. T035 passes. Add key-set tests.
- [ ] T037 [US4] Add `--scope workspace` to `lens knowledge list/show/delete/search` in
  `cmd/lens/knowledge.go`, targeting the catalog DB.

---

## Phase 7: User Story 5: keep membership up to date (P3)

- [ ] T038 [P] [US5] Write a failing integration test in
  `internal/workspace/prune_integration_test.go`. Prune drops a missing member's schema, its
  `repos` row and its member anchors; prune refuses an active member; the schema name is
  re-validated before the DROP (constitution V).
- [ ] T039 [US5] Implement `workspace.Prune` and `lens workspace prune <repo>`
  (`internal/workspace/sync.go`, `cmd/lens/workspace_cmd.go`). Make `lens workspace sync --json`
  print added, missing, reactivated and unchanged members.

---

## Phase 8: User Story 6: agent setup and the breaking change (P3)

- [ ] T040 [P] [US6] Write failing tests in `internal/agentsetup/resolve_test.go`:
  - the registry is found at `configs/workspaces.yaml` (current directory, then baked checkout);
  - the git root matching a member gives `http://localhost:<port>/<ws>/<repo>/mcp`;
  - a repo in no workspace gives an error with guidance (FR-026);
  - explicit `--workspace`/`--repo` gives the URL and target;
  - an old `projects.yaml` gives the conversion error.
- [ ] T041 [US6] Implement the workspace-based resolution in `internal/agentsetup/resolve.go` and
  `cmd/lens/agent.go` (`--workspace`/`--repo` replace `--project`/`--projects`). Update
  `cmd/lens/agent_test.go` fixtures to `workspaces.yaml`.
- [ ] T042 [US6] Make `lens-tui` workspace-aware:
  - `cmd/lens-tui/main.go`: the `WORKSPACE`/`REPO` env, then the member containing the current
    directory, then the first member (R21);
  - `internal/tui/jobs/spec.go` and `build.go`: `Workspace`, `Repo` and `RegistryPath` replace
    `ProjectSlug`/`ProjectsPath`, and child flags are `--registry --workspace --repo`;
  - the header shows `ws/repo`;
  - update `build_test.go` and `spec_test.go`.

---

## Phase 9: Polish and cross-cutting

- [ ] T043 Remove the Docker app layer (R17): delete `docker/Dockerfile` and `.dockerignore`;
  trim `docker/docker-compose.yml` to postgres; delete the Make targets `docker-build`,
  `docker-rebuild` and `docker-index`; make `docker-up` postgres only. Keep the CI cgo guard step.
- [ ] T044 Rewrite `internal/smoketest`. Build three runtime repos (`alpha`, `beta`, `gamma`) under
  one root, with the `Greeter` symbol in each, Go/C#/Python content reused from today's fixture,
  and a history in `beta`. Write `workspaces.yaml`. Then cover:
  - `lens migrate` and `lens index-all`;
  - MCP at `/smoke/alpha/mcp` and `/smoke/mcp`, covering SC-001–SC-006 (status for all three,
    scope default/named/`*`, non-home context/history/coupling, workspace knowledge);
  - add `delta` and remove `gamma`, then sync, missing and prune;
  - the SC-007 one-member workspace keeping today's assertions (the tool list now has
    `search_code`).

  Update `helpers_test.go` (`writeRegistry`, `startMCP` with `PROJECTLENS_REGISTRY`).
- [ ] T045 Add the SC-008 performance test `internal/mcpserver/workspace_perf_integration_test.go`,
  gated by `PROJECTLENS_PERF=1` (R19): 20 schemas × 500 files, timing `find_symbol` and
  `search_code` with `repo: "*"`. Run it locally and record the numbers for the PR.
- [ ] T046 Docs (constitution VI/VIII):
  - `README.md` quick start;
  - `docs/architecture.md`: a workspace layer replaces Multi-Project Storage Layout;
  - `docs/internals.md`: catalog tables, schema naming, fan-out;
  - `docs/operations.md`: the workspaces section with registry, CLI, Make, MCP endpoints, the
    `repo` argument, `search_code` and Docker postgres-only;
  - `docs/AGENT_SETUP.md`: the URL shape;
  - `agent/skills/use-projectlens/SKILL.md`: when to widen `repo`, `search_code`;
  - `agent/skills/capture-knowledge/SKILL.md`: `scope`;
  - `agent/claude/*` and `agent/codex/*` snippets;
  - `CLAUDE.md`: Design Decisions (workspace/catalog, the cgo guard via CI, not the Dockerfile),
    the source-of-truth row for the registry, and "tools.go + knowledge_tools.go";
  - `docs/tasks.md` rows;
  - `.env.example`.
- [ ] T047 Port the remaining integration tests that used `projects.Registry`/`Resolve`
  (`internal/projects/runtime_integration_test.go`,
  `internal/mcpserver/multi_project_integration_test.go`) to `internal/workspace` equivalents, or
  delete them where `workspace_integration_test.go` supersedes them.
- [ ] T048 Delete `internal/projects/registry.go`, `runtime.go`, their tests,
  `internal/projects/testdata/` and `configs/projects.example.yaml`. Keep `identifier.go`.
  `grep -rn "projects\.\(LoadRegistry\|Resolve\|Registry\)"` must return nothing.
- [ ] T049 SC-007 parity: index ProjectLens with a `main` build (single project) and with this branch (the one-member demo workspace) against fresh schemas, and compare the files, symbols, chunks and edges counts from `lens report --format json`; they must be equal. Then run the full gate: `make build test vet`, `go vet -tags integration ./...`,
  `go vet -tags smoke ./...`, `make test-int`, `make smoke`, and `CGO_ENABLED=0 go build
  ./cmd/lens-mcp ./cmd/lens-tui`. Walk through quickstart.md §2–§4 by hand.

---

## Dependencies & Execution Order

- **Phase 1 → Phase 2** blocks everything. T006 needs T003–T005. T009 needs T001 and T008. T011
  needs T007, T009 and T010. T013 needs T011 and T012.
- **US1 (T014–T023)** needs Phase 2. Test-first: write T022 before T018 and T021; it fails until both land.
- **US2 (T024–T031)** needs Phase 2. T031 also needs T018, for `lens migrate` in manual testing.
  US2 can run in parallel with US1 except T031.
- **US3** needs T028 and T015. **US4** needs T028 and T009. **US5** needs T013 and T021. **US6**
  needs T006 and T015.
- **Polish:** T044 needs all stories. T047 and T048 need T031, T041 and T042. T049 comes last.

## Parallel Opportunities

- T003, T004 and T005, then T007, run alongside T006.
- T014, T016 and T020; T024, T025, T026 and T027; T032, T035, T038 and T040 are independent test
  files.
- Within US2, T028 is a single sequential refactor of one package.

## Implementation Strategy

MVP = Phase 1, Phase 2, US1 and US2. Then US3, US4, US5 and US6, then Polish. This feature ships
as one PR (a deliberate breaking release), so the phases are checkpoints, not separate releases.
