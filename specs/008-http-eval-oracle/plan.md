# Implementation Plan: HTTP Evaluation Oracle Shortlist

**Branch**: `008-http-eval-oracle` | **Date**: 2026-12-08 | **Spec**: [spec.md](spec.md)

**Input**: Feature specification from `/specs/008-http-eval-oracle/spec.md`

## Summary

`lens eval-http --oracle` guarantees each live endpoint case's expected endpoint is within the first 15
candidates every decider sees. Answers retrieval already ranked 0–14 stay in place; others are moved or
added at an index derived from an FNV-32a hash of the caller id ([research](research.md#r1)). Scoring keeps
retrieval's own shortlist for `shortlist_recall`; the JSON totals gain `oracle` and `oracle_placed`.

## Technical Context

**Language/Version**: Go 1.25 (repo `go.mod`)

**Primary Dependencies**: standard library only (`hash/fnv`); cobra flags in `cmd/lens`

**Storage**: N/A (eval-http writes nothing to ProjectLens storage, spec 006 FR-022)

**Testing**: `go test` unit tests (table-driven placement, run tests with recording deciders, key-set test,
flag tests); the existing `testdata/http-workspace` smoke and integration tests without the flag

**Target Platform**: macOS/Linux CLI (`lens`)

**Project Type**: CLI (hidden experimental command)

**Performance Goals**: no extra model requests; placement is O(shortlist) per caller

**Constraints**: without `--oracle`, requests and text report byte-identical (FR-002); deterministic on every
host (SC-004); no new cgo (package `httpeval` is cgo-free)

**Scale/Scope**: a few hundred cases per workspace

## Constitution Check

*GATE: Must pass before Phase 0 research. Re-check after Phase 1 design.*

| Principle | Check | Status |
|---|---|---|
| I. Read-only target | Placement reorders an in-memory candidate list; nothing is written to members | Pass |
| II. Local-first, privacy | No new egress; a placed endpoint is one of the workspace's own already-redacted endpoints | Pass |
| III. Typed graph | No graph change | N/A |
| IV. Test-first | Every FR gets a failing test first (tasks order tests before code) | Pass |
| V. Storage | No storage | N/A |
| VI. One home per topic | `docs/operations.md` HTTP evaluation section owns the flag and keys; contract copied to this spec | Pass |
| VII. Simplicity | One pure placement function; no global state; one new `RunInput` field | Pass |
| VIII. Agent-facing contracts | New flag and two always-present JSON keys are additive; key-set test updated; operations.md in the same PR | Pass |

Post-design re-check (after Phase 1): unchanged, all Pass. No Complexity Tracking entries.

## Design

### New file `internal/httpeval/oracle.go`

- `OracleSlots = 15` with a comment tying it to the smallest option limit (FR-003).
- `oracleIndex(callerID string, slots int) int`: `fnv.New32a` over the caller id, `% slots`.
- `placeAnswer(cands []Endpoint, want Endpoint, callerID string) (out []Endpoint, placed bool)`, pure:
  - `i` = first index whose `ID()` equals `want.ID()` (FR-005). `0 ≤ i < 15` → return `cands` unchanged,
    false.
  - Otherwise build `rest` = `cands` without index `i` (when `i ≥ 15`), or `cands` with its last element
    dropped when it already holds `ShortlistSize` (when absent).
  - `slots = min(OracleSlots, len(rest)+1)`; insert `want` at `oracleIndex(callerID, slots)` into a fresh
    slice (never aliasing `cands`); return true.
  - One formula covers both moved (len(rest) ≥ 15 → 15 slots) and added cases (FR-004).

### `run.go` (`Assemble`)

- `RunInput.Oracle bool`.
- `extractAll` also returns `firstEP map[string]Endpoint` (first extracted endpoint per id; `epSpans`
  keeps its last-wins behaviour, unchanged).
- With `Oracle`, before any question is built: `oracleConflicts(cases, liveCallers, epSpans)` refuses a
  caller named by two live cases (caller extracted; expect extracted or `none`) with different expects:
  `eval-http: --oracle: caller %s has cases expecting both %s and %s` (FR-008). Returned as an error →
  `Evaluate` → exit 1, before `decideAll`, so no model request.
- For each named caller: `real := Shortlist(...)`; `info.Shortlist` = ids of `real` (recall stays
  retrieval's, FR-011); with `Oracle` and an endpoint expectation, `cands, placed = placeAnswer(real,
  firstEP[expect], id)`, counting placed; the Question gets `cands` (FR-009).
- After `Score`: `rep.Totals.Oracle = in.Oracle`, `rep.Totals.OraclePlaced = placed`.

### `score.go` / `report.go`

- `Totals` gains `Oracle bool`, `OraclePlaced int`; JSON totals keys `oracle`, `oracle_placed`, always
  present (FR-010).
- Text: after the `Cases:` line, only when `Oracle`:
  `Oracle shortlist: N answers placed in the first 15 candidates (shortlist recall is retrieval's own)`.

### CLI (`cmd/lens/evalhttp.go`)

- `--oracle` bool on the run command only, passed as `RunInput.Oracle`. `candidates` unchanged, so cobra
  rejects `--oracle` there (FR-001).

### Guard (`autotrust_test.go`)

- Every model in the `optionLimit` switch and `autotrustDefaultLimit` ≥ `OracleSlots+1` (FR-012). The test
  lists the known model names explicitly; a new case in the switch must be added to it (comment in both).

## Project Structure

### Documentation (this feature)

```text
specs/008-http-eval-oracle/
├── spec.md
├── plan.md              # this file
├── research.md          # R1–R3
├── data-model.md        # placement, oracle totals
├── quickstart.md        # validation runs
├── contracts/
│   └── cli-eval-http.md # spec 007 contract, extended
└── tasks.md             # /speckit-tasks
```

### Source Code (repository root)

```text
internal/httpeval/
├── oracle.go / oracle_test.go     # new: OracleSlots, oracleIndex, placeAnswer, oracleConflicts
├── run.go / run_test.go           # RunInput.Oracle, firstEP, real vs oracle shortlist, placed count
├── score.go                       # Totals.Oracle, Totals.OraclePlaced
├── report.go / report_test.go     # JSON keys, text line, key-set test
└── autotrust_test.go              # option-limit guard
cmd/lens/
├── evalhttp.go / evalhttp_test.go # --oracle flag; candidates rejects it
docs/operations.md                 # HTTP evaluation: --oracle, keys, how to read an oracle run
docs/tasks.md                      # spec 008 row → done in this PR
```

**Structure Decision**: all logic stays in `internal/httpeval`; placement is a pure function so the rows
retrieval rarely produces (short list, missing answer) are tested directly.

## Complexity Tracking

None.
