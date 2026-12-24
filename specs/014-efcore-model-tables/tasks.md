# Tasks: SQL Tables Through EF Core Models

**Input**: Design documents from `/specs/014-efcore-model-tables/`

**Prerequisites**: plan.md, spec.md, research.md, data-model.md, contracts/, quickstart.md

**Tests**: Required (constitution IV). Each behaviour task writes its failing test first, in the
same task.

**Organization**: The tree, the types and the snapshot block every story (Phase 2). US2 builds on
US1's values; US3 replaces only where names come from; US4 and US5 need US1's index step.

## Format: `[ID] [P?] [Story] Description`

## Phase 1: Setup

- [ ] T001 Oracles and baseline, kept in the session scratchpad and fixed before the reader runs (research.md R9): tables per snapshot, written uses of declared sets outside tests, functions that change a loaded row, for the four public repositories; three full code index runs of bitwarden-server on `main` in a separate git worktree

---

## Phase 2: Foundational (blocks every story)

- [ ] T002 [P] `Node` with its helpers in internal/syntax/tree.go and `TreeParser` in internal/syntax/csharp/tree.go (research.md R1); test in internal/syntax/csharp/tree_test.go for fields, text, lines and a file with a syntax error
- [ ] T003 [P] Types and names in internal/dataaccess/efcore/types.go (research.md R2): partial types, nested types, usings, aliases, global usings, own project first (FR-017); tests in internal/dataaccess/efcore/types_test.go
- [ ] T004 Contexts and their sets in internal/dataaccess/efcore/contexts.go: derived contexts, interfaces of a context, inherited sets, set-exposing properties, Identity's sets, EF6 and test code left out; tests in internal/dataaccess/efcore/contexts_test.go
- [ ] T005 Snapshots in internal/dataaccess/efcore/snapshot.go (FR-002, FR-003, FR-004, research.md R3): merged blocks, schema, base type, view, owned and join tables, a class the member lacks, a context the member lacks, several snapshots; `mapped_models.framework`, `mapped_models.model` and `mapped_models.name_source` as defined in data-model.md; tests in internal/dataaccess/efcore/snapshot_test.go

**Checkpoint**: a member's tables are known where a snapshot exists.

---

## Phase 3: User Story 1 - Who reads and writes an entity's table (P1) 🎯 MVP

**Goal**: `get_data_context` answers with C# functions for a table a snapshot names.

**Independent Test**: the project of testdata/efcore-workspace that has a snapshot.

- [ ] T006 [US1] Files that can reach a context in internal/dataaccess/efcore/files.go (research.md R1), with descendants of a carrier; tests in internal/dataaccess/efcore/files_test.go
- [ ] T007 [US1] Values, scopes and accesses in internal/dataaccess/efcore/values.go, eval.go and calls.go: FR-008 to FR-012, FR-015, FR-018, FR-019, FR-020 (research.md R5 to R7): chains, variables, query expressions, lambdas, every way to hold a context, writes on sets and contexts, project extension methods with `via`, several contexts, the cap; tests in internal/dataaccess/efcore/access_test.go
- [ ] T008 [US1] Index step in internal/indexer/modeltables.go and internal/indexer/indexer.go: both readers merged through internal/dataaccess/orm.go (FR-001), `model_tables_meta.version` and `model_tables_meta.metrics` with the snapshot digest (each as defined in data-model.md) in internal/storage/modeltables.go, the no-change path for a new digest (FR-022); fixture testdata/efcore-workspace; tests in internal/indexer/efcore_integration_test.go
- [ ] T009 [US1] Answers in internal/mcpserver/data.go, tools.go and types.go (FR-021, contracts/mcp-tools.md): C# members in `model_tables_missing`, texts that name EF Core; tests in internal/mcpserver/efcore_integration_test.go for US1's scenarios and for a member with both frameworks

**Checkpoint**: US1 works alone.

---

## Phase 4: User Story 2 - Writers that never name the table (P1)

**Goal**: a function that changes a loaded row is a writer.

**Independent Test**: the functions of spec.md US2, counting and not counting.

- [ ] T010 [US2] Loaded rows, `Entry` and entity methods in internal/dataaccess/efcore/eval.go and calls.go (FR-013, FR-014): loops, per-item lambdas, attached rows, untracked and projected queries, anonymous parts, patterns; tests in internal/dataaccess/efcore/rows_test.go

---

## Phase 5: User Story 3 - Tables of a project without a snapshot (P2)

**Goal**: names from the mapping code.

**Independent Test**: every mapping form of FR-005, a computed name, a renaming convention.

- [ ] T011 [US3] Mapping code in internal/dataaccess/efcore/mapping.go (FR-005, FR-006, research.md R4), also for entities a snapshot lacks (FR-002); tests in internal/dataaccess/efcore/mapping_test.go; one end-to-end case in internal/indexer/efcore_integration_test.go

---

## Phase 6: User Story 4 - Every table is listed, from either side (P2)

**Goal**: discovery by table and by function, joined with migrations.

**Independent Test**: list the fixture's containers; ask one function's context; both stage orders.

- [ ] T012 [US4] Integration tests in internal/mcpserver/efcore_integration_test.go for a table without accesses, a function with two tables, a `.sql` table joined with an entity (FR-007), and a snapshot change; fix what they show in internal/mcpserver/data.go

---

## Phase 7: User Story 5 - Gaps are visible (P3)

**Goal**: status says what is missing and why.

**Independent Test**: a generic base repository, raw SQL on a set, an entity with a computed name.

- [ ] T013 [US5] Unattached reasons of data-model.md (FR-016) in internal/dataaccess/efcore/calls.go; tests in internal/dataaccess/efcore/access_test.go and, for status and facts of version 1, in internal/workspace/modeltables_status_test.go

---

## Phase 8: Polish and validation

- [ ] T014 [P] Docs in docs/operations.md, docs/internals.md, docs/architecture.md, CLAUDE.md (FR-024) and agent/skills/use-projectlens/SKILL.md; docs/tasks.md rows for every Out of Scope item without one, generic base repositories next
- [ ] T015 Measure the four repositories and record SC-001 to SC-005 and SC-007 in specs/014-efcore-model-tables/quickstart.md; fix what fails its bar; check SC-006 and FR-023 with every existing fixture
- [ ] T016 Quality gates: `make build`, `make test`, `make vet`, vet with the `integration` and `smoke` tags, all integration tests, a code review of the whole branch and its fixes; the docs/tasks.md row to Done

---

## Dependencies & Execution Order

- T001 comes before any reader runs on public code. T002 and T003 run in parallel; T004 needs both; T005 needs T004.
- T006 and T007 need T005. T008 needs T007, T009 needs T008.
- T010 needs T007. T011 needs T005 and shares T007's string and call helpers. T012 needs T009. T013 needs T007.
- T014 can start after T011; T015 needs T010, T011 and T013; T016 is last.

### Parallel example

T001 (oracles, no repository file) runs beside T002 to T005. T009 (answers) runs beside T010 and T011
(reader).

## Implementation Strategy

MVP is Phases 1 to 3. Each later phase adds one behaviour and is committed on its own.
