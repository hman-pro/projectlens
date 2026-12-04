---
description: "Task list for 005-receiver-types"
---

# Tasks: Receiver Types from Declarations

**Input**: design documents in `specs/005-receiver-types/`: [plan.md](plan.md),
[spec.md](spec.md), [research.md](research.md), [data-model.md](data-model.md),
[contracts/diagnostics.md](contracts/diagnostics.md) and [quickstart.md](quickstart.md).

**Tests**: required. Constitution IV (test-first): each behaviour task starts from a test that
fails first. Integration tests use `//go:build integration` and `internal/testdb`; the end-to-end
check is `make smoke`.

**Build stays green**: each phase ends with `make build test vet` passing; `lens-mcp` and
`lens-tui` still build with `CGO_ENABLED=0`; `internal/syntax/resolve` imports no extractor.

**Generic names only**: fixtures and tests use names like `UserStore`, `AuditLog`, `Formatter`,
`IRepo`, `SqlRepo`, `shop-lib`, `orders-svc`, `billing-svc`, `records-lib`, `users`. Never a
real company, repository, class or container name.

## Format: `[ID] [P?] [Story] Description`

---

## Phase 1: Setup

- [ ] T001 Record the SC-005 baseline on `main` before any change: run
  `go test ./internal/syntax/ -run '^$' -bench 'ExtractAndResolve3000' -count 5` and
  `go test -tags 'integration perf' -count=1 -timeout 30m -run TestDataLinksPerf -v ./internal/indexer/`
  (from a `main` worktree), and save the numbers to `local/spec005-baseline.txt`
  (git-ignored; listed in the PR).
- [ ] T002 [P] Create `migrations/014_receiver_types.up.sql` and `.down.sql` per data-model.md
  § Migration 014 (`symbols.abstract`, `outbound_calls.declared`); add an up/down round-trip case
  to `internal/storage/db_migrate_integration_test.go` (test first).

---

## Phase 2: Foundational (blocks every story)

- [ ] T003 Add the fact fields per data-model.md § Extractor facts (`Local.Type`; `Field.Type`
  documented for declarations without a value) in `internal/syntax/syntax.go`, and
  `Symbol.Abstract` per data-model.md § Symbols in `internal/parser/parser.go`, with doc
  comments. No behaviour yet; `make build test` stays green.
- [ ] T004 Store and read `symbols.abstract` (data-model.md `Symbol.Abstract`): write it where
  symbols are inserted in `internal/storage/` (COPY column list), and add `Abstract` to
  `storage.DefinitionRow` read by the data-link definition queries in
  `internal/storage/datalinks.go`. Integration test first in the storage package: an inserted
  abstract symbol reads back as abstract.
- [ ] T005 Store and read `outbound_calls.declared` (data-model.md `Outbound.Declared`): add
  `Declared` to `resolve.Outbound` (`internal/syntax/resolve/outbound.go`) and
  `storage.OutboundCall`, write it in the outbound replace and read it in `OutboundCallRow`
  queries (`internal/storage/datalinks.go`), and map it in `internal/indexer/data.go`.
  Integration test first: a declared row round-trips.

**Checkpoint**: schema and fact plumbing in place; no resolution change.

---

## Phase 3: User Story 1 — Callers through a parameter or field are found (P1) 🎯 MVP

**Goal**: a call on a receiver typed by a declaration or a single constructor resolves to that
type's method (spec FR-001, FR-002, FR-003, FR-004, FR-005, FR-008 in-project, FR-012, FR-013).

**Independent test**: quickstart §1 and §2 (edge lines of the receiver-types fixture).

### Extractors

- [ ] T006 [P] [US1] C# declared types, test first in
  `internal/syntax/csharp/extractor_test.go`, then `internal/syntax/csharp/extractor.go`
  (research R1; data-model.md `Local.Type`, `Local.Declared`, `Field.Type`): `Local.Type` for method, constructor, local-function and explicitly typed
  lambda parameters, for primary-constructor parameters (FromSymbol = the type, as today), and
  for typed local declarations (`T x;`, `T x = v;`; none for `var`); `Field.Type` without
  `Value` for field and property declarators without initializer. Normalise per research R1
  (C#): `T?` → `T`, generics dropped, predefined types kept, arrays → `System.Array`, tuples →
  `System.ValueTuple`, `object`/`dynamic` → "", type parameters of the enclosing method or types
  → "".
- [ ] T007 [P] [US1] Python declared types, test first in
  `internal/syntax/python/extractor_test.go`, then `internal/syntax/python/extractor.go`
  (research R1; data-model.md `Local.Type`, `Local.Declared`, `Field.Type`): `Local.Type` for typed parameters, annotated locals with or without a value
  (`Declared`), and annotated module-level names (FromSymbol -1, `Declared`); `Field.Type` for
  class-body annotations and `self.x: T [= v]` in methods (kept even without a value). A single
  type only (`Union` unchanged for two or more). Normalise per research R1 (Python): quotes
  stripped, `Optional[T]`/`T | None`/`Union[T, None]` → `T`, subscripted generics → head,
  `Any`/`object`/`type[T]`/`Type[T]` → "", module-level `TypeVar`/`ParamSpec` names and PEP 695
  type parameters → "".
- [ ] T008 [US1] Abstract flag (after T006 and T007: same files) (data-model.md `Symbol.Abstract`, research R6), tests first in
  both extractor test files: C# interface members and `abstract` members; Python
  `@abstractmethod`/`@abc.abstractmethod` methods, and bodiless methods (`...`, `pass`,
  docstring, `raise NotImplementedError`) of classes whose bases name `Protocol` or `ABC` or that
  pass `metaclass=ABCMeta`. In `internal/syntax/csharp/extractor.go` and
  `internal/syntax/python/extractor.go`.

### Binder and resolver

- [ ] T009 [US1] Binder, test first in `internal/syntax/resolve/resolve_test.go` (hand-built
  `FileResult`s), then `internal/syntax/resolve/bindings.go` (data-model.md § Binder, research
  R2): `boundType.origin`; `bound.decl` from `Local.Type`, `Field.Type` and a parameter's type
  through `self.x = p` / `_x = p` / `this.x = p`; `effective()` per FR-004 (constructor/literal
  types when every value is one, else declared types; outside assignments do not untype a
  declared field); primary-constructor parameters visible in every member of their type
  (`local`, `isLocal`, `addFieldValue`).
- [ ] T010 [US1] Declared-type lookup, test first, in `internal/syntax/resolve/bindings.go`
  (research R4): Python import-bound names only through the import; C# alias, file, enclosing
  and parent namespaces, `using` and project `global using` namespaces; no project-wide step.
  Constructor values keep `projectTypes`.
- [ ] T011 [US1] Typed step for one type, test first, in `internal/syntax/resolve/bindings.go`
  (`typedCandidates`) and `internal/syntax/resolve/resolve.go` (research R3, R6): apply to one
  or more effective types from a declaration or constructor; FR-008 keeps today's answer for a
  project interface, all-abstract targets (`Symbol.Abstract`), and R5's outside-base rule
  (implemented in T015); a Python capitalised constructor naming a project function and no class
  is an unknown value; literal-only receivers unchanged; chains stay untyped (FR-012). Cases:
  spec US1 acceptance 1–5 and the Edge Cases list.
- [ ] T012 [US1] Diagnostic counts, test first, in `internal/syntax/resolve/resolve.go`
  (data-model.md § Resolver statistics, research R8): `Stats` per (language, project) with
  `Typed`, `TypedOutside`, `Kept`, `ByName`, `NoEdge`, each call reference with a source symbol
  counted once; returned by `Resolve`/`ResolveLinks` (update their callers). Log one line per
  language and project in `internal/indexer/indexer.go` per
  [contracts/diagnostics.md](contracts/diagnostics.md).
- [ ] T013 [US1] Receiver-types fixture for SC-001: synthetic C# and Python projects under
  `internal/syntax/resolve/testdata/receiver-types/` covering every declaration form of FR-001
  and FR-002 with `// edge: <target scip suffix>` comments, two project types sharing each
  method name, an inherited target, a primary constructor and a constructor-built local; a test
  `TestReceiverTypesFixture` in `internal/syntax/resolve/receiver_fixture_test.go` (external test
  package, real extractors, like `fixture_test.go`) that checks every comment and that no edge
  goes to a same-named method of another type. Also resolve the same files in reversed order
  and require identical edges (FR-011).

**Checkpoint**: quickstart §1 and §2 (edge lines) pass; `make test` green apart from expectations
SC-004 allows to change, each noted for the PR (T021).

---

## Phase 4: User Story 2 — Calls on an outside type are not attached (P1)

**Goal**: no in-project edge for a receiver typed outside the project, except FR-008's
outside-base rule (spec FR-003 builtins/collections, FR-006).

**Independent test**: quickstart §2 (`// no-edge:` lines).

- [ ] T014 [US2] Tests first in `internal/syntax/resolve/resolve_test.go`: library type with a
  lookalike project method (`log: logging.Logger`, `log.info()`), C# `string s; s.Trim()`,
  `List<User>`/`list[User]` receivers, an import-bound `Session` shadowing a project `Session`,
  and `IRepo` from another project implemented by a project `SqlRepo : IRepo` (keeps today's
  edge). Each must fail before T015.
- [ ] T015 [US2] Outside-type rules in `internal/syntax/resolve/resolve.go` and
  `internal/syntax/resolve/bindings.go` (research R5): collect the simple names of unresolved
  base references per (language, project) in phase 1; an outside type gives no edge and counts
  `TypedOutside`, unless its simple name is in that set (counts `Kept`, today's answer).
- [ ] T016 [US2] Add `// no-edge:` cases to the receiver-types fixture (T013) for every T014
  case, and the `IRepo`/`SqlRepo` keep case; record in the PR which of them had a wrong edge on
  `main` (SC-002).

**Checkpoint**: quickstart §2 passes in full.

---

## Phase 5: User Story 3 — Services passing a library object are data consumers (P2)

**Goal**: spec 004 links use declared types (FR-007), with today's row kept for interface and
abstract types (FR-008 links).

**Independent test**: quickstart §3 (`make smoke`).

- [ ] T017 [US3] Linker, test first in `internal/syntax/resolve/outbound_test.go`, then
  `internal/syntax/resolve/outbound.go` (research R7): a receiver whose effective types are
  declared gets a qualified row from `l.typed` with `Declared` set (data-model.md
  `Outbound.Declared`), for parameters, function-local names, module-level names and fields;
  plus, at the same site, the row today's rules give (way-5 member row for a field, a
  module-level or an imported name; nothing for a parameter or function-local name).
  Constructor-typed rows unchanged. An untyped parameter still gives no row.
- [ ] T018 [US3] Join, test first in `internal/datalink/link_test.go`, then
  `internal/datalink/link.go` and `internal/datalink/helpers.go` (research R7): a declared
  qualified row whose matched definitions are all abstract (data-model.md `Symbol.Abstract`, via
  `DefinitionRow.Abstract`) is dropped and pins nothing, so its fallback decides; a declared row
  matching a concrete method links and pins as today. Non-declared rows unchanged.
- [ ] T019 [US3] Fixture for SC-003 in `testdata/data-workspace`: in `orders-svc` (Python) a
  consumer with a typed parameter, one with an annotated local, one with an annotated
  module-level name, and one with an untyped parameter (no `expect:`); in `billing-svc` (C#) a
  consumer with a declared field of a library class set from a constructor parameter, one with a
  typed parameter, and one with a field of a library interface (answer unchanged). Add `expect:`
  lines; extend `internal/syntax/resolve/fixture_test.go` for the new outbound rows; run
  `make smoke`.

**Checkpoint**: quickstart §3 passes.

---

## Phase 6: Polish & cross-cutting

- [ ] T020 [P] Docs: `docs/internals.md` (resolution rules: typed receivers, declared-type
  lookup, FR-008 fallback, `symbols.abstract`, `outbound_calls.declared` in the table overview,
  migration 014); `docs/operations.md` (data-container ways in: parameters and declared fields
  are way 3; the `syntax resolution` log line per contracts/diagnostics.md).
- [ ] T021 SC-004: run `make test`, `make test-int`, `make smoke`; list every changed
  expectation with its reason for the PR description.
- [ ] T022 SC-005: rerun T001's commands on the branch and compare (≤10%); record both in the PR.
- [ ] T023 [P] `docs/tasks.md`: move spec 005 to Recently Done with evidence; add Planned rows:
  return types (`db = get_db()`), element types of collections and generics, typing through
  attribute chains, the uncollected bindings (cross-project object initializers, `for self.x
  in`, `with ... as self.x`, C# tuple deconstruction into fields, `setattr`, `global`), and the
  residue census follow-up (run the FR-013 counts on a real workspace to size a model-assisted
  stage). Leave the maintainer's uncommitted edits in that file out of the commit.
- [ ] T024 Private acceptance (machine-local, never in the repo): rerun the spec 004 kit in
  `~/source/projectlens-private/` against the real workspace on `main` and on the branch;
  compare consumer lists and the FR-013 counts; report only in chat.
- [ ] T025 Final checks: `make fmt vet build test test-int smoke`; `CGO_ENABLED=0 go build
  ./cmd/lens-mcp ./cmd/lens-tui`; `go list -deps ./internal/syntax/resolve | grep -c tree-sitter`
  is 0.

---

## Dependencies & execution order

- T001, T002 first (T002 parallel with T001).
- T003 → T004, T005 (parallel).
- US1: T006, T007 parallel after T003 → T008 → T009 → T010 → T011 → T012 → T013.
- US2: T014 after T011 → T015 → T016.
- US3: T017 after T009–T011 and T005 → T018 (needs T004) → T019.
- Polish after the stories; T020, T023 parallel.

## Parallel examples

- After T003: T006 (C# extractor) and T007 (Python extractor); T008 follows both.
- After T013: T014 and T017 touch different files (`resolve_test.go` vs `outbound_test.go`).

## Implementation strategy

MVP is US1: typed in-project edges with the FR-008 guard. US2 removes guessed edges on outside
types. US3 carries the same types into spec 004's links. Each story ends at a checkpoint with the
build green.
