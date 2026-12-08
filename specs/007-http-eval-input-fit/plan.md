# Implementation Plan: HTTP Evaluation Input Fitting

**Branch**: `007-http-eval-input-fit` | **Date**: 2026-12-08 | **Spec**: [spec.md](spec.md)

**Input**: Feature specification from `/specs/007-http-eval-input-fit/spec.md`

## Summary

`lens eval-http` sends model deciders questions that can exceed what the model accepts. Each model
decider gets an input limit and fits its own question before sending: unchanged when it fits; otherwise
configuration values are dropped, least related to the call first, until a fixed-ratio size estimate
(2.5 bytes per token, measured in [research](research.md#r1)) is within the limit. `autotrust` retries
once after a size rejection; `qwen` pins `num_ctx` (default 32768) and treats a reply whose prompt count
reaches the limit as a cut prompt. The JSON report gains per-decider run settings and fit counts.

## Technical Context

**Language/Version**: Go 1.25 (repo `go.mod`)

**Primary Dependencies**: standard library only (`net/http`, `encoding/json`); cobra flags in `cmd/lens`

**Storage**: N/A (eval-http writes nothing to ProjectLens storage, spec 006 FR-022)

**Testing**: `go test` unit tests with `httptest` servers; the existing `testdata/http-workspace` integration
test (`//go:build integration`, `internal/testdb`)

**Target Platform**: macOS/Linux CLI (`lens`)

**Project Type**: CLI (hidden experimental command)

**Performance Goals**: fitting adds no model requests for questions that fit; at most one extra request per
size-rejected question (FR-007)

**Constraints**: requests byte-identical to spec 006 when a question fits (SC-002); deterministic across
hosts (SC-004); no new cgo (package `httpeval` is cgo-free today)

**Scale/Scope**: questions up to a few hundred configuration values (Apache Airflow members)

## Constitution Check

*GATE: Must pass before Phase 0 research. Re-check after Phase 1 design.*

| Principle | Check | Status |
|---|---|---|
| I. Read-only target | Fitting only removes values from an in-memory question; nothing is written to members | Pass |
| II. Local-first, privacy | Model endpoints unchanged (spec 006 FR-016); fitting sends a subset of already-redacted values (FR-014), never more | Pass |
| III. Typed graph | No graph change | N/A |
| IV. Test-first | Every FR gets a failing test first (tasks order tests before code) | Pass |
| V. Storage | No storage | N/A |
| VI. One home per topic | `docs/operations.md` HTTP evaluation section owns flags, keys and the stop list; contract copied to this spec | Pass |
| VII. Simplicity | No global state: limits and counters live on the decider values; errors wrapped | Pass |
| VIII. Agent-facing contracts | New flags and JSON keys are additive; key-set test updated; operations.md in the same PR | Pass |

Post-design re-check (after Phase 1): unchanged, all Pass. No Complexity Tracking entries.

## Design

### Where fitting lives (research R3)

Each model decider fits its own question in `Decide`, because only it knows its limit and its request
shape. `Assemble` keeps building one `Question` with the full config, which the shortlist and the rules
decider use unchanged (FR-009).

### New file `internal/httpeval/fit.go`

- `bytesPerToken = 2.5`; `estimateTokens(n int) int` rounds `n/2.5` up.
- `commonSegments`: fixed set of segments that do not count for relatedness (R4).
- `relatedness(c Caller, key string) int`: distinct `nameSegments(key)` (len ≥ 3, not common) found in the
  segment set of `c.URLExpr`, `c.Symbol`, `c.Snippet` and, with a wrapper, its `URLExpr`, `Param`,
  `Symbol`, `Snippet`. `nameSegments` (calls.go) already splits camelCase, snake, kebab and dots and folds
  case.
- `dropOrder(c, cfg) []int`: indices sorted by relatedness ascending, then index descending.
- `fitConfig(q Question, fits func(Question) bool) (Question, fitResult)`: if `fits(q)`, returns `q`
  unchanged (`fitNone`). Otherwise finds the smallest k such that dropping the first k indices of
  `dropOrder` fits (binary search; size shrinks monotonically with k), keeps the rest in original order
  (`fitTrimmed`); if k = len(cfg) does not fit, `fitTooLarge`.
- `FitStats{Asked, Fitted, Refitted, TooLarge int}` with atomic counters on each model decider.
- `errTooLarge` reason "question too large for the model"; `errPromptCut` reason "prompt may have been cut".

### autotrust (`autotrust.go`)

- `inputTokenLimit(model)`: per-model table (`nimble` 8192), default 8192 (spec clarification);
  `Autotrust.InputTokens` overrides when > 0 (flag `--autotrust-input-limit`).
- `systemoneBodyLimit = 64 << 10` bytes (route limit, any model).
- Order: option cap (existing) → build body via a helper `autotrustBody(q)` → `fits` = estimated tokens of
  the text the model reads (state + instructions + criteria keys and values) ≤ token limit AND
  `len(json.Marshal(body))` ≤ body limit → `fitConfig`.
- Size rejection (R5): `modelCall.post` returns a `*sizeRejected{Measured, Limit int}` (wrapped in the
  printable reason error) for 413 (measured = body bytes sent, limit = 65536) and for a 400 whose body
  matches `has (\d+) tokens; expected 1[–-](\d+)`. On it, `Decide` refits once with a scaled token limit
  `floor(estimate(question) × Limit / Measured × 0.9)` for a 400, or a byte limit
  `floor(min(len(body), 65536) × 0.9)` for a 413 (the server reports no size of its own); a refit that is not
  strictly smaller than the rejected request is too large without a second request,
  counts `Refitted`, and sends once more. A second size rejection or a refit that cannot fit →
  `errTooLarge`, counted `TooLarge`. Latency covers both requests (it is measured around `Decide`).

### qwen (`qwen.go`)

- `Qwen.NumCtx` (default 32768 from the flag) sent as `options.num_ctx` on every request (FR-011).
- `qwenReplyReserve = 1024` tokens (R2). Limit = `NumCtx − 1024`.
- `fits` = `estimateTokens(len(qwenSystem) + len(PromptMaterial(q)) + len(json(format)))` ≤ limit.
- After the reply, read `prompt_eval_count`; if ≥ `NumCtx − 1024` → `errPromptCut` (FR-008).
- Ollama chat does not reject for size, so qwen has no retry path; `Refitted` stays 0.

### Report (`report.go`, `run.go`) and CLI (`cmd/lens/evalhttp.go`)

- Optional decider interface `settingsReporter { Settings() DeciderSettings }` with `Model`, `OptionLimit`,
  `InputTokens`, `InputBytes`, `NumCtx`, and `FitStats` + capped count. `Run` reads it after the run.
- JSON per decider (additive): `model`, `option_limit`, `input_limit_tokens`, `input_limit_bytes`,
  `num_ctx`, `fitted`, `refitted`, `too_large`, `capped`. Rules: `""` and zeros. Contract:
  [contracts/cli-eval-http.md](contracts/cli-eval-http.md).
- Text report: one settings line per model decider and one fit line when any count is non-zero.
- stderr: one line per decider with a non-zero fit count, next to the existing cap line:
  `autotrust: fitted 83 of 83 questions to the input limit (8192 tokens, 65536 bytes); refitted 2; too large 0`.
- Flags: `--qwen-num-ctx` (int, default 32768; ≤ 1024 → exit 1 naming the flag) and
  `--autotrust-input-limit` (int tokens; when set it must be > 0, else exit 1; unset → model table).

## Project Structure

### Documentation (this feature)

```text
specs/007-http-eval-input-fit/
├── spec.md
├── plan.md              # this file
├── research.md          # R1–R6
├── data-model.md        # input limit, fit result, run settings
├── quickstart.md        # validation runs
├── contracts/
│   └── cli-eval-http.md # spec 006 contract, extended
└── tasks.md             # /speckit-tasks
```

### Source Code (repository root)

```text
internal/httpeval/
├── fit.go / fit_test.go          # new: estimate, relatedness, drop order, fitConfig, stats
├── autotrust.go / _test.go       # input limit table, fitting, size-rejection retry
├── qwen.go / _test.go            # num_ctx, fitting, prompt-cut check
├── modelhttp.go / _test.go       # sizeRejected error from 413 / token-limit 400
├── decider.go                    # DeciderSettings, settingsReporter
├── report.go / _test.go          # new JSON keys, text lines, key-set test
└── run.go / run_test.go          # collect settings; full config still to shortlist and rules
cmd/lens/
├── evalhttp.go / evalhttp_test.go  # flags, validation, stderr fit line
docs/operations.md                  # HTTP evaluation: flags, keys, input limits, common segments
docs/tasks.md                       # spec 007 row; spec 008 (oracle) Planned row
```

**Structure Decision**: all logic stays in `internal/httpeval`, beside the code it changes; no new package.

## Complexity Tracking

None.
