---
description: "Task list for 006-http-eval"
---

# Tasks: HTTP Cross-Service Evaluation

**Input**: design documents in `specs/006-http-eval/`: [plan.md](plan.md), [spec.md](spec.md),
[research.md](research.md), [data-model.md](data-model.md),
[contracts/cli-eval-http.md](contracts/cli-eval-http.md) and [quickstart.md](quickstart.md).

**Tests**: required. Constitution IV (test-first): each behaviour task starts from a test that
fails first. Integration tests use `//go:build integration` and `internal/testdb`; the end-to-end
check is `make smoke`. Model tests use `httptest` fakes; live runs only with
`PROJECTLENS_EVAL_LIVE=1`.

**Build stays green**: each phase ends with `make build test vet` passing; `lens-mcp` and
`lens-tui` still build with `CGO_ENABLED=0`; `internal/httpeval` imports no cgo package.

**Read-only**: no task writes to ProjectLens storage or a member repository.

**Generic names only**: fixture and tests use names like `catalog-api`, `billing-api`,
`storefront`, `orders`, `invoices`, `items`. Never a real company, repository or service name.

## Format: `[ID] [P?] [Story] Description`

---

## Phase 1: Setup

- [ ] T001 (controller, not a subagent) Record a real `choice` exchange with `autotrust-jev:9b` on
  Ollama's `/v1/systemone` (research R8): pull the model on the borrowed GPU host through
  `local/gpu-tunnel up` (fallback: the local Ollama), send one question with three options and a
  short `state`, and save `internal/httpeval/testdata/systemone_choice_request.json`,
  `systemone_choice_response.json`, `systemone_error_response.json` (bad question type) and
  `systemone_NOTES.md` (where per-option probabilities sit). If neither host can serve it, write
  `systemone_NOTES.md` saying so, build T024 against the documented shape only, and report it; it
  is not a merge blocker (spec Clarifications).
- [ ] T002 [P] Create the fixture `testdata/http-workspace/` per research R10 and spec FR-024:
  `workspaces.yaml` (workspace `http-demo`, members `catalog-api` Go, `billing-api` C#,
  `storefront` Python), small real-looking sources, `storefront/config.yaml` with
  `services.billing.base_url`, `services.billing.api_key` (secret, must never print) and
  `services.catalog.url` holding `http://user:pass@catalog-api:8080/v1?token=abc123`, a C#
  `appsettings.json` with a base address, a `README.md` table of each scenario and its expected
  rules outcome, and `cases.yaml` (format: [contract](contracts/cli-eval-http.md#cases-file-yaml-input))
  covering: `direct`, `wrapper`, `wrapper-chain`, `config`, `missing-config`, `lookalike`,
  `top-level` (C# `MapGet` in `Program.cs`), `external`, `prefix`.

---

## Phase 2: Foundational (blocks every story)

- [ ] T003 Core types in `internal/httpeval/types.go` and `decider.go` per data-model.md
  (`FileText`, `SymbolSpan` with `Enclosing`, `ConfigValue`, `CallSite`, `Ref.ID`, `Endpoint`,
  `RawCall`, `WrapperSite`, `Caller`, `Question`, `Answer`, `LineRef`, `Decider`,
  `ErrUnavailable`); test `TestRefID` and `TestEnclosingInnermost` first.
- [ ] T004 [P] `Normalize` in `internal/httpeval/paths.go` per data-model.md § Candidates
  (`Endpoint.Norm`); table test `TestNormalize` first, covering every parameter form, scheme+host,
  query, trailing slash, `/`.
- [ ] T005 [P] `ExtractEndpoints(f FileText) []Endpoint` in `internal/httpeval/endpoints.go` per
  research R3 (data-model.md `Endpoint.Method`, `Endpoint.Handler`); test
  `TestExtractEndpoints` first with per-language inline sources incl. a multi-line decorator, a C#
  class `[Route("api/[controller]")]` + `[HttpGet("{id}/items")]`, a top-level `MapPost`, Go 1.22
  `"GET /y/{id}"`, chi and gorilla forms; `Line` = line of the path literal.
- [ ] T006 [P] `ExtractCalls(f FileText) []RawCall` and `Snippet(f FileText, line int) string`
  (±20 lines clipped to the enclosing symbol, or the file for top-level) in
  `internal/httpeval/calls.go` per research R3; tests first: f-string, C# interpolation,
  concatenation, multi-line call, `HttpRequestMessage(HttpMethod.Delete, url)`,
  `http.NewRequestWithContext(ctx, http.MethodPut, ...)`, snippet clipping.
- [ ] T007 [P] `storage.(*DB).CallSitesInto(ctx, ids []int64) ([]CallEdgeRow, error)` in
  `internal/storage/edges.go` per research R4 (any provenance and class, `properties.line`);
  integration test `TestCallSitesInto` (`//go:build integration`, `internal/testdb`) first, with a
  `callgraph` edge and an `ambiguous` syntax edge, both returned with lines.
- [ ] T008 `ReadConfig(ctx, member, root string) ([]ConfigValue, int, error)` (values, dropped
  count) in `internal/httpeval/config.go` per research R5 (data-model.md `ConfigValue`); test
  first on a temp git repo: keeps the tracked `base_url` with file and line, drops `api_key` and
  `ConnectionStrings.Password`, ignores an untracked `local.yaml` and any `.env`, ignores
  `vendor/`, returns no values and no error for a non-git directory.
- [ ] T009 `Redactor` in `internal/httpeval/redact.go` per research R6: `URL(s string) string`
  (drop userinfo and query; counts), `Excerpt(s string) string` (private-key blocks, `Bearer`,
  JWT-shaped, quoted 32+ base64/hex → `[REDACTED]`; counts), `Counts()`; tests first with each
  kind and a negative case (an ordinary 20-char literal is kept).
- [ ] T010 `MemberSource`, `Corpus`, `LoadCorpus(ctx, members []MemberSource, red *Redactor)` in
  `internal/httpeval/corpus.go` per research R2 and R9 (data-model.md `FileText`): skip
  test/generated files, read checkout text, skip and count checksum mismatches and missing files,
  load spans per file, read config through T008 and pass values through T009; `CallersOf`
  backed by T007. Integration test `TestLoadCorpus` first (scratch schema with two files, one
  edited on disk after "indexing" → counted as changed, one deleted → counted as missing;
  a member with no HTTP code loads with no error and contributes nothing).
- [ ] T011 `BuildCallers(c *Corpus, raw []RawCall) []Caller` in `internal/httpeval/wrappers.go`
  per research R4 (data-model.md `Caller.Wrapper`, `WrapperSite.Param`); unit test
  `TestBuildCallersWrapper` first with an in-memory corpus: two call sites → two callers with the
  bound argument (positional and keyword), no-parameter call → one caller, wrapper without call
  sites → one caller, line 0 → first `name(` in the caller span; parameter parsing for Python,
  C# and Go signatures.
- [ ] T012 `Shortlist(c Caller, cfg []ConfigValue, all []Endpoint) []Endpoint` and
  `ShortlistSize = 20` in `internal/httpeval/shortlist.go` per research R7; test first: method
  agreement first, segment overlap within, mismatched methods only as filler, never more than 20,
  own member included, stable order.
- [ ] T013 `Case`, `CaseFile`, `LoadCases(path) (CaseFile, error)` in
  `internal/httpeval/cases.go` per data-model.md § Labels (`Case.Expect`, `CaseFile.Seed`); tests
  first: round-trip, `none` kept, empty `expect` → error naming the caller.

**Checkpoint**: `make build test vet` green.

---

## Phase 3: User Story 1 — Score the rule matcher (P1) 🎯 MVP

**Independent test**: index the fixture, run `lens eval-http --cases testdata/http-workspace/cases.yaml`;
outcomes match the fixture README.

- [ ] T014 [US1] `ResolvePath(c Caller, cfg []ConfigValue) (string, bool)` in
  `internal/httpeval/paths.go` and `Rules` in `internal/httpeval/rules.go` per research R8; tests
  first: f-string, C# interpolation, `+` concatenation, config base URL + suffix, unresolvable;
  unique match → id, lookalike tie → `none`, external host → `none`, `Probs` nil.
- [ ] T015 [US1] `Score(...)` and `Report`/`DeciderScore`/`Bucket`/`Totals` in
  `internal/httpeval/score.go` per data-model.md § Scoring (`DeciderScore.Counts`,
  `DeciderScore.Calibration`, `Totals.Stale`, `Totals.ShortlistRecall`); tests first: each outcome
  once, stale excluded everywhere, precision/recall with zero denominators, buckets and the
  inclusive last band, evidence validity, p50/p95, per-tag counts.
- [ ] T016 [US1] `Report.WriteText` and JSON encoding in `internal/httpeval/report.go` per
  [contract](contracts/cli-eval-http.md#json-report-stdout-with---json); key-set test
  `TestReportJSONKeys` first (every key present, `calibration: []` for `none`, unavailable
  decider shape).
- [ ] T017 [US1] `lens eval-http` in `cmd/lens/evalhttp.go`, registered in `cmd/lens/main.go`,
  `Hidden: true`, flags and exit codes per the contract: open members with `workspace.Open`,
  build corpus → callers → keep only callers named in the cases file → shortlists → deciders
  (rules only in this phase) → score → print. Unit test `TestEvalHTTPFlags` first (defaults,
  unknown decider → error listing names, `--cases` required).
- [ ] T018 [US1] `TestSmoke_HTTPEval` in `internal/smoketest/http_eval_smoke_test.go`
  (`//go:build smoke`): copy the fixture members into temp git repos (commit them), index with the
  built `lens` and the fake Ollama, run `eval-http --json`, assert `stale == 0` and every case's
  outcome from the fixture README (`direct`, `config`, `wrapper`, `top-level` correct;
  `external` correct none; `wrapper-chain`, `prefix` missed). Also assert exit 1 with the
  caller named for a cases file with an empty `expect`, and exit 1 for an unknown decider
  (spec FR-021a).

**Checkpoint**: `make smoke` green; MVP usable.

---

## Phase 4: User Story 4 — Private code and secrets stay put (P1)

**Independent test**: the smoke run with all deciders against the recording fake shows no secret,
credential or query token in output or in any received body.

- [ ] T019 [US4] Output-path refusal in `cmd/lens/evalhttp.go` per research R9: a `--cases` or
  `--out` path that resolves (symlinks evaluated) inside any member path → exit 1 naming the
  member; unit test `TestRefuseInsideMember` first.
- [ ] T020 [US4] Extend `internal/smoketest/fakeollama.go` to record every request body and
  path, and to answer `/api/chat` and `/v1/systemone` from canned replies (systemone from T001's
  recording); test `TestFakeOllamaRecords` first.
- [ ] T021 [US4] Privacy assertions in `TestSmoke_HTTPEval`: (a) a rules-only run makes zero
  requests to the fake's chat and systemone routes; (b) the untracked config file's URL never
  appears; (c) the `api_key` value, `user:pass` and `token=abc123` appear in no stdout/stderr and
  no recorded body of a run with `--deciders rules,qwen,autotrust`; (d) `totals.config_dropped`,
  `urls_stripped` ≥ 1.

**Checkpoint**: `make smoke` green.

---

## Phase 5: User Story 2 — Score model deciders (P1)

**Independent test**: against the fake, `--deciders rules,qwen,autotrust` produces three complete
rows; with the systemone route returning 404, autotrust is unavailable and the run exits 0.

- [ ] T022 [P] [US2] `PromptMaterial(q Question) string` in `internal/httpeval/prompt.go` per
  spec FR-013: caller excerpt, wrapper excerpt, config values, numbered candidates (id, method,
  template, file:line, handler), `none`; test first incl. that it holds the redacted forms only.
- [ ] T023 [US2] `Qwen{Endpoint, Model, HTTP, Timeout}` in `internal/httpeval/qwen.go` per
  research R8; `httptest` tests first: request path/body (`stream:false`, `temperature 0`,
  `format` schema with `choice`, `confidence`, `evidence`), valid reply mapping, malformed JSON →
  `Err`, choice outside the list → `Err`, timeout → `Err`.
- [ ] T024 [US2] `Autotrust{Endpoint, Model, HTTP, Timeout}` in `internal/httpeval/autotrust.go`
  per research R8, replaying T001's recording; tests first: request shape matches the recording,
  highest-probability option is `Choice`, all options in `Probs`, no evidence, `404 page not found`
  → `ErrUnavailable` and no further requests, recorded error → `Err` (not unavailable).
- [ ] T025 [US2] Wire `qwen` and `autotrust` into `cmd/lens/evalhttp.go`: endpoints from
  `--qwen-endpoint` / `--autotrust-endpoint`, each defaulting to the loaded config's embeddings
  endpoint (after `PROJECTLENS_OLLAMA_ENDPOINT`),
  model flags, `--timeout`; unavailable decider reported once on stderr and in JSON; extend
  `TestSmoke_HTTPEval` with a three-decider run against the fake (counts present, `available`
  flags right, exit 0 when systemone answers 404).
- [ ] T026 [US2] `TestLive` in `internal/httpeval/live_integration_test.go`
  (`//go:build integration`), skipped unless `PROJECTLENS_EVAL_LIVE=1`: run both model deciders on
  two fixture questions against `PROJECTLENS_EVAL_QWEN_ENDPOINT` / `PROJECTLENS_EVAL_AUTOTRUST_ENDPOINT`
  (default `PROJECTLENS_OLLAMA_ENDPOINT`) and assert well-formed answers.

---

## Phase 6: User Story 3 — Label by choosing (P2)

**Independent test**: `lens eval-http candidates --out <tmp>` on the fixture lists every caller in
`cases.yaml`; filling `expect` from the README gives 0 stale.

- [ ] T027 [US3] `WriteCandidates(w, workspace string, callers []Caller, shortlists map[string][]Endpoint, seed *int64) error`
  and `Sample(callers []Caller, n int, seed int64) []Caller` (spread across members, deterministic)
  in `internal/httpeval/cases.go` per the [contract](contracts/cli-eval-http.md#candidates-file-yaml-output);
  tests first: output parses with `LoadCases` once filled, comment lines per candidate, empty
  `expect`, same seed → same sample, every member with callers represented when `n` ≥ members.
- [ ] T028 [US3] `lens eval-http candidates --out FILE [--sample N] [--seed S]` in
  `cmd/lens/evalhttp.go` (path refusal from T019 applies); extend `TestSmoke_HTTPEval`: the
  written file contains every caller id of `cases.yaml`; with `--sample 3 --seed 7` twice the
  files are identical.

---

## Phase 7: Polish & cross-cutting

- [ ] T029 [P] `docs/operations.md`: "HTTP evaluation (experimental)" section — purpose, both
  commands and flags (link the contract), rules-only default, what is read (tracked config only),
  what is masked, that nothing is stored, that cases/candidates/JSON files are private and must
  stay outside the repositories, `PROJECTLENS_EVAL_LIVE`.
- [ ] T030 [P] `docs/tasks.md`: set the spec 006 row's Next Action to "decision run after merge
  (Claude drafts labels, the maintainer verifies)" and add rows for follow-ups found during
  implementation. Marking the row Done happens after merge.
- [ ] T031 Full gate: `make build test vet`, `go vet -tags integration ./...`,
  `go vet -tags smoke ./...`, `make test-int`, `make smoke`,
  `CGO_ENABLED=0 go build ./cmd/lens-mcp ./cmd/lens-tui`; `go list -deps ./internal/httpeval` shows
  no tree-sitter package.

---

## Dependencies

- Phase 1 → Phase 2 → US1 (Phase 3) → US4 (Phase 4) → US2 (Phase 5) → US3 (Phase 6) → Polish.
- T001 must finish before T020 and T024. T002 before T010's integration fixture use and T018.
- Within Phase 2: T003 first; T004–T007 parallel; T008, T009 after T003; T010 after T007–T009;
  T011 after T010; T012, T013 after T003.
- US4 needs US1's command; US2 needs T020's fake; US3 needs only Phase 2 and T017.

## Parallel examples

- Phase 2: T004, T005, T006, T007 together after T003.
- Phase 5: T022 alongside T023 (different files).
- Phase 7: T029 and T030 together.

## Implementation strategy

MVP = Phases 1–3 (rules matcher scored end to end). Then privacy (US4) before any model traffic
(US2), then the labelling aid (US3). Each phase ends green.
