# Tasks: Caller Value Sets for HTTP Callers

**Input**: Design documents from `/specs/011-caller-value-sets/`

**Prerequisites**: plan.md, spec.md, research.md, data-model.md, contracts/, quickstart.md

**Tests**: Required. Constitution IV: every behaviour change starts with a failing test.

**Organization**: Value sets (facts, evaluator, hand-off, stored state) block every story, so they
are Phase 2. Story phases then add what each story shows: the `not_fit` part ("visible values do not fit") (US1), value-ranked
shortlists and `several` linking (US2), the shown keys (US3), operator counts (US4).

## Format: `[ID] [P?] [Story] Description`

## Phase 1: Setup

- [ ] T001 Private kit only (nothing enters the repo, research R13): in ~/source/projectlens-private/acceptance-shortlist/, sample and label a fresh blind held-out set (two blind labeller subagents per group, adjudication after the rules are in), and record the pre-feature baseline with today's `main` build on the public benchmark and every private set: recall@20, cannot-be-ruled-out median and p90, coverage, wrong rule matches, reindex time of the largest public benchmark member (SC-001..SC-005); note them in the kit's progress.md
- [ ] T002 Bump `ExtractorVersion` to `"3"` in internal/httpeval/facts.go and add a version-2 facts fixture (a stored `Caller` JSON without value-set fields) under internal/httpeval/testdata/ for the fallback tests (FR-020)

---

## Phase 2: Foundational (blocks every story)

### Syntax facts

- [ ] T003 [P] Extractor table tests in internal/syntax/python/extractor_test.go and internal/syntax/csharp/extractor_test.go for the new facts (data-model.md `Expr` kind `ExprConcat`, `Call.ArgPos`, `Assign.Aug`, `Field.Aug`, `Local.Param`, `Local.Default`, `Local.Variadic`, `Return`): f-strings and C# interpolated/verbatim strings as ordered parts (format specs dropped), `"a" + x` concat, `a + b` stays `ExprOther`, `%` formatting stays `ExprOther`; keyword argument positions point at the value; `x += v`, `self.x += v`, `this.x += v`; parameter positions, defaults, `*args`/`**kwargs`/`params`; `return v`, bare `return` and `return None` as `ExprNull`; C# `: base(a)`/`: this(a)` recorded as calls named `base`/`this`; two calls on one line keep distinct positions
- [ ] T004 Add the types and fields of T003 to internal/syntax/syntax.go (research R4, R5; data-model.md `Expr` kind `ExprConcat`, `Call.ArgPos`, `Assign.Aug`, `Field.Aug`, `Local.Param`, `Local.Default`, `Local.Variadic`, `Return.FromSymbol`, `Return.Value`, `Return.Line`) and remove `FileContext.Facts` (Calls and Constants in every run; update internal/indexer/indexer.go `parseSyntax` and every test that set it)
- [ ] T005 [P] Implement the Python facts in internal/syntax/python/extractor.go until its T003 tests pass
- [ ] T006 [P] Implement the C# facts in internal/syntax/csharp/extractor.go until its T003 tests pass
- [ ] T007 Binder treats `ExprConcat` as `ExprLiteral` (holds no library type) in internal/syntax/resolve/bindings.go; a test in internal/syntax/resolve/typed_receiver_test.go binds a receiver to an f-string and to an interpolated string and expects no library type and unchanged edges (research R4)

### Evaluator (`internal/syntax/resolve/values.go`, research R6, R7)

- [ ] T008 Keep per-reference call candidates from the resolver run and expose them with the binder through a value index in internal/syntax/resolve/resolve.go (`Resolve`/`ResolveLinks` keep their results; a new entry point returns the index too); test in internal/syntax/resolve/resolve_test.go that edges are unchanged and every call reference maps to its candidates
- [ ] T009 [P] Evaluator tests, field form first, in internal/syntax/resolve/values_test.go over in-memory `FileResult`s (data-model.md `ValueSet.Closed`, `ValueSet.Reason`, `ValueSet.Values`, `ValueSet.Form`, `ValueSet.FormName`, `ValueSet.OwnLocal`; `Part.Lit`, `Part.Leaf`, `Part.Opaque`): field set in the constructor and one method (2 values); set in a base class and in a subtype of the member; constructor parameter feeding the field; `outside` binding → open `unknown_binding`; `+=` → open; declared without value and never set → open; a base-constructor argument feeding it → open
- [ ] T010 Implement the value-set types (data-model.md `ValueSet.Closed`, `ValueSet.Reason`, `ValueSet.Values`, `ValueSet.Form`, `ValueSet.FormName`, `ValueSet.OwnLocal`, `Value.Parts`, `Part.Lit`, `Part.Leaf`, `Part.Opaque`) and the field form in internal/syntax/resolve/values.go until its T009 cases pass
- [ ] T011 [P] Local form tests in internal/syntax/resolve/values_test.go: if/else two literals; reassignment after the call still counts; loop/with/tuple/out target → open; `a if c else b`; empty string distinct from `*`; f-string with a leaf and a computed segment (`*`); concat cartesian product; 17 values → open `too_many_values`; `own_local` true only when nothing but literals, leaves and own locals were followed
- [ ] T012 Implement the local form and building blocks (concat, cond, `.format`, `string.Format`) in internal/syntax/resolve/values.go until T011 passes
- [ ] T013 [P] Call-result form tests in internal/syntax/resolve/values_test.go: client method returning an f-string over its parameter (bound to the call's argument); two overrides → union; one open candidate → open; ambiguous name → union; `return None` adds no path; library call as the whole value → open `library_call`, as one part → `*`
- [ ] T014 Implement the call-result form in internal/syntax/resolve/values.go until T013 passes
- [ ] T015 [P] Parameter form tests in internal/syntax/resolve/values_test.go: two call sites (positional and keyword); a default when omitted; two hops; a fourth hop → open; no call site → open `no_call_site`; `*args`/`**kwargs`/`params` → open; recursion → open; a query `Bind` (wrapper hop 1) binds the parameter to the call-site argument and hops on from the call site's function
- [ ] T016 Implement the parameter form and query binding in internal/syntax/resolve/values.go until T015 passes; memoise per (file, symbol, name) and per call reference within one run

### Hand-off and stored state (`internal/httpeval`, research R2, R3, R8, R9)

- [ ] T017 [P] Tests in internal/httpeval/values_test.go: URL argument positions for raw Python and C# calls (positional, keyword, C# named argument, two calls on one line, a call spanning lines) and for wrapper call sites; a caller whose call site cannot be bound stays as a caller with an open set `no_call_site` (FR-004) instead of being dropped (update internal/httpeval/wrappers_test.go)
- [ ] T018 Hand-off types, `ValueSource` interface and query building in internal/httpeval/values.go (data-model.md `ValueQuery.File`, `ValueQuery.Arg`, `ValueQuery.Bind`); positions from internal/httpeval/calls.go `callAt` and internal/httpeval/wrappers.go `boundArgument`; `ExtractFacts(c, src)` accepting nil, until T017 passes
- [ ] T019 [P] Tests in internal/httpeval/prepare_test.go for value-set resolution: each value's parts resolved through path constants and config base URLs, others `*`; state `resolved` only for one fully literal own-local value, else `several`; open sets keep the spec 010 text state and pattern and get their `OpenReason`; Go callers get `go`; patterns sorted, deduplicated and redacted (FR-019; a token-like literal in a path is masked)
- [ ] T020 Add the `Resolution` fields (data-model.md `Resolution.Closed`, `Resolution.Values`, `Resolution.Patterns`, `Resolution.OpenReason`, `Resolution.OwnLocal`, `Resolution.ValueSets`; `StateSeveral`) to internal/httpeval/types.go and fill them in internal/httpeval/prepare.go until T019 passes
- [ ] T021 Version-2 fallback in internal/httpeval/facts.go: facts without value sets read with `ValueSets` false and behave as spec 010; test with the T002 fixture in internal/httpeval/facts_test.go
- [ ] T022 Indexer: keep the run's value index from the syntax-edge resolution in internal/indexer/indexer.go, compute it on the no-op path only when the HTTP facts are stale, adapt it to `httpeval.ValueSource` in internal/indexer/http.go, and pass it on every `httpFactsStep` path (no source on the no-supported-files path); test in internal/indexer (unit, with a stub corpus loader) that the stored callers carry value sets

### Catalog

- [ ] T023 Catalog migration migrations/catalog/c004_http_value_sets.up.sql and .down.sql (data-model.md `http_link_calls.path_state`, `http_link_calls.path_patterns`, `http_link_calls.path_values`, `http_link_calls.path_open_reason`; drop `path_pattern`)
- [ ] T024 Extend `HTTPLinkCallRow`, inserts and selects in internal/storage/httplinks.go and internal/storage/httplinks_read.go; integration test in internal/storage/httplinks_integration_test.go round-trips the new columns and rejects an unknown state or reason
- [ ] T025 Link step copies patterns, value count and open reason into each row in internal/httplink/link.go; test in internal/httplink/link_test.go

**Checkpoint**: every stored C#/Python call carries a value set or an open reason; nothing agent-facing has changed yet.

---

## Phase 3: User Story 1 - Fewer calls that cannot be ruled out, none hidden (P1) MVP

**Goal**: closed calls whose values cannot reach an endpoint move from `not_ruled_out` to the counted `not_fit` part.

**Independent Test**: smoke scenario on testdata/http-workspace with the five US1 shapes; each call is listed only under endpoints its values may reach and counted under the others (quickstart §1).

- [ ] T026 [P] [US1] Table tests for `Classify(call, endpoint) Part` in internal/httpeval/notruledout_test.go: a closed call with one pattern that may reach → `not_ruled_out`; none reaches → `not_fit`; open call → spec 010 behaviour unchanged; linked, listed-unresolved, external, placed elsewhere and method mismatch take precedence over `not_fit`; a call is in at most one part (FR-015)
- [ ] T027 [US1] Implement `Classify` (call carries `Patterns` and `Closed`) in internal/httpeval/notruledout.go, keeping `CannotRuleOut` as a wrapper, until T026 passes
- [ ] T028 [US1] Payload key-set test and behaviour tests in internal/mcpserver/httplinks_test.go for `not_fit`, `not_fit_total`, `not_fit_by_member`, `members_without_value_sets` and the `not_fit_repo` parameter (one member, `*`, absent → empty list) (contracts/mcp-tools.md)
- [ ] T029 [US1] Implement the `not_fit` part, `not_fit_repo` and the text block in internal/mcpserver/httplinks.go, internal/mcpserver/types.go and the tool definition in internal/mcpserver/tools.go; `serves[].counts.not_fit` in the symbol-context http block, until T028 passes
- [ ] T030 [US1] Extend testdata/http-workspace with the five US1 shapes (Python and C#) and the smoke scenario assertions of quickstart §1 in internal/smoketest/http_links_smoke_test.go and testdata/http-workspace/links-expect.yaml

**Checkpoint**: US1 independently testable via `make smoke`.

---

## Phase 4: User Story 2 - The true endpoint lands on the shortlist (P1)

**Goal**: shortlists rank by the best value; `several` links `matched` only under FR-010.

**Independent Test**: on the fixture, each US1 call has its true endpoint on its shortlist, ranked from its values; the field call is not `matched` (quickstart §1).

- [ ] T031 [P] [US2] Shortlist tests in internal/httpeval/shortlist_test.go: best score over values; closed set puts endpoints some pattern may reach first, then today's order; open sets unchanged (FR-012)
- [ ] T032 [US2] Implement in internal/httpeval/shortlist.go until T031 passes
- [ ] T033 [P] [US2] Rules decider tests in internal/httpeval/rules_test.go: `several` matched only when `OwnLocal`, every value resolves and all reach one endpoint; a field or parameter single value never matched; mixed hosts never matched or placed (FR-010, FR-013); the model prompt text for a fixture caller is byte-identical except the resolved hint (FR-014, internal/httpeval/prompt_test.go)
- [ ] T034 [US2] Implement in the rules decider in internal/httpeval/rules.go and the host-map placement in internal/httplink/link.go until T033 passes

---

## Phase 5: User Story 3 - The agent sees the values (P2)

**Goal**: every shown call carries state, value count, patterns and open reason.

**Independent Test**: the fixture field call shows `several`, source field, the field name, `path_values: 2` and both patterns; an open call shows `path_open_reason` (quickstart §1).

- [ ] T035 [P] [US3] `HTTPCaller` key-set test in internal/mcpserver/types_test.go (or the existing key-set test file): `path_values`, `path_patterns`, `path_open_reason` (including `no_value_sets` for old facts); `path_pattern` gone; same keys in `get_symbol_context` http `calls[]` (FR-017, contracts/mcp-tools.md)
- [ ] T036 [US3] Implement in internal/mcpserver/types.go (`toHTTPCaller`) and the text forms in internal/mcpserver/httplinks.go until T035 passes

---

## Phase 6: User Story 4 - An operator sees how much resolved (P2)

**Goal**: status and the link summary count by state (with `several`) and by open reason, and name members without value sets.

**Independent Test**: `lens status --json` on the fixture shows per member `path_states.several`, `open_reasons` and `value_sets: true`, summing to the call count (quickstart §2).

- [ ] T037 [P] [US4] Summary tests in internal/httplink/link_test.go (or summary_test.go): per-member `path_states` with `several`, `open_reasons` with every reason, `value_sets` false for version-2 facts, all written together (contracts/cli.md)
- [ ] T038 [US4] Implement in internal/httplink/summary.go and the text summary; `lens status` text and `--json` in cmd/lens and `index_status.http_links` in internal/mcpserver until T037 passes, with a key-set test for the status payload
- [ ] T039 [US4] `lens eval-http` reads stored caller facts (version must be current; `--reextract` keeps text extraction) and reports `path_states`, `open_reasons`, `path_values`, `path_open_reason`, `not_fit`, `not_fit_link_cases` (FR-022, contracts/cli.md) in internal/httpeval/run.go, internal/httpeval/report.go and cmd/lens/evalhttp.go, test first in internal/httpeval/run_test.go and cmd/lens/evalhttp_test.go

---

## Phase 7: Polish & Cross-Cutting

- [ ] T040 [P] docs/operations.md: `get_http_links` (`not_fit`, `not_fit_repo`, `several`, `path_patterns`, open reasons), status keys, `eval-http` stored facts and `--reextract`, reindex once note (FR-021)
- [ ] T041 [P] docs/internals.md: value sets (forms, building blocks, open triggers, hop and value limits, hand-off key), facts version 3, catalog `c004`, spec 003 SC-005 change
- [ ] T042 [P] agent/skills/use-projectlens/SKILL.md: reading `several`, patterns, open reasons and the `not_fit` part
- [ ] T043 bench/eval-http-oss: re-index, run `./run.sh candidates rules`, extend analyze.py for state, open-reason and `not_fit` counts, and update RESULTS.md (SC-001, SC-002, SC-004 public numbers only), including the rules-matched link count before and after (research R9: fields resolved today by config key name become `several` and are no longer matched)
- [ ] T044 Private acceptance in the kit (SC-003, SC-006, SC-004 private): run development and held-out sets, adjudicate the held-out labels, record results in the kit only
- [ ] T045 Performance check (SC-005): reindex time of the largest public benchmark member and callers answer latency against the T001 baseline; record public numbers in RESULTS.md
- [ ] T046 `make build`, `make test`, `make vet`, `go vet -tags integration ./...`, `go vet -tags smoke ./...`, integration tests and `make smoke`; update the `docs/tasks.md` row's status

---

## Dependencies & Execution Order

- Phase 1 → Phase 2 → stories. T001 must finish before any rule of T010-T016 is written (SC-003).
- Inside Phase 2: T003-T007 (facts) → T008-T016 (evaluator: field, local, call result, parameter) → T017-T022 (hand-off) → T023-T025 (catalog).
- US1 (T026-T030) and US2 (T031-T034) are independent after Phase 2; US3 (T035-T036) touches the same files as T029, so it runs after US1; US4 (T037-T039) is independent after Phase 2.
- Polish after all stories; T043-T045 need the full build.

## Parallel Opportunities

- T005 and T006 (two extractors).
- Each `[P]` test task with its sibling test tasks: T009, T011, T013, T015 are written in one file, so run them in sequence but before their implementation tasks.
- T026, T031, T033, T037 (different packages) once Phase 2 is done.
- T040, T041, T042 (docs).

## Implementation Strategy

MVP is Phase 2 plus US1: value sets stored and the `not_fit` part served. US2 then lifts recall,
US3 and US4 make the result visible. Each phase ends with `make test` green and a commit.
