# Tasks: SQL Tables Through Generic Base Classes

**Input**: Design documents from `/specs/015-efcore-generic-bases/`

**Prerequisites**: plan.md, spec.md, research.md, data-model.md, contracts/, quickstart.md

**Tests**: Required (constitution IV). Each behaviour task writes its failing test first, in the
same task.

**Organization**: How a parameter was bound (Phase 2) blocks every story. US2 needs US1's inherited
sets, US3 and US4 need US2's second pass.

## Format: `[ID] [P?] [Story] Description`

## Phase 1: Setup

- [x] T001 Baseline and oracles in local/efcore-eval/, fixed before the reader changes (research.md R9): `main`'s raw accesses on the four codebases of spec 014 and SimplCommerce, `main`'s merged edges, and the pairs of base function and closing class read from the source of bitwarden-server and SimplCommerce, overrides checked by hand

---

## Phase 2: Foundational (blocks every story)

- [x] T002 How a type parameter was bound (research.md R1) in internal/dataaccess/efcore/types.go, values.go, contexts.go and efcore.go: `tref.bind` in place of `viaParam`, `instance.self`, the binding and the declaring type of the parameter on values and accesses; behaviour unchanged except for the object walked; tests in internal/dataaccess/efcore/types_test.go

---

## Phase 3: User Story 1 - Functions that use the set they inherit (P1) 🎯 MVP

**Goal**: functions of `OrderRepository` that use the inherited set are readers and writers of the orders table.

**Independent Test**: a generic base with two closing classes whose functions read, write and change loaded rows through the inherited set.

- [x] T003 [US1] Inherited sets (FR-001 to FR-004, FR-008) in internal/dataaccess/efcore/eval.go and calls.go: `DbSet<T>` member, getter calling `Set<T>()`, method, delegate, `this` and `base`, a class in between, a derived class, two type parameters, an open context, a changed row; code outside the chain stays `generic_entity`; tests in internal/dataaccess/efcore/generic_test.go

**Checkpoint**: US1 works in the reader; no storage or answer change is needed for it.

---

## Phase 4: User Story 2 - The base's own functions (P1)

**Goal**: `Repository.DeleteAsync` is a writer of the orders table for `OrderRepository`.

**Independent Test**: closing classes that are empty, override without calling, override and call, and call from elsewhere.

- [x] T004 [US2] One walk of a function for both passes in internal/dataaccess/efcore/files.go, `attach` returning its accesses in efcore.go, stored sets dropped (FR-005, research.md R5) in eval.go; no result changes but the stored sets; tests in internal/dataaccess/efcore/generic_test.go
- [x] T005 [US2] Closing classes and the second pass (FR-002, FR-005, FR-007, FR-008, research.md R2, R3) in internal/dataaccess/efcore/closings.go, `TableAccess.For` as defined in data-model.md in internal/dataaccess/orm.go, names told apart (FR-014, research.md R6); tests in internal/dataaccess/efcore/generic_test.go
- [x] T006 [US2] Overrides (FR-006, research.md R4) in internal/dataaccess/efcore/closings.go, with calls through `base` noted in eval.go and calls.go: overloads, chains of overrides, calls in replaced functions, in lambdas and without parentheses, `new`, a derived class, properties; tests in internal/dataaccess/efcore/generic_test.go
- [x] T007 [US2] Stored facts: `edges.properties.for_classes` as defined in data-model.md (one list per source and table, none on mixed lines, FR-013) in internal/indexer/modeltables.go, `model_tables_meta.version` as defined in data-model.md in internal/storage/modeltables.go; fixture testdata/efcore-workspace/desk-svc; unit tests in internal/indexer/modeltables_test.go, integration tests in internal/indexer/efcore_integration_test.go
- [x] T008 [US2] `for_classes` on the lines of `get_data_context` (FR-011, FR-013, contracts/mcp-tools.md) in internal/mcpserver/data.go and types.go; a caller of a base function, also through an interface, is no reader or writer (FR-012); tests in internal/mcpserver/data_test.go, internal/mcpserver/efcore_integration_test.go and internal/datalink/helpers_orm_test.go

**Checkpoint**: the orders table's answer holds both kinds of line.

---

## Phase 5: User Story 3 - What a function of the base touches (P2)

**Goal**: the context of a base function lists its tables with the class behind each.

**Independent Test**: a base function with several closing classes, and one with more than 200 tables.

- [x] T009 [US3] `for_classes`, the cap and `data_access_count` in `get_symbol_context` (FR-015, contracts/mcp-tools.md) in internal/mcpserver/data.go, handlers.go and types.go; tests in internal/mcpserver/data_symbol_test.go and efcore_integration_test.go

---

## Phase 6: User Story 4 - What is still missing is visible (P3)

**Goal**: `generic_entity` counts what is still not attached, and nothing else.

**Independent Test**: a base nothing closes, a closed abstract one, a closed one that is not abstract, a generic method, a closing type that is no entity.

- [x] T010 [US4] Counting (FR-009, FR-010, research.md R7) in internal/dataaccess/efcore/closings.go and efcore.go; tests in internal/dataaccess/efcore/generic_test.go and access_test.go; facts of version 2 need a re-index (FR-016) in internal/workspace/modeltables_status_test.go

---

## Phase 7: Polish and validation

- [x] T011 [P] Docs (FR-017) in docs/operations.md, docs/internals.md, CLAUDE.md, agent/skills/use-projectlens/SKILL.md and the tool descriptions in internal/mcpserver/tools.go; a docs/tasks.md row for every Out of Scope item
- [x] T012 Measure and record SC-001 to SC-005 and SC-007 in specs/015-efcore-generic-bases/quickstart.md; fix what fails its bar; check SC-006 with every existing fixture
- [ ] T013 Quality gates: `make build`, `make test`, `make vet`, vet with the `integration` and `smoke` tags, all integration tests, a code review of the whole branch and its fixes; the docs/tasks.md row to Done

---

## Dependencies & Execution Order

- T001 before any change to the reader. T002 blocks the rest.
- T003 needs T002; T004 needs T003; T005 needs T004; T006 needs T005; T007 needs T005; T008 and T009 need T007; T010 needs T005.
- T011 can start after T010; T012 needs T006 to T010; T013 is last.

### Parallel example

T008 (answers) can run beside T006 (overrides) once T007 is in.

## Implementation Strategy

MVP is Phases 1 to 3. The reader's tasks touch the same few files, so they run one after another.
