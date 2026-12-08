---
description: "Task list for 007-http-eval-input-fit"
---

# Tasks: HTTP Evaluation Input Fitting

**Input**: design documents in `specs/007-http-eval-input-fit/`: [plan.md](plan.md), [spec.md](spec.md),
[research.md](research.md), [data-model.md](data-model.md),
[contracts/cli-eval-http.md](contracts/cli-eval-http.md) and [quickstart.md](quickstart.md).

**Tests**: required. Constitution IV (test-first): each behaviour task starts from a test that fails
first. Model tests use `httptest` fakes that record every request body; no live model in `make test`.

**Build stays green**: each phase ends with `make build test vet` passing; `lens-mcp` and `lens-tui` still
build with `CGO_ENABLED=0`.

**Generic names only**: tests use names like `catalog-api`, `billing-api`, `storefront`. Never a real company,
repository or service name.

## Format: `[ID] [P?] [Story] Description`

---

## Phase 1: Setup

- [x] T001 (controller) Save nimble's real size rejections as fixtures (research R5):
  `internal/httpeval/testdata/systemone_token_limit_response.json` (HTTP 400, en dash in `1–8192`) and
  `systemone_body_limit_response.json` (HTTP 413).

## Phase 2: Foundational (fit primitives, blocks US1 and US2)

- [x] T002 Write failing tests in `internal/httpeval/fit_test.go` for: `estimateTokens` (ceil of bytes/2.5,
  research R1); `relatedness` (distinct shared segments, len ≥ 3, common segments ignored per research R4,
  wrapper fields counted, segments via existing `nameSegments`); `dropOrder` (relatedness ascending, then
  index descending; data-model.md "Fit result" drop order); `fitConfig` (fits → same Question value and
  result none; over → smallest k dropped, kept values in original order, result trimmed; zero-config still
  over → result too large; caller, wrapper and candidates never change; kept values are a subset of the
  input values, unchanged (FR-014); two calls on the same question give equal results (SC-004)) — spec
  FR-003..FR-006.
- [x] T003 Implement `internal/httpeval/fit.go` to pass T002: `bytesPerToken`, `estimateTokens`,
  `commonSegments`, `relatedness`, `dropOrder`, `fitConfig` (binary search on k), `fitResult`,
  `FitStats` (data-model.md "Fit stats": asked, fitted, refitted, too_large; atomic counters) and the
  printable reasons `question too large for the model`, `prompt may have been cut` (use the existing
  `reasonf` pattern).
- [x] T004 Write failing tests in `internal/httpeval/modelhttp_test.go`: `modelCall.post` returns an error
  satisfying `errors.As(err, *sizeRejected)` with Measured/Limit for the T001 400 fixture (12157 / 8192) and
  for a 413 (Measured = request bytes, Limit = 65536); any other 400 stays a plain `status 400` reason; the
  printable reason for both size rejections is `status 400` / `status 413` as today (research R5).
- [x] T005 Implement `sizeRejected` in `internal/httpeval/modelhttp.go` to pass T004 (regex
  `has (\d+) tokens; expected 1[–-](\d+)`).

**Checkpoint**: `make test vet` green.

## Phase 3: User Story 1 — a large workspace gets answers (P1) 🎯 MVP

**Goal**: `autotrust` fits each question to its input limit, retries once on a size rejection, and reports
counts. **Independent test**: quickstart §1 bullets 1–4 and §2.

- [x] T006 [US1] Write failing tests in `internal/httpeval/autotrust_test.go` with an httptest server that
  records bodies: (a) a question under the limit produces a body byte-identical to today's (golden from the
  current code before the change; spec SC-002); (b) with `InputTokens` small, the body keeps only the related
  config values in original order and its estimate and byte length are within both limits (FR-005, SC-003);
  (c) a question over the limit with zero config → `Answer.Err` reason `question too large for the model`,
  zero requests, `TooLarge` 1 (FR-006); (d) server answers the 400 fixture once then OK → exactly two
  requests, second smaller, `Refitted` 1, answer OK (FR-007); (e) 413 twice → error with reason `question too large for the model`, `TooLarge` 1, exactly two
  requests; (f) the option cap applies before fitting (FR-003); (g) `inputTokenLimit("nimble:9b")` 8192,
  unknown model 8192, `InputTokens` > 0 overrides (FR-002; data-model.md "Input limit" tokens/bytes).
- [x] T007 [US1] Implement in `internal/httpeval/autotrust.go`: `inputTokenLimit`, `systemoneBodyLimit`,
  `Autotrust.InputTokens`, body built by a helper, fitting via `fitConfig` with the plan's `fits` predicate,
  one refit on `sizeRejected` with the research R5 target, `FitStats` counting, so T006 passes.
- [ ] T008 [US1] Write failing tests in `internal/httpeval/report_test.go` and `run_test.go`: the JSON decider
  object has `model`, `option_limit`, `input_limit_tokens`, `input_limit_bytes`, `num_ctx`, `fitted`,
  `refitted`, `too_large`, `capped` (key-set test extended; rules decider `""` and zeros; data-model.md "Run
  settings"); the text report shows a settings line per model decider and a fit line when any count is
  non-zero; rules and shortlist receive the full config when a model decider fits (FR-009, FR-012).
- [ ] T009 [US1] Implement `DeciderSettings` + `settingsReporter` in `internal/httpeval/decider.go`, collect
  them in `internal/httpeval/run.go` (`Run`), render in `internal/httpeval/report.go`; add
  `Settings()` to `Autotrust` (model, option limit, input limits, counts incl. capped) so T008 passes.
- [ ] T010 [US1] Write failing tests in `cmd/lens/evalhttp_test.go`: `--autotrust-input-limit` reaches the
  decider; `0` and negative values exit 1 naming the flag (data-model.md "Input limit" validation); the stderr fit line format from
  contracts/cli-eval-http.md appears only when a count is non-zero.
- [ ] T011 [US1] Implement the flag, validation and stderr line in `cmd/lens/evalhttp.go` so T010 passes.

**Checkpoint**: `make build test vet` green; quickstart §2 works against a local Ollama when available.

## Phase 4: User Story 2 — same answers on any machine (P2)

**Goal**: `qwen` pins `num_ctx`, fits to `num_ctx − 1024`, and flags a cut prompt. **Independent test**:
quickstart §1 bullet 5 and §3.

- [ ] T012 [P] [US2] Write failing tests in `internal/httpeval/qwen_test.go` with a recording httptest server:
  every body has `options.num_ctx` = `NumCtx` (default 32768 when built from the flag); a question under the
  limit is otherwise byte-identical to today's body; with a small `NumCtx` the config is trimmed (estimate
  covers system prompt, question and format schema); a reply with `prompt_eval_count ≥ NumCtx − 1024` →
  `Answer.Err` reason `prompt may have been cut`; `Settings()` reports model, `input_limit_tokens`
  `NumCtx − 1024`, `num_ctx`, `option_limit` 0, counts (FR-008, FR-011, FR-012; data-model.md "Input limit").
- [ ] T013 [US2] Implement `NumCtx`, `qwenReplyReserve`, fitting, the prompt-cut check and `Settings()` in
  `internal/httpeval/qwen.go` so T012 passes.
- [ ] T014 [US2] Write failing tests in `cmd/lens/evalhttp_test.go`: `--qwen-num-ctx` default 32768 reaches the
  decider; `1024`, `512`, `0` exit 1 naming the flag (data-model.md "Input limit" validation). Implement in `cmd/lens/evalhttp.go`.

**Checkpoint**: `make build test vet` green.

## Phase 5: Polish & cross-cutting

- [ ] T015 [P] Update `docs/operations.md` HTTP evaluation section: the two flags, input limits next to the
  "Option limit" paragraph, the common-segment list (research R4), new JSON keys, the stderr fit line and the
  two new error reasons; link the 007 contract.
- [ ] T016 [P] Mark `specs/006-http-eval/spec.md` FR-013 and FR-014 "amended by spec 007 (FR-010)" and update
  `docs/tasks.md`: spec 007 row (input fitting, done in this PR) and a Planned row for
  spec 008 (oracle shortlist `--oracle`, depends on nothing; the public benchmark package depends on 007 and
  008).
- [ ] T017 Run `make build test vet`, `make smoke` (SC-002 on the fixture), `CGO_ENABLED=0 go build
  ./cmd/lens-mcp ./cmd/lens-tui`; then SC-001 opt-in: `nimble:9b` on the public benchmark's Airflow workspace
  shows no `status 400`/`status 413` errors (record the result in the PR).

## Dependencies

- Phase 2 blocks Phases 3 and 4. US1 (T006–T011) and US2 (T012–T014) touch different decider files; both
  touch `cmd/lens/evalhttp.go` and `report.go`, so run them in order (US1 first).
- T009's interface is used by T013.

## Parallel opportunities

- T002/T004 (different test files), T012 with US1's report work, T015/T016.

## Implementation strategy

MVP is US1: it removes every size rejection on large workspaces. US2 makes the numbers host-independent.
Polish documents both and checks SC-001 on real data.
