# Implementation Plan: HTTP Cross-Service Evaluation

**Branch**: `006-http-eval` | **Date**: 2026-12-07 | **Spec**: [spec.md](spec.md)

**Input**: Feature specification from `/specs/006-http-eval/spec.md`

## Summary

A hidden `lens eval-http` command that scores three deciders — a method-and-route rule matcher,
`qwen3-coder:30b` and `autotrust-jev:9b` — on labelled "which endpoint does this HTTP call reach,
or none?" cases from an indexed workspace, plus a `candidates` subcommand that writes a file to
label. A new cgo-free package `internal/httpeval` takes the file list, symbol spans and call edges
from the index, reads file text from each member's checkout (checksum-guarded), finds endpoints,
client calls and tracked URL-like configuration by pattern, expands wrappers one hop up, redacts,
shortlists 20 endpoints per caller, asks the deciders and scores the answers. Nothing is stored.
Details and reasons: [research.md](research.md).

## Technical Context

**Language/Version**: Go (module version in `go.mod`)

**Primary Dependencies**: cobra, pgx v5 (`internal/storage`), `gopkg.in/yaml.v3`, a TOML reader
already in `go.mod` if present (else values from TOML are read with a line scanner; no new
dependency), Ollama HTTP API (`/api/chat` structured outputs, `/v1/systemone`)

**Storage**: PostgreSQL, read-only: `files`, `symbols`, `edges` of each member schema; one new
read method `storage.(*DB).CallSitesInto`. No migration.

**Testing**: `go test` unit tests; `//go:build integration` with `internal/testdb` for the storage
method; `//go:build smoke` `TestSmoke_HTTPEval`; `httptest` fakes for both model deciders; live
test skipped unless `PROJECTLENS_EVAL_LIVE=1`

**Target Platform**: macOS and Linux developer machines, CI (ubuntu)

**Project Type**: CLI subcommand of `lens` + internal library package

**Performance Goals**: the rules-only run on the fixture finishes in under 5 s after indexing;
model runs are bounded by 120 s per decision (flag) and only labelled cases are asked

**Constraints**: read-only on storage and member repos; no cgo in `internal/httpeval`; no model
request unless named; redaction before any prompt or output (FR-008/009); output paths outside
member repos

**Scale/Scope**: workspaces of a few repositories and thousands of files; 50–100 labelled cases;
shortlist 20

## Constitution Check

*GATE: Must pass before Phase 0 research. Re-check after Phase 1 design.*

| Principle | Status | How |
|---|---|---|
| I. Read-only target repository | Pass | Reads files and runs `git ls-files` (scrubbed env) only; refuses output paths inside member repos |
| II. Local-first, injected providers, privacy design | Pass | Defaults to rules only (no request); model deciders constructed from flags/config and injected; privacy design = research R5–R6 + spec Story 4; no credentials handled |
| III. Typed graph | Pass (n/a) | No edges written, no new producer, no provenance change |
| IV. Test-first | Pass | Every task starts with a failing test; integration via `internal/testdb`; live test env-gated |
| V. Append-only, safe storage | Pass | No migration; member pools opened through `workspace.Open`, schema names already vetted there |
| VI. One canonical home | Pass | New CLI command documented in `docs/operations.md`; tasks row links the spec |
| VII. Simplicity | Pass | Internal package, no globals, wrapped errors; regex extraction instead of a second parser |
| VIII. Agent-facing contracts | Pass | New command and `--json` keys are additive (backward compatible); key-set test pins them ([contract](contracts/cli-eval-http.md)); skill unchanged because agents are not meant to call an experimental command |

Post-design re-check (after Phase 1): unchanged, all pass. No Complexity Tracking entries.

## Project Structure

### Documentation (this feature)

```text
specs/006-http-eval/
├── plan.md
├── research.md
├── data-model.md
├── quickstart.md
├── contracts/cli-eval-http.md
├── checklists/requirements.md
└── tasks.md             # /speckit-tasks
```

### Source Code (repository root)

```text
internal/httpeval/
├── types.go          # Ref, Endpoint, RawCall, Caller, WrapperSite, ConfigValue, FileText, SymbolSpan
├── cases.go          # Case, CaseFile, LoadCases, WriteCandidates, Sample
├── paths.go          # Normalize, ResolvePath
├── endpoints.go      # ExtractEndpoints
├── calls.go          # ExtractCalls, Snippet
├── config.go         # ReadConfig (git ls-files, key filters)
├── redact.go         # Redactor, counters
├── corpus.go         # MemberSource, Corpus, LoadCorpus (index + checkout, checksum guard)
├── wrappers.go       # BuildCallers (one hop up)
├── shortlist.go      # Shortlist, ShortlistSize
├── decider.go        # Question, Answer, LineRef, Decider, ErrUnavailable
├── rules.go          # Rules decider
├── prompt.go         # PromptMaterial
├── qwen.go           # Qwen decider
├── autotrust.go      # Autotrust decider
├── score.go          # Outcome, Score, Report, DeciderScore, Bucket, Totals
├── report.go         # WriteText, JSON shape
├── testdata/         # systemone_* recordings
└── *_test.go
internal/storage/edges.go               # + CallSitesInto
cmd/lens/evalhttp.go                    # cobra commands, path refusal, wiring
internal/smoketest/http_eval_smoke_test.go
internal/smoketest/fakeollama.go        # + request recording, /api/chat and /v1/systemone stubs
testdata/http-workspace/                # workspaces.yaml, catalog-api/, billing-api/, storefront/, cases.yaml, README.md
docs/operations.md                      # "HTTP evaluation (experimental)"
docs/tasks.md                           # row status at the end
```

**Structure Decision**: one new internal package beside the existing ones, one command file in
`cmd/lens`, one fixture workspace beside `testdata/data-workspace`, following the spec 003/004
layout.

## Complexity Tracking

None.
