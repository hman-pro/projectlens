---
description: "Task list for 004-cross-repo-data-consumers"
---

# Tasks: Cross-Repository Data Consumers

**Input**: design documents in `specs/004-cross-repo-data-consumers/`: [plan.md](plan.md),
[spec.md](spec.md), [research.md](research.md), [data-model.md](data-model.md),
[contracts/mcp-tools.md](contracts/mcp-tools.md) and [quickstart.md](quickstart.md).

**Tests**: required. Constitution IV (test-first): each behaviour task is preceded by a test that
fails first. Integration tests use `//go:build integration` and `internal/testdb`; the end-to-end
test uses `//go:build smoke`; the speed check `//go:build integration && perf`.

**Build stays green**: each phase ends with `make build test vet` passing; `lens-mcp` and
`lens-tui` still build with `CGO_ENABLED=0`.

**Generic names only**: fixtures, tests and docs use `shop-lib`, `orders-svc`, `billing-svc`,
`records-lib`, `users`, `invoices`, `groups`, `main`, `archive`. Never a real company, repository,
class, container or database name.

## Format: `[ID] [P?] [Story] Description`

---

## Phase 1: Setup

- [X] T001 Create `migrations/013_data_links.up.sql` and `.down.sql` per data-model.md
  § Migration 013 (`outbound_calls` with its CHECKs and indexes, `python_reexports` with its
  unique key, `symbols.data_excluded`); add an up/down round-trip case to
  `internal/storage/db_migrate_integration_test.go` (test first).
- [X] T002 [P] Extend the fixture `testdata/data-workspace` per research R11, with `expect:`
  lines (`via=… calls=… hops=… repo=…`, `expect: unresolved <n>`): shop-lib helpers not declared
  as access methods (`MainDb.find_user` chain exists; add a module-level `find_user_by_email`
  helper), `shop_lib/__init__.py` re-exporting `MainDb` and a nested package re-export
  (`shop_lib/api/__init__.py` with `from ..db import *`); a new C# member `records-lib/`
  (`Records.csproj`; its own declared access class `Records.Data.RecordsDb`, database `main`,
  with a read and a write method; namespace `Records.Users`, class `UserStore` with helpers over
  `RecordsDb`, overloads
  `FindUser(string)`/`FindUser(int)` reaching the same container, and an overload pair reaching
  different containers); consumers in `orders-svc/src/orders_svc/` (`consumers.py`: one call per
  way in 1–5, the two-hop and route-handler chains, a two-candidate untyped call, a call into
  the vendored copy, a call into `json`) and `billing-svc/Users/` (`StoreConsumer.cs`: ways 1, 2,
  3, 5, `using static`, `global using` in `GlobalUsings.cs`, overload cases). Update
  `testdata/data-workspace/index.yaml` (declare `Records.Data.RecordsDb`) and
  the workspace registry the tests build (members list) to include `records-lib`.

---

## Phase 2: Foundational (blocks all stories)

- [X] T003 [P] Test-first: `internal/syntax/resolve/outbound_test.go` — table tests over small
  in-memory `syntax.FileResult`s for each R2 rule (qualified import binding, `boundPaths`
  alias, C# `Type.Method` with several usings, fully qualified call, constructor local in
  function and file scope, C# `new T()` and target-typed `T x = new()`, member mode with
  `local_candidates`, builtin types skipped, in-project calls never outbound) and R3 re-exports
  (`from .x import Y`, wildcard, alias, in `__init__.py` and in plain modules, research R3). Assert `ResolveLinks` returns the
  same edges as `Resolve` on the existing resolver test corpus.
- [X] T004 Implement `ResolveLinks` in `internal/syntax/resolve/resolve.go` and the rules in
  `internal/syntax/resolve/outbound.go` per data-model.md § In-memory facts (`Outbound.Targets`,
  `Outbound.Mode`, `Outbound.LocalCandidates`, `Reexport`); add the first call line to each
  `calls` edge (`Edge.Line`). Edges must stay identical to `Resolve`'s apart from `Line`.
- [X] T005 [P] Test-first then implement `Excluded(files, decl)` in
  `internal/dataaccess/excluded.go` (+ `excluded_test.go`): the SCIP ids of definitions spec 003's
  exclude (paths, modules, classes) or a catalog file removes, reusing `recogniser.skip` logic.
- [X] T006 Test-first (`internal/storage/datalinks_integration_test.go`) then implement
  `internal/storage/datalinks.go`: `ReplaceDataLinks(ctx, outbound, reexports, excludedSymbolIDs)`
  (one transaction, `COPY`, clears and resets `data_excluded`), `ClearDataLinks`,
  `OutboundCallsByNames(ctx, lang, names)`, `PythonReexports(ctx)`,
  `DefinitionsByNames(ctx, lang, names)` (package, receiver, name, id, scip, kind, file path,
  `data_excluded`), `DefinedPackages(ctx, lang)`, `CallersOf(ctx, symbolIDs)` and
  `CalleesOf(ctx, symbolIDs)` over inferred syntax `calls` edges with their `line` property, and
  add `Package`/`Language` of the source symbol to `DataAccessLine` reads. Fields per
  data-model.md § Migration 013 (`outbound_calls.*`, `python_reexports.*`,
  `symbols.data_excluded`).
- [x] T007 Store the `line` property on syntax `calls` edges in `internal/indexer/indexer.go`
  (properties map next to `candidates`/`narrowed_by`), with a test in the existing indexer
  integration test.
- [x] T008 Wire the data step in `internal/indexer/data.go` (+ `indexer.go` call site): use
  `ResolveLinks`, map `Outbound.SourceScip` to symbol rows (skip shared SCIP ids, file rows for
  module-level calls), call `ReplaceDataLinks`, clear links when there is no declaration (R9),
  and add `outbound_calls`/`reexports` to `metrics.data`. Integration test in
  `internal/indexer/data_integration_test.go`: indexing the fixture's `orders-svc` stores the
  expected outbound rows; no declaration stores none.

---

## Phase 3: User Story 1 — Which services depend on this container through a library? (P1) 🎯 MVP

**Goal**: `get_data_context` lists consumers in other projects, `inferred`, with `via`,
`via_scip`, `calls`, `via_repo`, `hops`, and unresolved calls apart.

**Independent test**: index the fixture workspace; every `expect:` line with `repo=` appears
exactly once in the container answers, every `expect: unresolved` line under
`unresolved_calls`, nothing else.

- [X] T025 [US1] Test-first then implement in `internal/dataaccess/` (`names.go` and its
  tests): resolve catalog and access-class names through in-project Python re-export chains
  (research R3 § In-project too), so a helper that imports a declared catalog from a sibling
  module that only imported it records its accesses. Add the case to the fixture
  (`shop-lib/src/shop_lib/reports_db.py` importing `Containers` via `shop_lib.db`, with
  `expect:` lines) and keep every existing expectation.
- [X] T009 [P] [US1] Test-first: `internal/datalink/link_test.go` — pure tests of the join on
  hand-built inputs: one-candidate link; two members define one name → unresolved; excluded
  definition ignored (vendored copy); overload group same/different sets (FR-005); re-export
  chain, wildcard with `__all__`, cycle, depth cap (FR-004); `local_candidates` > 0 → unresolved;
  member-mode zero match not counted; qualified zero match counted for the overview only;
  ambiguous helper and reference never pass (FR-008); hop arithmetic and budget (FR-010);
  `via`/`calls` naming (R6).
- [X] T010 [US1] Implement `internal/datalink/` (`helpers.go`, `link.go`, `reexport.go`,
  `hops.go`, `unresolved.go`) per data-model.md § The join (`Helper`, `Linked`,
  `UnresolvedCall`) and research R5–R7. No import of extractor packages.
- [X] T011 [US1] Test-first: `internal/datalink/merge_test.go` — merging linked lines with stored
  lines per (repo, source, direction) by spec 003's `dataaccess.Preferred` (FR-011); then
  implement `merge.go`.
- [X] T012 [US1] Add the contract fields to `internal/mcpserver/types.go`
  (`DataLine.ViaScip`, `.Calls`, `.ViaRepo`; `DataContextPayload.UnresolvedCalls`,
  `.UnresolvedCallCount`; `UnresolvedCall`) per contracts/mcp-tools.md, with a JSON shape test in
  `types_test.go`; fill `via_scip` on spec 003 inferred lines in `dataLine`.
- [X] T013 [US1] Test-first: extend `internal/mcpserver/data_integration_test.go` with the fixture
  workspace's cross-repository expectations (parse `expect:` lines with `repo=`), the 200-line
  cap and truncation over linked lines (FR-016), and spec 003 answers unchanged for lines with
  no link (FR-019, SC-006).
- [X] T014 [US1] Implement the `get_data_context` join in `internal/mcpserver/workspace.go` and
  `data.go`: after the existing fan-out, collect helpers, fan out `OutboundCallsByNames`,
  `PythonReexports`, `DefinitionsByNames`, `DefinedPackages`, run `datalink`, fan out
  `CallersOf` to consumer members for the hop walk, merge into `repoAccess`, fill
  `unresolved_calls`; render the text per contracts (§ Text output) in `renderDataContext`.
- [X] T015 [US1] Integration tests `TestDataLinks_ReindexLibraryOnly` (SC-002) and
  `TestDataLinks_IndexOrder` (SC-003) in `internal/mcpserver/data_integration_test.go`, using a
  temp copy of the fixture.

---

## Phase 4: User Story 2 — What data does this service touch? (P2)

**Goal**: `get_symbol_context` lists containers a consumer symbol reaches through library
helpers.

**Independent test**: a fixture consumer function calling one reading and one writing helper
shows both containers, inferred, each naming its helper; a container it also names directly
keeps the direct hit.

- [x] T016 [US2] Test-first: extend `internal/mcpserver/data_symbol_test.go` (unit) and the
  workspace integration test with the story's scenarios; add `DataAccessHit.Hops`, `.ViaScip`,
  `.Calls`, `.ViaRepo` to `types.go`.
- [x] T017 [US2] Implement the forward walk (R8) in `internal/mcpserver/handlers.go` /
  `workspace.go`: `CalleesOf` up to 2 levels from the symbol, outbound calls of those symbols,
  link via `datalink`, merge hits in `buildDataAccessHits` (direct hit wins), text in
  `dataAccessText`.

---

## Phase 5: User Story 3 — The workspace overview includes library consumers (P3)

**Goal**: `list_data_containers` counts linked consumers and reports `unresolved_call_count`.

**Independent test**: a container reached only through library helpers counts the fixture's
service consumers and lists their repositories; `unresolved_call_count` equals the fixture's
expected total.

- [X] T018 [US3] Test-first: extend the `list_data_containers` integration test; add
  `DataListPayload.UnresolvedCallCount`.
- [X] T019 [US3] Implement in `internal/mcpserver/workspace.go` / `data.go` (`buildDataList`):
  run the join for every helper in scope, fold linked lines through `repoAccess` so counts match
  `get_data_context`, and render the count in `renderDataList`.

### Acceptance fixes (found by a real-workspace run)

- [X] T026 [US1] Test-first then fix in `internal/syntax/resolve/outbound.go` and
  `internal/datalink/link.go`, with fixture cases in `testdata/data-workspace/`:
  (a) `from <own package> import v; v.m()` where `<own package>.v` is not a module records a
  member-mode call over the bound module (counting the project's same-named methods per FR-003),
  not a qualified call into a nonexistent submodule; (b) `local_candidates` is recorded and
  counted for member-mode calls only, never for qualified calls; (c) way 5 (research R2) accepts
  only receivers that are a name imported from another project, a module-level name, or a
  `self.x` / `this.x` attribute — parameters and function-local untyped names are neither linked
  nor counted as unresolved (spec 005 types them). Update spec.md (FR-003 / way 5 wording),
  research.md R2 and the fixture's expect lines and report totals.
  (d) A repo-limited `get_data_context` finds a container that the scope reaches only through
  linked lines (helper outside the scope), so it agrees with `list_data_containers` (FR-014);
  spec 003's not_found stays when the scope has neither stored nor linked lines.
  (e) A call that matches no definition counts toward `unresolved_call_count` only when its target
  type or module itself is defined in the workspace, not merely its namespace (R7 wording); the
  kind/database filter applies to these calls as it does to calls with several matching helpers.

- [X] T027 [US1] Test-first then fix in `internal/syntax/resolve/outbound.go` (and the extractors
  if a binding is not recorded): a receiver bound to more than one type, through a conditional
  constructor (`x = A() if c else B()`), a union annotation (`x: A | B`), or reassignment to
  another type, gets one candidate per type. When more than one definition group matches, the
  call is unresolved with candidates = the group count, never linked to one (FR-002). Fixture
  cases in `testdata/data-workspace/` with expect lines; update the report totals.

- [X] T028 [US1] Test-first then fix `internal/dataaccess/names.go` (`pyReexports.rewrite`/`expand`):
  wildcard re-exports must not grow names exponentially (a wildcard rewrites only a name the
  target module binds, matching `internal/datalink/reexport.go`'s (module, rest) semantics); a
  unit test with ≥ 10 wildcard re-exports finishes in milliseconds, and the T021 perf test passes
  SC-004.

---

## Phase 6: End to end, speed, docs and polish

- [x] T020 Add the cross-repository scenario to `internal/smoketest/` (register `records-lib`,
  index all, assert one linked line per language with `via_repo` and `hops`) and run
  `make smoke`.
- [x] T021 [P] Speed check per research R10: `internal/indexer/datalinks_perf_integration_test.go`
  (`//go:build integration && perf`) generating 5 × 500 functions, asserting ≤10% index-time
  growth (outbound step on vs off, the proxy for "before this feature") and `get_data_context` < 1 s (SC-004, SC-005);
  also time `list_data_containers` on the same set and assert < 1 s (it reads every qualified call).
- [x] T022 [P] Docs: `docs/operations.md` (§ data containers: linked consumers, new payload
  fields, `unresolved_calls`, metrics), `docs/internals.md` (tables `outbound_calls`,
  `python_reexports`, `symbols.data_excluded`; the link step; `calls` edge `line`),
  `docs/architecture.md` only if the component list changes (`internal/datalink`),
  `agent/skills/use-projectlens/SKILL.md` (how to read `via_repo`/`calls`/`unresolved_calls`).
- [x] T023 [P] `docs/tasks.md`: move spec 004 to Recently Done with evidence; keep the 005/006
  and second-library rows.
- [ ] T024 Run `make fmt vet test test-int smoke`, `CGO_ENABLED=0 go build ./cmd/lens-mcp
  ./cmd/lens-tui`, and the quickstart scenarios; fix anything red.

---

## Dependencies

- T001 → T006 → T008; T003 → T004 → T008; T005 → T008; T007 → T008.
- T002 is needed by T008's integration test and every story test.
- US1 (T009–T015) needs Phase 2. US2 and US3 need T010 (datalink) and T014's fan-out helpers;
  they are independent of each other.
- Phase 6 after the stories.

## Parallel examples

- Phase 2: T003, T005 and T006's test can be written together (different packages).
- US1: T009 and T012 in parallel; T011 after T010.
- Phase 6: T021, T022 and T023 in parallel.

## Implementation strategy

MVP is US1: after T015 the container answer shows library consumers, which is the gap the spec
closes. US2 and US3 reuse the same join. Commit after each task with a one-line message.
