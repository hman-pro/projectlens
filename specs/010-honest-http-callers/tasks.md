# Tasks: Honest Callers for an HTTP Endpoint

**Input**: Design documents from `/specs/010-honest-http-callers/`

**Prerequisites**: plan.md, spec.md, research.md, data-model.md, contracts/, quickstart.md

**Tests**: Required. Constitution IV: every behaviour change starts with a failing test.

**Organization**: Grouped by user story. Story 2 (path state and source) is foundational for
Story 1, so its extraction half is in Phase 2 and its answer half in Phase 4.

## Format: `[ID] [P?] [Story] Description`

## Phase 1: Setup

- [x] T001 Bump `ExtractorVersion` to `"2"` in internal/httpeval/facts.go and add a version-1 facts fixture (a stored `Caller` JSON without the new fields) under internal/httpeval/testdata/ for the fallback tests (research R9)

---

## Phase 2: Foundational (blocks every story)

- [x] T002 [P] Write table tests for `MayReach(pattern, norm string, fold bool) bool` in internal/httpeval/mayreach_test.go covering research R2: `*` spanning segments, anchored and unanchored patterns, a template parameter taking one segment, catch-all parameters (`{x:path}`, `{*x}`, `<path:x>`), mixed segments (`dag-*`), C# case folding, an empty pattern, and the measured miss shapes (`*/xcoms/*` vs `/xcoms/{dag_id}/{run_id}/{task_id}/{key:path}`, `*/orders/*` vs `/xcoms/{id}` ruled out)
- [x] T003 Implement `MayReach` in internal/httpeval/mayreach.go (segment tokens, DP over pattern × template tokens) until T002 passes
- [x] T004 [P] Write tests for pattern and source classification in internal/httpeval/pathsource_test.go: Python and C# calls whose path is a parameter, a local assigned before the call, a field (`self.x`, `this._x`), a call result (`self._path("xcoms", ...)`), top-level code (`unknown`), a wrapper caller classified at its bound argument, and a resolved call (no source); patterns drop scheme, host, query and fragment and use the config base value when it resolves
- [x] T005 Implement pattern building and source classification in internal/httpeval/pathsource.go, reusing `callerParts`, `configBase` and the parameter parsing in internal/httpeval/wrappers.go, until T004 passes
- [x] T006 Add `State`, `Pattern`, `Source`, `SourceName`, `BaseKey`, `BaseHost` to `Resolution` in internal/httpeval/types.go (data-model.md `Resolution.State`, `Resolution.Pattern`, `Resolution.Source`, `Resolution.SourceName`, `Resolution.BaseKey`, `Resolution.BaseHost`) and fill them in `prepare` in internal/httpeval/prepare.go; extend internal/httpeval/prepare_test.go (or add it) so each field is asserted on the fixture shapes
- [x] T007 Version-1 fallback in internal/httpeval/facts.go (`FactsFromRows`): derive `State` from `Full`/`Segments`, leave the other new fields empty; test with the T001 fixture in internal/httpeval/facts_test.go
- [x] T008 Catalog migration migrations/catalog/c003_http_path_state.up.sql and .down.sql adding the columns, CHECKs and partial index of data-model.md (`http_link_calls.path_state`, `http_link_calls.path_source`, `http_link_calls.path_source_name`, `http_link_calls.path_pattern`, `http_link_calls.placed_repo`)
- [x] T009 Extend `HTTPLinkCallRow` and its insert and select columns in internal/storage/httplinks.go and internal/storage/httplinks_read.go with the five fields (NULL state reads as `unresolved`, NULL source as `unknown`); integration test in internal/storage/httplinks_integration_test.go round-trips them
- [x] T010 Link step copies path state, pattern and source into each row and counts per member `path_states` and `path_sources` (false for version-1 facts) in internal/httplink/link.go and internal/httplink/summary.go; test in internal/httplink/link_test.go

**Checkpoint**: every stored call carries its path facts; nothing agent-facing has changed yet.

---

## Phase 3: User Story 1 - The callers answer says what it cannot rule out (P1) MVP

**Goal**: `get_http_links mode=callers` lists, counts and caps the calls that cannot be ruled out.

**Independent Test**: smoke scenario on testdata/http-workspace: a storefront caller whose path is a parameter its callers pass, and whose candidate list does not hold the target endpoint, is in that endpoint's `not_ruled_out` (rule a); the `wrapper-chain` caller, linked `possible`, is in `callers.possible`, not twice; a contradicting call and the external call are not listed.

- [x] T011 [P] [US1] Add fixture cases to testdata/http-workspace: a `contradict` caller in storefront whose literal path segments cannot reach `GET /items/{id}`, a caller whose path is a field, one whose path is a local, and one linked `possible` elsewhere by the stand-in decider while its path is unresolved; document them in testdata/http-workspace/README.md and testdata/http-workspace/links-expect.yaml
- [x] T012 [P] [US1] Storage query `NotRuledOutCandidates(ctx, endpoint HTTPLinkEndpointRow, repo string)` in internal/storage/httplinks_read.go returning calls with state not `resolved`, outcome not `external`, `placed_repo` null or the endpoint's member, method compatible (`?`, empty methods, or listed), not linked to the endpoint, and not an `unresolved` call listing it as a candidate, plus every call linked `possible`/`model_linked` elsewhere that lists the endpoint among its candidates (any path state; spec FR-002); integration test in internal/storage/httplinks_integration_test.go
- [x] T013 [US1] Write failing tests in internal/mcpserver/httplinks_test.go for the callers payload: `not_ruled_out` holds only `MayReach` calls and model links elsewhere that list the endpoint, ordered by shared literal segments then repo/file/line, capped at 50 with `not_ruled_out_total`, `not_ruled_out_by_member` and `not_ruled_out_capped`; `unresolved_repo` narrows it and lifts the cap; a call appears in exactly one part; `members_without_path_state` lists version-1 members (contracts/mcp-tools.md)
- [x] T014 [US1] Implement the part in `httpCallers` in internal/mcpserver/httplinks.go and the payload fields in internal/mcpserver/types.go until T013 passes
- [x] T015 [US1] Text form in `renderHTTPCallers` (internal/mcpserver/httplinks.go): the "Cannot be ruled out" block, the "This answer is not closed" line while the part is non-empty, and the host-map hint; golden test in internal/mcpserver/httplinks_test.go
- [x] T016 [US1] `get_symbol_context` http block: `serves[].counts.not_ruled_out` in `symbolHTTP` (internal/mcpserver/httplinks.go); test in internal/mcpserver/httplinks_test.go
- [x] T017 [US1] Smoke assertions in internal/smoketest/http_links_smoke_test.go for the Independent Test above

**Checkpoint**: the silent miss is gone on the fixture.

---

## Phase 4: User Story 2 - Each call says how its path was resolved (P1)

**Goal**: every caller and call in every answer carries path state and source.

**Independent Test**: the fixture's parameter, local, field and literal callers show the matching state and source in `get_http_links` and `get_symbol_context`.

- [x] T018 [US2] Failing tests in internal/mcpserver/httplinks_test.go: `HTTPCaller` carries `path_state` always and `path_source`/`path_source_name` when not resolved, in callers, dependencies, dependents and the symbol context's `calls[]`; text lines show `[state; source name]`
- [x] T019 [US2] Map the row fields in `toHTTPCaller` and `callerText` (internal/mcpserver/httplinks.go) and add the fields to `HTTPCaller` in internal/mcpserver/types.go until T018 passes
- [x] T020 [US2] Smoke assertions for the four fixture shapes in internal/smoketest/http_links_smoke_test.go

---

## Phase 5: User Story 3 - Linked callers show measured precision (P2)

**Goal**: every linked caller carries the measured precision of its label or "not measured".

**Independent Test**: a `matched` fixture caller shows 0.84 / n=19 / [0.62, 0.94]; a `possible` caller from the stand-in model shows `not_measured`.

- [x] T021 [P] [US3] Tests in internal/httplink/precision_test.go: lookup by rules + label and by model + digest + label; no entry and `N < 10` give not measured (data-model.md `PrecisionEntry.N`)
- [x] T022 [US3] `builtinPrecision` and `Precision(provenance, model, digest, label)` in internal/httplink/precision.go with the public values of research R6
- [x] T023 [US3] `measured` on linked callers in internal/mcpserver/httplinks.go and internal/mcpserver/types.go (contracts/mcp-tools.md); tests in internal/mcpserver/httplinks_test.go
- [x] T024 [P] [US3] Cross-check in bench/eval-http-oss/test_cutoff.py: parse internal/httplink/precision.go and compare with `cutoff.py`'s per-label table computed from the committed results (SC-006); add the precision-table note to bench/eval-http-oss/CUTOFF.md

---

## Phase 6: User Story 4 - Declared host map (P2)

**Goal**: an optional `http_links.members` declaration places calls in members without guessing.

**Independent Test**: with testdata/http-workspace/index-hostmap.yaml, calls built on `services.billing.base_url` are absent from `catalog-api` endpoints' `not_ruled_out`; status shows the map.

- [x] T025 [P] [US4] Config tests in internal/config/config_test.go: parse `http_links.members` (data-model.md `HTTPMemberHosts.Member`, `HTTPMemberHosts.Hosts`, `HTTPMemberHosts.ConfigKeys`), reduce URLs to hosts, reject empty entries and a host or key in two entries (contracts/config.md)
- [x] T026 [US4] `HTTPLinksConfig.Members` and validation in internal/config/config.go until T025 passes
- [x] T027 [US4] Registry checks in internal/workspace/registry.go: entry members must be workspace members; a member's own config carrying `http_links.members` fails load; tests in internal/workspace/registry_test.go
- [x] T028 [P] [US4] `HostMap` with `Place(res Resolution) (member string, ok bool)` in internal/httplink/hostmap.go: host (case-insensitive) or config key (exact) match, two members place nowhere; tests in internal/httplink/hostmap_test.go
- [x] T029 [US4] Link step: declared hosts join the workspace hosts for `ExternalHost`; a placed call's shortlist and rules use only its member's endpoints; rows carry `placed_repo`; summary records `host_map` (internal/httplink/link.go, internal/httplink/summary.go); tests in internal/httplink/link_test.go
- [x] T030 [US4] Run view and status: `host_map`, per-member `path_states`, `path_sources` in internal/workspace/httplinks_status.go, the `lens status` and `lens index-links` text forms in cmd/lens, and `host_map_declared` in the callers payload; tests in internal/workspace/httplinks_status_test.go and cmd/lens/status_test.go
- [x] T031 [US4] Fixture testdata/http-workspace/index-hostmap.yaml and the host-map smoke scenario in internal/smoketest/http_links_smoke_test.go

---

## Phase 7: Measurement (SC-001, SC-002)

- [x] T032 [P] eval-http per-case `path_state`, `path_source`, `covered`, `not_ruled_out` and totals `covered`, `not_ruled_out_median`, `not_ruled_out_p90` in internal/httpeval/run.go and internal/httpeval/report.go, using `MayReach` and the host map exactly as the answer does (research R7); tests in internal/httpeval/run_test.go
- [x] T033 [P] `--shortlist-size` on `lens eval-http candidates` and the path comment line in cmd/lens/evalhttp.go and internal/httpeval (candidates writer); test in cmd/lens/evalhttp_test.go
- [x] T034 analyze.py sections (depth recall, miss causes by path state, coverage, not-ruled-out sizes) with tests in bench/eval-http-oss/test_analyze.py; bench/eval-http-oss/index-sentry.yaml with a host map for the sentry workspace and workspaces.template.yaml pointing at it; run.sh writes the depth file
- [x] T035 Regenerate bench/eval-http-oss/results (candidates, rules) and RESULTS.md on the branch; confirm coverage is 100% of labelled link cases with an extracted endpoint
- [x] T036 Private check (maintainer machine only, nothing committed): run eval-http on ~/source/projectlens-private/acceptance-shortlist dev and held-out cases; record coverage and sizes in the kit's progress.md

---

## Phase 8: Polish & Cross-Cutting

- [x] T037 [P] docs/operations.md: callers answer parts, path state and source, measured precision, `http_links.members`, status fields, `--shortlist-size`
- [x] T038 [P] docs/internals.md: path facts in `Resolution`, catalog columns, the not-ruled-out rule and `MayReach`
- [x] T039 [P] agent/skills/use-projectlens/SKILL.md: the answer is not closed while `not_ruled_out` is non-empty; follow path sources; how to narrow with `unresolved_repo`; what `measured` means
- [x] T040 Key-set tests pinning `HTTPCaller`, `HTTPCallersPayload` and the run view in internal/mcpserver and internal/workspace
- [x] T041 Performance: index and link step on the private workspace, main vs branch (≤ +10%), and the callers answer for the largest `not_ruled_out_total` (< 200 ms); record in the PR
- [x] T042 `make build test vet`, `go vet -tags 'integration smoke' ./...`, `make smoke`; update docs/tasks.md (Active row → Recently Done) at the end

## Dependencies

- Phase 1 → Phase 2 → every story.
- US1 (Phase 3) needs T009–T010. US2 (Phase 4) needs T006 and T009. US3 (Phase 5) is independent of US1/US2 after Phase 2. US4 (Phase 6) needs T010 and touches the US1 query (`placed_repo`), so it follows US1.
- Measurement (Phase 7) needs US1 and US4. Polish last.

## Parallel examples

- Phase 2: T002 and T004 (tests) together; then T003 and T005.
- US1: T011 and T012 together.
- US3 can run beside US1 once Phase 2 is done (different files except internal/mcpserver/types.go: merge in order).
- Docs T037–T039 together.

## Implementation strategy

MVP is Phase 1–3 (the silent miss removed on the fixture). Then US2 (agent can act on the list),
US3, US4, measurement, docs. Each phase ends green (`make test`), committed with a one-line message.
