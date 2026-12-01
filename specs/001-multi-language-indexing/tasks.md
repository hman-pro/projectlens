---
description: "Task list for C# and Python code indexing"
---

# Tasks: C# and Python Code Indexing

**Input**: Design documents from `specs/001-multi-language-indexing/`

**Prerequisites**: plan.md, spec.md, research.md, data-model.md, contracts/, quickstart.md

**Tests**: Required. Constitution IV (test-first) applies: every implementation task is
preceded by a test task that must fail first. Integration tests use `//go:build integration`.
Smoke tests use `//go:build smoke`.

**Organization**: Tasks are grouped by user story (spec.md US1–US4).

## Format: `[ID] [P?] [Story] Description`

- **[P]**: can run in parallel (different files, no dependency on incomplete tasks)
- **[Story]**: US1–US4 from spec.md
- **Paths**: repo-relative. Single Go module, `internal/` packages.

---

## Phase 1: Setup (Shared Infrastructure)

- [X] T001 Add dependencies and the package skeleton:
  - `go get github.com/tree-sitter/go-tree-sitter@v0.25.0 github.com/tree-sitter/tree-sitter-c-sharp@v0.24.0 github.com/tree-sitter/tree-sitter-python@v0.25.0 github.com/bmatcuk/doublestar/v4` (research R1, R8).
  - Create `internal/syntax/doc.go`, `internal/syntax/csharp/doc.go`, `internal/syntax/python/doc.go` and `internal/syntax/resolve/doc.go`, each with a package comment stating the cgo boundary from research R2.
  - Run `go mod tidy`, then `make build`.
- [X] T002 [P] Make the build cgo-aware for `lens` only (research R12):
  - `docker/Dockerfile`: `apk add --no-cache git gcc musl-dev`, `CGO_ENABLED=1` for `./cmd/lens`, keep `CGO_ENABLED=0` for `./cmd/lens-mcp`.
  - `.github/workflows/ci.yml`: job-level `CGO_ENABLED: "1"` on both jobs, plus a guard step `CGO_ENABLED=0 go build ./cmd/lens-mcp ./cmd/lens-tui`.
  - `Makefile`: the `build` target fails with a clear message when no C compiler (`cc`) is found.
- [X] T003 [P] Extend the fixture `testdata/smoke-repo/` (quickstart §3):
  - **C# project** `services/billing/Billing.csproj` + `.cs` files under namespace `Acme.Billing` (file names include `InvoiceService.cs`, `IRepo.cs`, `Repos.cs`, `ServiceBase.cs`, `Ledger.cs`, `Ledger.Posting.cs`, `Notifiers.cs`, `Broken.cs`):
    - interface `IRepo`, implemented by `SqlRepo` and `MemRepo`
    - base class `ServiceBase`, derived class `InvoiceService`
    - `InvoiceService.Charge(Invoice)` and `Charge(Invoice, decimal)` overloads
    - a partial class `Ledger` split across `Ledger.cs` and `Ledger.Posting.cs`
    - a method that calls a uniquely named `ComputeTax`
    - a method that calls `Render`, defined on two classes, with no narrowing hint
    - a method that calls `Notify`, defined on 6 classes in the project
    - `Broken.cs` with a syntax error after one valid class
  - **Python project** `services/reports/pyproject.toml` + `reports/service.py`:
    - `class BaseReport` with subclasses `SalesReport` and `TaxReport`
    - a `self._format()` call
    - `__all__ = ["SalesReport", "make_report"]`, a `_private_helper`, and `make_report`, which calls a unique `build_rows`
    - `reports/util.py` defining `save`
  - **Second Python project** `services/notify/pyproject.toml` + `notify/send.py`, which also defines `save` and `build_rows`.
  - **Must-be-excluded files:**
    - `services/billing/bin/Debug/Gen.cs`, `services/billing/obj/X.cs`, `services/billing/Api.g.cs`
    - `services/reports/.venv/lib/x.py`, `services/reports/reports/api_pb2.py`
    - `services/reports/tests/test_service.py`
    - a test project `services/billing.Tests/Billing.Tests.csproj` with one `.cs` file

**Checkpoint**: the build works, the fixture exists, and the cgo boundary is in place.

---

## Phase 2: Foundational (Blocking Prerequisites)

**⚠️ No user-story work starts until this phase is complete.**

- [X] T004 Write a failing integration test for migration 010 in `internal/storage/db_migrate_integration_test.go`. Check:
  - columns `symbols.language` and `symbols.exported` exist, with the Go backfill (`exported = name ~ '^[A-Z]'`)
  - `summaries` is unique on `(language, package_name)`
  - the provenance CHECK accepts `syntax` and still rejects `bogus`
  - the down migration restores the 009 shape
  - reference: data-model.md § Migration 010
- [X] T005 Write `migrations/010_multi_language.up.sql` and `.down.sql` exactly as specified in data-model.md § Migration 010 (`symbols.language`, `symbols.exported`, `idx_symbols_language_name`, `summaries.language` + unique key, provenance CHECK + `syntax`). The down migration first deletes non-Go and `syntax` rows. T004 passes.
- [X] T006 Write failing integration tests in `internal/storage/symbols_language_integration_test.go`:
  - `InsertSymbols` persists `Language`, `Exported` and `Roles` (data-model.md Symbol.language, Symbol.exported, Symbol.roles)
  - `GetSymbolByName(ctx, language, name)` returns only that language's rows (`""` = any language)
  - `roles = 0` rows are excluded from name lookup, package listing and exported listing
  - `GetExportedSymbolsByPackageLimited` and `CountSymbolsByPackage` use `exported`, not the name's case
  - `UpsertSummary` keys on `(language, package_name)`
- [X] T007 Implement the storage changes so T006 passes:
  - `internal/storage/symbols.go`: `SymbolRecord.Language` and `Exported`, insert columns, the language-scoped `GetSymbolByName`, `roles <> 0` filters, exported via the column, and `ResolvePackageName(ctx, language, input)` with last-segment fallback on `/` (Go rows only) or `.` (C#/Python rows only)
  - `internal/storage/summaries.go`: `SummaryRecord.Language`
  - Update every `GetSymbolByName` caller:
    - `internal/indexer/indexer.go` (`matchSymbol` path) and `internal/datastore/indexer.go` pass `"go"` (research R5)
    - `internal/mcpserver/handlers.go`, `internal/storage/knowledge.go` and `cmd/lens/main.go` pass `""` for now
- [X] T008 [P] Write a failing integration test, then implement `DeleteOrphanSymbolEdges(ctx) (int64, error)` in `internal/storage/edges.go`. It deletes edges whose `symbol`-typed source or target id no longer exists in `symbols`, for every provenance except knowledge anchors (data-model.md § Lifecycle step 3). Test file: `internal/storage/edges_orphan_integration_test.go`.
- [X] T009 [P] Extend `parser.Symbol` in `internal/parser/parser.go` with `Language`, `Exported`, `Scip`, `Roles`, `Project` and `Partial` (data-model.md § Symbol). The Go parser sets `Language="go"`, `Exported=unicode.IsUpper(first rune)` and `Roles=1`. `internal/indexer/indexer.go` copies `Language`, `Exported` and `Roles` into `SymbolRecord`. For Go, it keeps generating the existing `go . <dir> . …` SCIP string. Write the unit test in `internal/parser/parser_test.go` first.
- [X] T010 Replace every capital-letter export check with the `Exported` flag (research R6):
  - `internal/summaries/heuristic.go` and `internal/summaries/package_summary.go` (use `Symbol.Exported`)
  - `internal/summarize/summarize.go` (read `exported` from the DB query)
  - `internal/mcpserver/handlers.go` `isExported` (from the record)
  - `cmd/lens/main.go` inspect-package
  - Update the existing unit tests first, so they fail on the old rule for a lowercase-but-exported fixture symbol.
- [X] T011 [P] Write failing unit tests in `internal/syntax/projects_test.go` for project and module-root detection (research R9, R10; data-model.md § Project). Cover:
  - nearest `.csproj` wins
  - a `.csproj` named `*.Tests`, or one referencing xunit/nunit/MSTest/`Microsoft.NET.Test.Sdk`, is a test project
  - the Python root comes from `pyproject.toml`/`setup.py`/`setup.cfg`, and `src/` layout is respected in the module path
  - `__init__.py` maps to the package path
  - files with no marker go to the implicit root project
- [X] T012 Implement `internal/syntax/projects.go` (pure Go) so T011 passes. API: `BuildProjectIndex(markers []string, readFile func(string) ([]byte, error)) *ProjectIndex`, plus `ProjectFor(lang, relPath) Project` and `PythonModulePath(relPath) string`.
- [X] T013 [P] Write failing unit tests in `internal/classifier/classifier_test.go`:
  - extensions map to `go`/`csharp`/`python`
  - glob include/exclude with `**`
  - legacy substring entries (`vendor/`) still work
  - default excludes, including `bin/`, `obj/`, `.venv/`, `venv/`, `__pycache__/`, `site-packages/` and hidden dirs
  - generated markers for C# and Python, path and content (`<auto-generated`)
  - Python test rules (`test_*.py`, `*_test.py`, `conftest.py`, `tests/`, `test/`)
  - `.pyi`/`.ipynb` count as unsupported
  - reference: contracts/config.md, data-model.md § SourceFile
- [X] T014 Implement the classifier changes in `internal/classifier/classifier.go` so T013 passes: `Config.IncludePatterns`, `FromIndexConfig(config.IndexConfig) Config` (empty keys fall back to defaults), an extended `DefaultConfig()`, and doublestar matching.
- [X] T015 Update the census in `internal/census/census.go` (test first in `internal/census/census_test.go`):
  - walk `.go`, `.cs` and `.py`
  - prune hidden and excluded directories during the walk
  - collect project marker paths and build the `ProjectIndex` (T012)
  - mark `.cs` files under test projects as `IsTest`
  - add `Language` and `Project` to `FileEntry`
  - set `PackageName` per language (Go package clause; C# left for the extractor; Python module path)
  - skip files that are not valid UTF-8 (or contain NUL bytes) with a logged warning (spec Edge Cases)
- [X] T016 Add `Resolution.AmbiguityCap` to `internal/config/config.go` (default 5, error when < 1), with tests in `internal/config/config_test.go`. In `configs/index.yaml`, set `index.include_patterns` to `**/*.go`, `**/*.cs`, `**/*.py`, set `exclude_patterns`/`generated_markers` to the contracts/config.md lists, and add the `resolution` block (without this the shipped config would exclude every C#/Python file once patterns take effect). In `cmd/lens/main.go`, replace `classifier.DefaultConfig()` at the census, bootstrap, reindex and index-all call sites with `classifier.FromIndexConfig(cfg.Index)`, and pass the cap into the indexer through an options struct on `indexer.New`.

**Checkpoint**: schema, storage, classifier, census and config are ready. Go behaviour is unchanged (`make test` is green).

---

## Phase 3: User Story 1 – Index a mixed repo and find C#/Python code (P1) 🎯 MVP

**Goal**: C# and Python symbols are indexed, searchable, filterable by language, and listed per namespace/module. A repo with no Go code works.

**Independent Test**: `make smoke` US1 checks plus `TestIndexer_Polyglot` (quickstart §2–3).

### Tests (write first, must fail)

- [X] T017 [P] [US1] Write unit tests in `internal/syntax/csharp/extractor_test.go` for C# symbol extraction (data-model.md § Symbol; contracts/scip-ids.md). Cover:
  - every kind (class, struct, record, interface, enum, delegate, method, constructor, property, field, event)
  - block, file-scoped and multiple namespaces
  - nested types (`receiver` chain)
  - overloads with distinct `Scip` values, and generic arity
  - `Exported` rules (public, with nested-public chain)
  - `///` doc text and signatures as written
  - partial parts flagged with `Partial`
  - the `[n]` collision suffix
  - `Broken.cs` still yields its valid class (FR-005)
- [X] T018 [P] [US1] Write unit tests in `internal/syntax/python/extractor_test.go` for Python symbol extraction. Cover:
  - class, func, method (async too) and module_var kinds
  - nested function and class SCIP chains
  - module path from the `ProjectIndex`
  - docstrings, and signatures including decorator names
  - `Exported`: underscore rule, literal `__all__` rule, and a dynamic `__all__` that falls back to the underscore rule
  - setter collision `[2]`
  - a syntax error recovers its siblings
- [X] T019 [P] [US1] Write unit tests in `internal/syntax/partial_test.go`. Given several `FileResult`s containing parts of one partial type, the part with the first-sorted path keeps `Roles=1`, the others get `Roles=0`, and every part file is returned for work-list expansion (data-model.md Symbol.roles; spec Clarifications Q2).
- [X] T020 [P] [US1] Write integration test `internal/indexer/indexer_integration_test.go` (`//go:build integration`). It copies `testdata/smoke-repo` to a temp git repo, runs `Indexer.Run(full)`, and asserts:
  - C# and Python files and symbols are stored with `language`, `scip_symbol`, `exported`, `package_name` and `roles`
  - the excluded fixture paths are absent
  - Go symbols in `main.go` and `widget/` are unchanged
  - a copy with all Go removed still indexes successfully
  - a deliberately broken `.go` file degrades only the Go stage (FR-003)
  - a second full run gives identical `(language, scip_symbol)` sets (SC-004)
- [X] T021 [P] [US1] Write key-set tests in `internal/mcpserver/types_test.go`, pinning exact JSON keys for `SymbolHit` (with `language`), `FindSymbolPayload`, `SearchGoContextPayload`, `PackageSummaryPayload` (with `language`), `SymbolContextPayload` (with `bases`, `derived`), and the `LanguageStatus` shape in index status (contracts/mcp-tools.md).

### Implementation

- [X] T022 [US1] Define the pure types in `internal/syntax/syntax.go`: `Reference` (data-model.md § Reference: kind, from_symbol, name, qualifier, imported, line), `FileResult{Path, Language, Package, Symbols []parser.Symbol, Refs []Reference, ErrorNodes int}` and `Extractor interface { Language() string; Extract(relPath string, src []byte, proj Project) (FileResult, error) }`.
- [X] T023 [US1] Implement the C# tree walker in `internal/syntax/csharp/extractor.go` (cgo; research R3) so T017 passes:
  - a scope stack (namespace → types), with SCIP per contracts/scip-ids.md
  - skip ERROR/MISSING subtrees and continue with siblings
  - one parser per extractor instance, and `Close()` everything (research R12)
  - leave `Refs` empty for now (US2)
- [X] T024 [US1] Implement the Python tree walker in `internal/syntax/python/extractor.go` (cgo) so T018 passes. Same rules as T023; leave `Refs` empty for now.
- [X] T025 [US1] Implement `internal/syntax/partial.go` so T019 passes.
- [X] T026 [US1] Wire languages into `internal/indexer/indexer.go` so T020 passes (data-model.md § Lifecycle):
  - **Parse:** parse **all** census `.cs`/`.py` files with the extractors, every run (research R4).
  - **Gate Go:** run `parser.Parse` and `graph.Build` only when Go files exist; on error, record Go as degraded and continue (FR-003).
  - **Work list:** expand with partial part files.
  - **Store:** for work files, write `files.language` and `package_name` plus the symbols (`Language`, `Exported`, `Scip`, `Roles`). Run `DeleteOrphanSymbolEdges` after the symbol deletes.
  - **Chunk:** build chunks for the new symbols through `chunks.CreateBatch`. The chunk header must be language-neutral: `// Package` for Go, `// Namespace` for C#, `// Module` for Python.
- [X] T027 [US1] Add per-language run metrics and the "no supported files" outcome in `internal/indexer/indexer.go` (FR-028; research R11):
  - code-stage metrics get `languages.{lang}.{files,symbols,edges,status,reason}`
  - a repo with zero supported files completes with an explicit "no supported source files found" message and status
  - add unit tests for the metrics builder in `internal/indexer/indexer_test.go`
- [X] T028 [US1] Make summaries language-aware:
  - `internal/summaries/prompt.go`: the prompt names the language and its unit (package, namespace or module)
  - `internal/indexer/indexer.go` summarize step: key `pkgSymMap` by `(language, package)` and set `SummaryRecord.Language`
  - write the unit test in `internal/summaries/prompt_test.go` first
- [X] T029 [US1] Add a language filter to retrieval:
  - `internal/retrieval/lexical.go` and `internal/retrieval/semantic.go`: optional language filter, `roles <> 0`, and `SearchResult.Language`
  - `internal/retrieval/router.go`: exact-symbol classification also accepts snake_case and dotted identifiers (contracts/mcp-tools.md § search_go_context)
  - write unit tests first in `internal/retrieval/router_test.go`
- [X] T030 [US1] Update the MCP tools and handlers so T021 passes (contracts/mcp-tools.md):
  - `internal/mcpserver/tools.go`: language params on find_symbol, search_go_context and get_package_summary; extended `kind` enum; language-neutral descriptions, including get_table_context
  - `internal/mcpserver/types.go`: `SymbolHit.Language` and the payload `language` fields
  - `internal/mcpserver/handlers.go`: apply the filters; `get_package_summary` resolves namespace/module through `ResolvePackageName(language, …)`; the `get_symbol_context` SCIP lookup passes the target's language; `index_status` returns `languages` from the latest code-run metrics
- [X] T031 [US1] Add a per-language line under the code stage in `internal/report/markdown.go` (JSON already carries `metrics.languages`); write the test first in `internal/report/markdown_test.go`.
- [X] T032 [US1] Extend `internal/smoketest/smoke_test.go` and `helpers_test.go` with the US1 checks from quickstart §3:
  - index_status `languages`
  - find_symbol for C#/Python with the language filter
  - search_go_context with the language filter
  - get_package_summary for `Acme.Billing` and for `reports.service` (exported, `__all__`)
  - excluded paths absent
  - also update `statusPayload` and the tool-name list

**Checkpoint**: MVP. C#/Python symbols are findable end to end.

---

## Phase 4: User Story 2 – Callers and callees with trust labels (P2)

**Goal**: `calls` edges for C#/Python with `provenance=syntax` and `inferred`/`ambiguous`, never crossing projects or languages.

**Independent Test**: resolver unit tests plus the smoke US2 checks (quickstart §3 rows on inferred, ambiguous, over-cap and cross-project).

### Tests (write first, must fail)

- [X] T033 [P] [US2] In `internal/syntax/csharp/extractor_test.go`, add call-reference tests: `Foo()`, `this.Foo()`, `base.Foo()`, `obj.Foo()`, `Type.Foo()` and `new Type()` (constructor). The tests check qualifiers, the enclosing symbol and the line, plus `using` imports (including alias `using X = A.B;`) and `base` references from the type base list (class plus interfaces, generic bases) (data-model.md § Reference).
- [X] T034 [P] [US2] In `internal/syntax/python/extractor_test.go`, add call-reference tests: `foo()`, `self.foo()`, `super().foo()`, `mod.foo()` and `Class()`, plus `import a.b as c` and `from m import x as y` import refs, and `base` references from class bases (`Base`, `mod.Base`).
- [X] T035 [P] [US2] Write unit tests in `internal/syntax/resolve/resolve_test.go` covering each narrowing step (class+bases, file, module/namespace, import, project; the first non-empty step wins), the outcomes (1 → inferred, 2..cap → ambiguous rows, >cap or 0 → none), cross-project and cross-language isolation, callable-kind filtering, `confidence` (0.8, 0.8/n) and `properties` (`candidates`, `narrowed_by`), and deterministic output order (data-model.md § Relationship, § Resolution algorithm; research R13).
- [X] T036 [P] [US2] Write integration tests in `internal/storage/edges_integration_test.go`: `GetCallers` and `GetCallees` return only `edge_type='calls'` (research R7), and `GetSymbolIDsByLanguage` returns a `(scip, roles=1) → id` map.

### Implementation

- [X] T037 [US2] Implement call, import, and base references in `internal/syntax/csharp/extractor.go` so T033 passes.
- [X] T038 [US2] Implement call, import, and base references in `internal/syntax/python/extractor.go` so T034 passes.
- [X] T039 [US2] Implement the resolver in `internal/syntax/resolve/resolve.go` (pure Go) so T035 passes. API: `Resolve(files []syntax.FileResult, cap int) []Edge`, where `Edge` holds source and target SCIP, language, `edge_type`, class, confidence and properties.
- [X] T040 [US2] Implement the storage changes so T036 passes: the `calls`-only filter in `GetCallers`/`GetCallees` and `GetSymbolIDsByLanguage(ctx, language)` in `internal/storage/edges.go` and `internal/storage/symbols.go`.
- [X] T041 [US2] Add the resolve step to `internal/indexer/indexer.go`: delete `provenance='syntax'` edges, map SCIP → id per language, call `resolve.Resolve` with the configured cap, and `InsertEdges` with `provenance='syntax'`. Fold the counts into the per-language metrics. Test first: extend T020's integration test with inferred, ambiguous and over-cap assertions on the fixture, plus an incremental scenario (FR-027): add a second `build_rows` inside `reports`, delete one `.cs` file, run `Run(full=false)`, then assert the previously inferred edge becomes ambiguous, edges of deleted symbols are gone, and unchanged files' edges are re-resolved.
- [X] T042 [US2] Extend the smoke test (`internal/smoketest/smoke_test.go`) with the US2 checks:
  - the `ComputeTax` caller is `inferred`/`syntax`
  - `Render` yields 2 `ambiguous` callees
  - `Notify` (6 > cap 5) yields no edge
  - the `reports` call to `save`/`build_rows` never resolves into `notify`

**Checkpoint**: call structure is available for C#/Python with honest labels.

---

## Phase 5: User Story 3 – Type hierarchies (P3)

**Goal**: `inherits`/`implements` edges for C#/Python, and `bases`, `derived` and implementors in get_symbol_context.

**Independent Test**: smoke US3 checks (quickstart §3 implementors, derived and bases rows).

- [X] T043 [P] [US3] Add resolver tests for `base` refs (extracted in US2) in `internal/syntax/resolve/resolve_test.go`: a base targeting an interface → `implements`, otherwise → `inherits`; Python bases → `inherits`; candidates are type kinds only (data-model.md § Relationship.edge_type).
- [X] T044 [US3] Implement `inherits`/`implements` edge emission for `base` refs in `internal/syntax/resolve/resolve.go` so T043 passes (US2 already uses base refs for narrowing step 1).
- [X] T045 [US3] Wire hierarchies through storage, retrieval and MCP (test first in `internal/storage/edges_integration_test.go` and `internal/mcpserver/handlers_integration_test.go`):
  - `GetBases` (outgoing `inherits` + `implements`) and `GetDerived` (incoming `inherits`)
  - `GetImplementors` for any type kind
  - `internal/mcpserver/handlers.go` `get_symbol_context` fills `bases`, `derived` and `implementors` (no `kind == "interface"` gate); `trust.worst_class` covers them
- [X] T046 [US3] Extend the smoke test with the US3 checks: `IRepo` implementors = `SqlRepo` and `MemRepo`; `ServiceBase` derived = `InvoiceService`; `InvoiceService` bases include `ServiceBase`; `BaseReport` derived = `SalesReport` and `TaxReport`.

**Checkpoint**: hierarchies are available.

---

## Phase 6: User Story 4 – History, coupling and knowledge for C#/Python (P3)

**Goal**: confirm that the existing path- and SCIP-based features work for the new languages.

**Independent Test**: smoke US4 checks.

- [X] T047 [US4] In `internal/smoketest/helpers_test.go` `buildFixtureRepo`, also append a revision comment to `services/billing/InvoiceService.cs` and `services/reports/reports/service.py` in commits 2 and 3 (`// rev N` for C#, `# rev N` for Python). Then extend `internal/smoketest/smoke_test.go`:
  - get_change_history returns 3 commits for each of those files
  - get_coupling links them with their co-changed files
  - save_knowledge anchored to the `InvoiceService#Charge(Invoice).` SCIP id and to a Python function round-trips through search_knowledge, and the anchor resolves

**Checkpoint**: every user story is complete.

---

## Phase 7: Polish & Cross-Cutting Concerns

- [X] T048 [P] Update the docs (constitution VI):
  - `docs/internals.md`: migration 010 tables and columns, the syntax pipeline, the resolution rules and the trust labels
  - `docs/architecture.md`: the parser seam and the cgo boundary
  - `docs/operations.md`: the `index` and `resolution` config, the MCP param and field changes (including callers/callees now `calls`-only), the C compiler prerequisite for building `lens`, and that a project config listing only `**/*.go` in `index.include_patterns` must add `**/*.cs`/`**/*.py` (patterns now take effect)
- [X] T049 [P] Update the agent assets (constitution VIII):
  - `agent/skills/use-projectlens/SKILL.md`: supported languages, the language filter, and how to read `provenance: syntax` / `ambiguous`; drop "non-Go out of scope"
  - `agent/claude/settings-snippet.json`: hook text, drop "ignore if non-Go"
  - `docs/AGENT_SETUP.md`: note the hook and skill change
  - run `go test ./internal/agentsetup/...` and `./cmd/lens/...` to confirm the canonical-asset tests still pass
- [X] T050 [P] Update the maintainer docs:
  - `CLAUDE.md` Design Decisions: C#/Python syntax best-effort via tree-sitter; Go stays on go/packages + CHA; chunks follow symbols in all languages; the cgo boundary
  - `docs/history/2026-05-21-graphify-comparison.md`: dated reversal note
  - `docs/tasks.md`: rows for Active 001 → `specs/001-multi-language-indexing/`; Planned cross-service dependency edges (spec 2); P0 Go `matchSymbol` first-candidate fallback; P2 Go import edges dropped; P3 index test code
- [X] T051 SC-005 Go regression check:
  - index ProjectLens with `main` and with this branch into two scratch schemas
  - diff the Go-only rows (files, symbols by `scip_symbol`, edges by endpoint SCIP + type + provenance)
  - expect zero differences; record the result in the PR description
- [X] T052 [P] SC-006 benchmark in `internal/syntax/bench_test.go`: generate about 3,000 C#/Python files (synthetic, scaled from the fixture), then run extraction and resolution; record the time in the PR description.
- [X] T053 Final quality gate:
  - `gofmt -l .` is empty
  - `make build test vet`
  - `go vet -tags integration ./...` and `go vet -tags smoke ./...`
  - `make test-int` and `make smoke` against local Postgres
  - `CGO_ENABLED=0 go build ./cmd/lens-mcp ./cmd/lens-tui`
  - `docker build -f docker/Dockerfile .`

---

## Dependencies & Execution Order

- **Setup (T001–T003)**: first. T002 and T003 run in parallel after T001.
- **Foundational (T004–T016)**: blocks every story.
  - T005 needs T004. T007 needs T005 and T006.
  - T008, T009, T011 and T013 can run in parallel.
  - T012 needs T011. T014 needs T013. T015 needs T012 and T014. T016 needs T014.
- **US1 (T017–T032)**: after Foundational.
  - Tests T017–T021 run in parallel.
  - T022 comes first, then T023, T024 and T025 (in parallel), then T026 → T027 → T028.
  - T029 → T030 → T031 → T032.
- **US2 (T033–T042)**: after US1, because it reuses the extractors and the indexer wiring.
- **US3 (T043–T046)**: after US2, because it reuses the resolver and its base-aware step 1.
- **US4 (T047)**: after US1. It can run alongside US2 or US3, but it touches the same smoke files, so in practice it goes last.
- **Polish (T048–T053)**: T048–T050 and T052 can start once US3 is done. T051 and T053 come last.

## Parallel Examples

- Foundational: T008 (edges), T009 (parser), T011 (projects tests) and T013 (classifier tests) together.
- US1 tests: T017, T018, T019, T020 and T021 together; then T023 (C#) and T024 (Python) together.
- US2 tests: T033, T034, T035 and T036 together.
- Polish: T048, T049, T050 and T052 together.

## Implementation Strategy

1. **MVP**: Setup + Foundational + US1, then run `make smoke`. C#/Python symbols are searchable at this point.
2. Add US2 (calls), then US3 (hierarchy), then US4 (confirmations).
3. Polish: docs, regression and stability evidence, the benchmark, then the full quality gate.
4. Commit after each task or logical group with a single-line message. One squash-merged PR at the end.
