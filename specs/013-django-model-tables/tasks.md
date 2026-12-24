# Tasks: SQL Tables Through Django Models

**Input**: Design documents from `/specs/013-django-model-tables/`

**Prerequisites**: plan.md, spec.md, research.md, data-model.md, contracts/, quickstart.md

**Tests**: Required (constitution IV). Each behaviour task writes its failing test first, in the
same task.

**Organization**: Facts, storage and model discovery block every story (Phase 2). US2 builds on US1's
chains; US3, US4 and US5 change answers only and need US1's index step.

## Format: `[ID] [P?] [Story] Description`

## Phase 1: Setup

- [X] T001 Baseline and oracles, kept in the session scratchpad (research.md R9): three full code index runs of Sentry on `main` in a separate git worktree; oracle scripts for Sentry's table names, manager chains and instance `save`/`delete` calls; the two blind samples of SC-003 (source pool) and SC-004 drawn with a fixed seed before the feature runs

---

## Phase 2: Foundational (blocks every story)

- [X] T002 [P] `Call.Inner`, `Expr.Spine`, `Local.From` and `Local.FromKind` in internal/syntax/syntax.go, set by internal/syntax/python/extractor.go (research.md R1); tests in internal/syntax/python/extractor_test.go for a chain above `MaxExprDepth`, a subscript inside a chain, `await`, `for`, comprehension and tuple targets; every existing fixture unchanged
- [X] T003 [P] Migration migrations/017_model_tables.up.sql and .down.sql with the columns and CHECKs of data-model.md: `datastore_tables.origin`, `edges.provenance`, `mapped_models.framework`, `mapped_models.model`, `mapped_models.table_id`, `mapped_models.name_source`, `mapped_models.file_path`, `mapped_models.line`, `model_tables_meta.id`, `model_tables_meta.version`, `model_tables_meta.metrics` (each as defined in data-model.md); test in internal/storage/db_migrate_017_integration_test.go, up and down
- [X] T004 Storage in internal/storage/modeltables.go: `ReplaceModelTables` in one transaction with stable table ids, `ModelTablesMeta`, `MappedModels`; integration tests in internal/storage/modeltables_integration_test.go: replace twice, a table that disappears, declared containers and migration rows untouched, and `ReplaceDataAccess`/`ClearDataAccess` leaving mapped tables alone
- [X] T005 Models and table names in internal/dataaccess/orm.go and internal/dataaccess/django_models.go (research.md R2, R3); table tests in internal/dataaccess/django_models_test.go for explicit, constant, default and unreadable names, `app_label`, `AppConfig` label and name, nested app packages, `Meta` inheritance, abstract, proxy, multi-table inheritance, unmanaged, migrations and test files, a model whose base is in another project of the member, built-ins and a swapped user model

**Checkpoint**: a member's mapped tables are known and storable.

---

## Phase 3: User Story 1 - Who reads and writes a model's table (P1) 🎯 MVP

**Goal**: `get_data_context` answers for a table only a model declares.

**Independent Test**: the synthetic project of testdata/django-workspace: an explicit and a default
table name, asked for each.

- [X] T006 [US1] Manager chains in internal/dataaccess/django_access.go: Django's own steps with their directions (FR-007), async forms, variables that continue a chain, `cls.objects`, module-level code, related tables left out (FR-011), a model used from another project of the member (FR-012), callers in test code and `migrations` left out (FR-014), trust (FR-015); tests in internal/dataaccess/django_access_test.go
- [X] T007 [US1] Instance writes in internal/dataaccess/django_access.go (FR-008, research.md R5), with every binding form, a conflicting binding, an unknown binding, a rebound name and a `save()` on something that is no model; the unattached reasons of data-model.md; tests in internal/dataaccess/django_access_test.go
- [X] T008 [US1] Index step in internal/indexer/modeltables.go, called beside `dispatchStep` at each of its points in internal/indexer/indexer.go (no-change path with missing or old `model_tables_meta.version` of data-model.md, no source, normal run), with or without a data declaration, whose `exclude` rules do not apply (FR-013); accesses of one (source, table, edge type) passed most certain first, then smallest line, since storage keeps the first; `orm` edges left out of internal/export/graph.go as `data_access` ones are; fixture testdata/django-workspace; integration tests in internal/indexer/modeltables_integration_test.go
- [X] T009 [US1] Answers in internal/mcpserver/data.go and internal/mcpserver/types.go: a `model` row belongs to its repo, ambiguity between members, `models[]`, `model_tables_missing[]`, the not-found text; `orm` lines kept out of internal/datalink/helpers.go; integration tests in internal/mcpserver/modeltables_integration_test.go for each scenario of US1 and for a caller in another member with a data declaration present (FR-013), and key-set tests

**Checkpoint**: US1 works alone.

---

## Phase 4: User Story 2 - Code behind a project's own managers (P1)

**Goal**: a call to a project's manager, query-set or model method has the direction its body shows.

**Independent Test**: a manager with a reading, a writing and an unclear method, and a caller of each.

- [ ] T010 [US2] Managers and project methods in internal/dataaccess/django_models.go and internal/dataaccess/django_access.go (FR-009, FR-010, research.md R4): `from_queryset`, `as_manager`, inherited and renamed managers, `super()`, methods calling methods, a cycle, a class-body alias, a method no member defines; `via` and `via_scip`; tests in internal/dataaccess/django_access_test.go and one end-to-end case in internal/mcpserver/modeltables_integration_test.go

---

## Phase 5: User Story 3 - Every table is listed, from either side (P2)

**Goal**: discovery by table and by function.

**Independent Test**: list the fixture's containers; ask one function's context.

- [X] T011 [US3] `list_data_containers` and `get_symbol_context` for mapped tables in internal/mcpserver/data.go and internal/mcpserver/handlers.go: zero-access tables, `repo`, direction per table, a deleted model gone after a re-index; tests in internal/mcpserver/modeltables_integration_test.go

---

## Phase 6: User Story 4 - One table known from two sources (P2)

**Goal**: one answer for a table a `.sql` migration and a model both name.

**Independent Test**: the fixture's two-source table, both stage orders.

- [X] T012 [US4] The join of research.md R8 in internal/mcpserver/data.go, used by the three tools; unit tests in internal/mcpserver/data_test.go for exact, suffix in either direction, two schemas with one table name, case, and the `kind` filter; integration tests for both stage orders and equal counts in internal/mcpserver/modeltables_integration_test.go

---

## Phase 7: User Story 5 - Gaps are visible (P3)

**Goal**: status shows tables, models without a name and unattached accesses.

**Independent Test**: a model with a computed name and an access through an unknown model.

- [X] T013 [US5] `model_tables` in internal/workspace/status.go, cmd/lens/status.go and `index_status` from `model_tables_meta.metrics` (data-model.md), `null` when missing or old, with or without a data declaration; tests in internal/workspace and internal/mcpserver, key-set included

---

## Phase 8: Polish and validation

- [x] T014 [P] Docs in docs/operations.md, docs/internals.md, docs/architecture.md, AGENTS.md (the data-container rule, FR-019) and agent/skills/use-projectlens/SKILL.md; the P3 row on graph export and knowledge anchors in docs/tasks.md names mapped tables; new rows for every Out of Scope item without one
- [ ] T015 Measure Sentry and record SC-001 to SC-004 and SC-007 in specs/013-django-model-tables/quickstart.md; fix what fails its bar; check SC-006 with every existing fixture
- [ ] T016 Quality gates: `make build`, `make test`, `make vet`, vet with the `integration` and `smoke` tags, all integration tests, a code review of the whole branch and its fixes; the `docs/tasks.md` row to Done

---

## Dependencies & Execution Order

- T001 is independent. T002 and T003 run in parallel. T004 needs T003; T005 needs nothing but is used by T006.
- T006 needs T002 and T005; T007 follows T006 (same file); T008 needs T004 and T007; T009 needs T008.
- T010 needs T007. T011 and T012 need T009 and share a file, so they run in order. T013 needs T008.
- T014 can start after T012; T015 needs T010 and T013; T016 is last.

### Parallel example

T002 (syntax facts), T003 then T004 (storage) and T005 (models) touch different packages and run
side by side. After T008, T010 (recogniser) and T013 (status) do too.

## Implementation Strategy

MVP is Phases 1 to 3. Each later phase adds one behaviour and is committed on its own.
