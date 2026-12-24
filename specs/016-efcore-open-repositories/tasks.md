# Tasks: SQL Tables Through Generic Repositories Used Without a Subclass

**Input**: Design documents from `/specs/016-efcore-open-repositories/`

**Prerequisites**: plan.md, spec.md, research.md, data-model.md, contracts/, quickstart.md

**Tests**: Required (constitution IV). Each behaviour task writes its failing test first, in the same task.

## Format: `[ID] [P?] [Story] Description`

## Phase 1: Setup

- [x] T001 Expected list and baseline in local/efcore-eval/, fixed before the reader changes (research.md R9)

## Phase 2: Foundational (blocks every story)

- [ ] T002 Binding "by a use" and the arguments a use names on an instance (research.md R2) in internal/dataaccess/efcore/types.go; no result changes; the existing tests of the package stay green
- [ ] T003 Files that name a generic repository are walked (research.md R6) in internal/dataaccess/efcore/files.go; test in internal/dataaccess/efcore/uses_test.go

## Phase 3: User Story 1 - Writers through a generic repository (P1) 🎯 MVP

**Independent Test**: one generic interface, class and registration, services that call its functions for two entities.

- [ ] T004 [US1] The walk of a repository function for its caller (FR-001, FR-002, FR-004, FR-006, FR-012, research.md R1 to R3, R8) in internal/dataaccess/efcore/uses.go, called from calls.go and eval.go: every way a declared type is known, functions that call functions of their object, functions further up the chain, `SaveChanges`, a fixed table; one implementation without a registration; tests in uses_test.go

## Phase 4: User Story 2 - Readers, and rows changed after loading (P1)

**Independent Test**: functions that filter, count, project, join, return the query, change a loaded row, load without tracking.

- [ ] T005 [US2] What is handed back (FR-007) and rows passed in (FR-008), properties and indexers in uses.go and eval.go; tests in uses_test.go

## Phase 5: User Story 3 - Calls through a subclass stay callers (P1)

**Independent Test**: both styles side by side for one table.

- [ ] T006 [US3] FR-003 and FR-005 in uses.go: `OrderRepository`, `IOrderRepository`, `this` and `base` in a subclass, an override behind a registration, `Service<T>` closed by a class and used as `Service<Order>`; tests in uses_test.go; the tests of generic_test.go that pinned the old gap change with a reason

## Phase 6: User Story 4 - From the interface to the class (P2)

**Independent Test**: one implementation, two with one registered, two with none, a decorator.

- [ ] T007 [US4] Registrations and implementing classes (FR-009, FR-010, research.md R4) in internal/dataaccess/efcore/implement.go: chained calls, `typeof`, type arguments, `ServiceDescriptor`, `RegisterGeneric`, mismatching arguments, explicit implementations, abstract declared type; tests in uses_test.go
- [ ] T008 [US4] Several classes (FR-011, research.md R5) in uses.go: shared directions, none shared, decorator, different contexts; tests in uses_test.go

## Phase 7: User Story 5 - What is still missing is visible (P3)

**Independent Test**: a repository with uses, one with none, a method's type parameter.

- [ ] T009 [US5] Counting (FR-017, FR-018, research.md R7) in closings.go and efcore.go; tests in uses_test.go and generic_test.go
- [ ] T010 [US5] Facts version 4 (FR-016) in internal/storage/modeltables.go; fixture testdata/efcore-workspace/desk-svc with a registration and uses; integration tests in internal/indexer/efcore_integration_test.go and internal/mcpserver/efcore_integration_test.go (FR-013 to FR-015)

## Phase 8: Polish

- [ ] T011 Bounded work: many uses, many implementations, functions that call each other; test in uses_test.go
- [ ] T012 Measure SC-001 to SC-007 with local/efcore-eval/, settle each difference by reading the source, record in quickstart.md
- [ ] T013 [P] Docs (FR-014, FR-019): docs/operations.md, docs/internals.md, agent/skills/use-projectlens/SKILL.md, the `get_data_context` description in internal/mcpserver/tools.go, the declared-containers rule in CLAUDE.md
- [ ] T014 docs/tasks.md: the row to Done, its open parts to rows
- [ ] T015 Full checks (quickstart.md steps 1 and 2), independent code review, fixes

## Dependencies

T002 and T003 before all stories; T004 before T005 to T009; T007 before T008; T012 after T009; T014 and T015 last.
Strictly sequential in one package; T013 can run beside T012.
