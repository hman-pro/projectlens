---
description: "Task list for 008-http-eval-oracle"
---

# Tasks: HTTP Evaluation Oracle Shortlist

**Input**: design documents in `specs/008-http-eval-oracle/`: [plan.md](plan.md), [spec.md](spec.md),
[research.md](research.md), [data-model.md](data-model.md),
[contracts/cli-eval-http.md](contracts/cli-eval-http.md) and [quickstart.md](quickstart.md).

**Tests**: required. Constitution IV (test-first): each behaviour task starts from a test that fails
first. No live model in `make test`.

**Build stays green**: each phase ends with `make build test vet` passing; `lens-mcp` and `lens-tui` still
build with `CGO_ENABLED=0`.

**Generic names only**: tests use names like `catalog-api`, `billing-api`, `storefront`. Never a real company,
repository or service name.

## Format: `[ID] [P?] [Story] Description`

---

## Phase 1: Foundational (placement, blocks US1 and US2)

- [x] T001 Write failing tests in `internal/httpeval/oracle_test.go` (table-driven) for `oracleIndex` and
  `placeAnswer` covering every row of data-model.md "Placement": answer at index 3 → same slice contents,
  `placed` false; answer at index 18 of 20 → at `oracleIndex(caller, 15)`, size 20, others in relative
  order; absent from a full list → lowest-ranked dropped, answer at `oracleIndex(caller, 15)`, size 20;
  absent from a list of 10 → at `oracleIndex(caller, 11)`, size 11; absent from an empty list → index 0,
  size 1. Use fixed caller ids with indexes precomputed by hand in the test (at least one not 0, and two
  different callers at different indexes); a candidate sharing the answer's id but a different handler
  counts as listed (FR-005); the input slice is never modified; two calls give equal results (SC-004).
  Spec FR-003..FR-006.
- [x] T002 Implement `internal/httpeval/oracle.go` to pass T001: `OracleSlots = 15` (comment: smallest
  option limit 16 minus "none", research R2), `oracleIndex` (FNV-32a, research R1), `placeAnswer` per
  plan.md "New file".
- [x] T003 [P] Add the option-limit guard to `internal/httpeval/autotrust_test.go`: `optionLimit` of every
  model named in its switch (`autotrust-jev`, `nimble`, `tev1`) and of an unknown model, plus
  `autotrustDefaultLimit`, are ≥ `OracleSlots+1`; a comment in `optionLimit` says to add new models to the
  guard (FR-012).

**Checkpoint**: `make test vet` green.

## Phase 2: User Story 1 — measure a decider with retrieval held out (P1) 🎯 MVP

**Goal**: `--oracle` gives every decider the oracle shortlist while recall stays retrieval's.
**Independent test**: quickstart §1 bullets 2 and 4, §2.

- [x] T004 [US1] Write failing tests in `internal/httpeval/run_test.go` with a recording decider (records
  each Question's candidate ids): (a) `RunInput.Oracle` true on a corpus where one link case's answer is
  not on its shortlist (use enough endpoints that the shortlist is full, or a fixture where retrieval ranks
  the answer ≥ 15) → the rules decider and the recording decider both see the answer within the first 15;
  `ShortlistRecall` equals the same run without `Oracle`; (b) a case whose answer is already at 0–14 gets
  identical candidates with and without `Oracle`; (c) a `none` case and a stale case are unchanged;
  (d) with `Oracle`, two live cases for one caller with different expects → `Assemble` returns an error
  naming the caller and the recording decider was never called; the same file without `Oracle` runs;
  the same caller twice with the same expect runs (FR-007..FR-009, FR-011, SC-001..SC-003).
- [x] T005 [US1] Implement in `internal/httpeval/run.go` and `oracle.go`: `RunInput.Oracle`, `extractAll`
  also returning the first extracted endpoint per id, `oracleConflicts` (live cases only: caller extracted,
  expect extracted or `none`), the real shortlist kept in `CallerInfo.Shortlist` and the placed one in the
  Question, a placed counter, so T004 passes.
- [x] T006 [US1] Write failing tests in `cmd/lens/evalhttp_test.go`: `--oracle` exists on `eval-http` with
  default `false`; `eval-http candidates --out x --oracle` fails with an unknown-flag error (FR-001).
  Implement the flag in `cmd/lens/evalhttp.go`, passed as `RunInput.Oracle`.

**Checkpoint**: `make build test vet` green.

## Phase 3: User Story 2 — read an oracle report (P2)

**Goal**: the report says it is an oracle run and how many answers were placed.
**Independent test**: quickstart §1 bullet 3, §2.

- [x] T007 [US2] Write failing tests in `internal/httpeval/report_test.go` and `run_test.go`: the JSON totals
  key-set test includes data-model.md "Oracle totals" `Oracle` (`oracle`) and `OraclePlaced`
  (`oracle_placed`), always present; a non-oracle report has `false`/`0`; an oracle run from T004's
  fixture has `oracle: true` and the expected `oracle_placed`; the text report has the
  `Oracle shortlist: N answers placed ...` line from contracts/cli-eval-http.md right after the `Cases:`
  line only when `Oracle`, and a non-oracle text report is byte-identical to today's (FR-002, FR-010,
  FR-011).
- [x] T008 [US2] Implement `Totals.Oracle` and `Totals.OraclePlaced` in `internal/httpeval/score.go` (set by
  `Assemble` after `Score`), the JSON keys and the text line in `internal/httpeval/report.go`, so T007
  passes.
- [x] T009 [US2] Extend `internal/smoketest/http_eval_smoke_test.go` `TestSmoke_HTTPEval`: run the fixture
  once more with `--oracle --json`; `oracle` true, `shortlist_recall` equal to the normal run's, exit 0
  (plumbing end to end, SC-003).

**Checkpoint**: `make build test vet` and `make smoke` green.

## Phase 4: Polish & cross-cutting

- [x] T010 [P] Update `docs/operations.md` HTTP evaluation section: the `--oracle` flag, the two totals keys,
  the text line, how to read a normal/oracle pair (difference = retrieval's misses), the refusal of
  conflicting cases; link the 008 contract.
- [x] T011 [P] Update `docs/tasks.md`: the spec 008 row is done in this PR (the benchmark package now
  depends on nothing unbuilt).
- [ ] T012 Run `make build test vet`, `make smoke`, `go vet -tags smoke ./...`, `go vet -tags integration
  ./...`, `CGO_ENABLED=0 go build ./cmd/lens-mcp ./cmd/lens-tui`; then opt-in quickstart §4 on the public
  benchmark's eShop workspace with `rules`: `oracle_placed` matches the links retrieval missed or ranked
  15–19, `shortlist_recall` equal in both runs (record in the PR).

## Dependencies

- Phase 1 blocks Phases 2 and 3. T005 needs T002; T008 needs T005 (the placed counter); T009 needs T006
  and T008.
- T003, T010, T011 touch separate files.

## Parallel opportunities

- T003 with T001/T002; T010 with T011.

## Implementation strategy

MVP is US1: deciders are measured with retrieval held out. US2 makes the report say so. Polish documents
it and checks the counts on real data.
