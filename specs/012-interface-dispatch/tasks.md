# Tasks: Interface and Abstract-Base Dispatch

**Input**: Design documents from `/specs/012-interface-dispatch/`

**Prerequisites**: plan.md, spec.md, research.md, data-model.md, contracts/, quickstart.md

**Tests**: Required (constitution IV). Each behaviour task writes its failing test first, in the
same task.

**Organization**: The stored facts and the pure dispatch logic block every story (Phase 2). US4 (HTTP
unchanged) comes first after that, because Phase 2 alone would break it. US3 (several
implementations) is a rule of the same logic, so its phase covers what the answers show.

## Format: `[ID] [P?] [Story] Description`

## Phase 1: Setup

- [ ] T001 Baseline on `main` in a separate git worktree, results kept in the session scratchpad: `bench/eval-http-oss` coverage and wrong matches; `get_symbol_context` times for 100 fixed Bitwarden symbols; `get_data_context` times on spec 004's generated workspace (SC-005, SC-006); index time and peak memory of Bitwarden and Airflow (research R11)

---

## Phase 2: Foundational (blocks every story)

- [X] T002 Migration `migrations/016_interface_dispatch.up.sql` and `.down.sql` with every table, column, CHECK and index of data-model.md: `dispatch_meta.id`, `dispatch_meta.version`, `dispatch_meta.token`, `type_bases.source_id`, `type_bases.language`, `type_bases.name`, `type_bases.base_ids`, `type_bases.targets`, `type_bases.guessed`, `dispatch_calls.source_type`, `dispatch_calls.source_id`, `dispatch_calls.language`, `dispatch_calls.name`, `dispatch_calls.line`, `dispatch_calls.type_ids`, `dispatch_calls.targets`, `dispatch_calls.types`, `dispatch_calls.name_candidates`, `symbols.explicit_interface` (each as defined in data-model.md)
- [X] T003 [P] `Symbol.ExplicitInterface` in internal/parser/parser.go, set from `explicit_interface_specifier` for methods, properties and events in internal/syntax/csharp/extractor.go, stored by internal/storage/symbols.go as data-model.md `symbols.explicit_interface`; name and SCIP id unchanged (research R8); tests in internal/syntax/csharp/extractor_test.go
- [X] T004 Base facts in internal/syntax/resolve/dispatch.go (`BaseFact`): every base reference with candidates above the cap included, targets by research R4 (imports, usings, global usings, enclosing namespaces), `guessed` by research R7; edges and `r.bases` unchanged; tests in internal/syntax/resolve/dispatch_test.go for in-project, `using`, same namespace in another project, Python import and re-export, project-wide guess, over the cap, and a base with no target
- [X] T005 Abstract calls in internal/syntax/resolve/{dispatch,bindings,resolve,stats}.go (research R3): interface, abstract class, inherited overloads, union receiver, `self`/`this`/unqualified template method, outside type, `outsideBase` without an edge, extension method kept; edges `inferred` per declared type with `narrowed_by = "declared"`; stats bucket `Dispatch`; update the spec 005 FR-008 tests that pin the name match, each with the reason in the test
- [X] T006 Keep today's candidates (research R5): `vi.record` and `linker.call` for outside types receive them, and `AbstractCall` carries them; test in internal/syntax/resolve/values_test.go that value sets of an interface-called method equal those of `main` for the existing fixtures
- [X] T007 Storage in internal/storage/dispatch.go: replace the facts in one transaction (COPY in chunks), read meta, types, bases, calls by names and by sources; re-exports without a data declaration (research R4); integration tests in internal/storage/dispatch_integration_test.go
- [X] T008 Index step in internal/indexer/dispatch.go: map SCIP ids to rows, skip and count shared or missing ids, run before the HTTP facts step, on the no-change path when `dispatch_meta.version` (data-model.md) is missing or old, and with empty facts when there is no source; `hopCalls` in internal/indexer/data.go skips `declared` edges; `ClearDataLinks` keeps re-exports; log key `dispatch`; integration tests in internal/indexer/dispatch_integration_test.go
- [X] T009 `internal/dispatch` hierarchy: types, resolved base links with certainty, re-exports followed, loose bases by simple name, `Protocol` detection; table tests in internal/dispatch/hierarchy_test.go
- [X] T010 `internal/dispatch` implementations: research R7 steps 1 to 5; table tests in internal/dispatch/implementations_test.go for every Edge Case of spec.md, plus an implementation inherited from a base that does not implement the interface, a chain across members, `IUserStore : IStore`, and a cyclic hierarchy

**Checkpoint**: facts are stored and the logic is proven without a database.

---

## Phase 3: User Story 4 - HTTP caller answers do not get worse (P1)

**Goal**: every HTTP caller listed on `main` is still listed.

**Independent Test**: the HTTP fixtures and the public benchmark give the counts of T001.

- [ ] T011 [US4] `CallSitesInto` in internal/storage/edges.go also returns `dispatch_calls.name_candidates` (data-model.md) with today's class; tests in internal/storage/dispatch_integration_test.go and a wrapper called only through its interface in internal/indexer/http_integration_test.go
- [ ] T012 [US4] Open the value sets of methods that a caller in another project reaches through an interface (research R6) in internal/syntax/resolve/params.go; tests in internal/syntax/resolve/values_test.go, the implementation inherited from a base included

---

## Phase 4: User Story 2 - Symbol context crosses the interface (P1)

**Goal**: callers and callees through an interface, same member for callers.

**Independent Test**: context of the implementation, the interface method and the caller in the
fixture.

- [ ] T013 [US2] Per-workspace hierarchy cache in internal/mcpserver/dispatch.go keyed by `dispatch_meta.token` (data-model.md), safe for concurrent requests, with the list of members that need a re-index (FR-019); tests in internal/mcpserver/dispatch_test.go
- [ ] T014 [US2] Two-level batched walk for callers and callees in internal/mcpserver/dispatch.go: stored edges, calls to an interface of another project of the member, dispatch, and the third-party name fallback; direct beats dispatched; other members' symbols are not expanded; integration tests for each acceptance scenario of US2 in internal/mcpserver/dispatch_integration_test.go
- [ ] T015 [US2] Payload and text of contracts/mcp-tools.md in internal/mcpserver/{types,handlers}.go with key-set tests

---

## Phase 5: User Story 1 - Data consumers behind an interface are listed (P1)

**Goal**: a consumer behind one implementation is a reader or writer.

**Independent Test**: the three layouts, in every indexing order.

- [ ] T016 [US1] Member-crossing walk replacing `Callers` in internal/datalink/hops.go (research R9): certain dispatch steps, uncertain ones as unresolved calls, budget and `Preferred` kept; unit tests in internal/datalink/hops_test.go
- [ ] T017 [US1] `Forward` follows certain dispatches and adds the implementations' own lines in internal/datalink/hops.go; `Link` pins an all-abstract declared row whose dispatch found an implementation in internal/datalink/link.go; unit tests
- [ ] T018 [US1] Wire both into `get_data_context`, `list_data_containers` and symbol context in internal/mcpserver/{datalinks,data,dispatch}.go with `through` and `reindex_needed`; integration tests for each acceptance scenario of US1, every indexing order, a two-interface chain, and all existing data-link tests (SC-007 exceptions listed in the test)

---

## Phase 6: User Story 3 - Several implementations are shown, never guessed (P2)

**Goal**: no guess is presented as a fact.

**Independent Test**: fixtures with two, above the cap, and one plus an uncertain base.

- [ ] T019 [US3] Integration tests for each acceptance scenario of US3 in symbol context and data answers in internal/mcpserver/dispatch_integration_test.go, `dispatch_over_cap` included; fix what they find

---

## Phase 7: Polish and validation

- [ ] T020 [P] Docs: docs/operations.md (payload keys, log key, CLI limit), docs/internals.md (resolution rules, typed receivers, storage tables, join), docs/architecture.md if a component changed, agent/skills/use-projectlens/SKILL.md, AGENTS.md if a rule changed
- [ ] T021 [P] docs/tasks.md: move the row to done, add a row per Out of Scope item
- [ ] T022 `make fmt`, `make build`, `make test`, `make vet`, vet with the `integration` and `smoke` tags, integration tests, `lens-mcp` built with `CGO_ENABLED=0`
- [ ] T023 Public validation (quickstart.md 3 to 5): re-index eShop and Bitwarden, SC-001, blind sample for SC-003, ten interfaces for SC-004, SC-005 and SC-006 against T001; fix what fails
- [ ] T024 Fresh code review of the whole branch, fix confirmed findings, re-run T022

## Dependencies

- T002 → T007 → T008. T003, T004 → T005 → T006 → T008. T009 → T010.
- Phase 3 needs T005 to T008. Phase 4 needs Phase 2. Phase 5 needs T013. Phase 6 needs Phases 4 and 5.
- Phase 7 is last; T020 and T021 may start after Phase 6.

## Parallel examples

- T003 with T004; T009 with T007 (different packages).
- T011 with T012; T020 with T021.

## Implementation strategy

MVP is Phases 2 to 4: symbol context works and HTTP is safe. Phase 5 adds the data answers; the branch
ships only with all of them, since narrowing edges without Phase 5 would drop data lines.
