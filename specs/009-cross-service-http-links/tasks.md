---
description: "Tasks for spec 009: cross-service HTTP links"
---

# Tasks: Cross-Service HTTP Links

**Input**: `specs/009-cross-service-http-links/` (plan.md, spec.md, research.md, data-model.md,
contracts/, quickstart.md)

**Tests**: required (constitution IV, test-first). Each implementation task is preceded by, or
starts with, its failing test.

**Order note**: US2 (links built by indexing) and US1 (who calls this endpoint) are both P1; US2
comes first because US1 reads what US2 stores. US4's privacy checks run against US2's pipeline.

## Format: `[ID] [P?] [Story] Description`

---

## Phase 1: Setup

- [X] T001 Add the `http_links.decider` config block (enabled, endpoint, model, timeout_seconds),
  its defaults, `PROJECTLENS_HTTP_DECIDER_ENDPOINT` override and validation, with unit tests first,
  in `internal/config/config.go` and `internal/config/config_test.go` (contracts/config.md)
- [X] T002 [P] Add the `http_links` block to `configs/index.yaml` and
  `testdata/http-workspace/index.yaml` (decider endpoint stays the local default)

---

## Phase 2: Foundational (httpeval made storable; storage)

**⚠️ Blocks every story.**

- [X] T003 Skip client calls (and endpoints) written inside comments: failing tests for Go, C#,
  Python comment cases in `internal/httpeval/extract_test.go`, then scan comment-blanked text in
  `internal/httpeval/calls.go` and `internal/httpeval/endpoints.go` (research R4, FR-003)
- [X] T004 Add `Resolution` (`Full`, `Host`, `Segments`, `Tail`) and exported `Caller.Res`,
  computed once in `extractAll` against the caller member's config; make `resolvePath`,
  `callerSegments`, `pathTail` users (`Shortlist`, `Rules`, `Assemble`, `PromptMaterial`) read it;
  equivalence test over `testdata/http-workspace` and existing corpora (shortlists, rules answers,
  prompt material identical) in `internal/httpeval/prepared_test.go`; code in
  `internal/httpeval/types.go`, `paths.go`, `shortlist.go`, `rules.go`, `run.go`, `prompt.go`
  (research R2)
- [X] T005 Add `SymbolSpan.Scip` (loaded from `GetSymbolsByFileID`) and the facts API:
  `ExtractorVersion`, `RedactorVersion`, `MemberFacts{Endpoints, Calls, Config, Metrics}`,
  `ExtractFacts(c *Corpus) MemberFacts` with endpoint identity (`member|norm|handler`, methods as a list), duplicate folding and handler-symbol
  resolution (research R3); JSON round-trip test of a prepared `Caller` (incl. `Wrapper`, `Res`)
  and identity tests first, in `internal/httpeval/facts.go`, `identity.go`, `facts_test.go`,
  `identity_test.go`, `corpus.go`
- [X] T006 [P] Add `CallerMaterial(q Question) string` (the prompt's caller, wrapper and config
  sections) and a test that `PromptMaterial` begins with it, in `internal/httpeval/prompt.go` and
  `prompt_test.go` (research R6)
- [X] T007 [P] Write member migration `migrations/015_http_facts.up.sql`/`.down.sql`
  (data-model.md `http_facts_meta.*`, `http_endpoints.*`, `http_calls.*`, `http_config_values.*`)
  with a migrate integration test `internal/storage/db_migrate_015_integration_test.go`
- [X] T008 [P] Write catalog migration `migrations/catalog/c002_http_links.up.sql`/`.down.sql`
  (data-model.md `http_link_runs.*`, `http_link_endpoints.*`, `http_link_calls.*` incl. the
  outcome/provenance/confidence_class CHECKs and the outcome-consistency table CHECK,
  `http_link_candidates.*`, `http_link_decisions.*`) with an integration test that each CHECK
  rejects a bad row, in `internal/storage/catalog_http_integration_test.go`
- [X] T009 Storage for member facts: `ReplaceHTTPFacts(ctx, commit, MemberFacts)` (one
  transaction, `COPY`), `LoadHTTPFacts(ctx) (MemberFacts, meta, ok, error)`,
  `HTTPFactsMeta(ctx)`; integration tests first, in `internal/storage/httpfacts.go` and
  `httpfacts_integration_test.go` (depends T005, T007)
- [X] T010 Storage for the catalog link set: `ReplaceHTTPLinks(ctx, LinkSet, RunRecord)` (one
  transaction; delete + `COPY`; prune runs beyond 20 and decisions not used),
  `LookupHTTPDecisions(ctx, keys)`, `LatestHTTPLinkRun(ctx)`; advisory-lock helper
  `LockHTTPLinks(ctx) (release func, error)` on a dedicated connection; integration tests incl. a
  reader that sees old or new set only, in `internal/storage/httplinks.go` and
  `httplinks_integration_test.go` (depends T008; research R8)

**Checkpoint**: facts can be extracted, stored and read; the catalog can hold a link set.

---

## Phase 3: User Story 2 — Links built and kept current by indexing (P1)

**Goal**: every `bootstrap`/`reindex`/`index-all` stores member facts and rebuilds the
workspace link set; decisions are cached; model outages never fail indexing.

**Independent test**: smoke `TestSmoke_HTTPLinks` subtests "SC-004 cache" and "SC-005 model
down" on the fixture.

- [X] T011 [US2] Facts step 9c `httpFactsStep` in `internal/indexer/http.go`: `LoadCorpus` for
  the member → `ExtractFacts` → `ReplaceHTTPFacts`; runs after step 9b and in the no-op path when
  meta is missing or the extractor version differs; failures are logged, recorded as a failed
  `http_facts` stage run, and keep previous facts; metrics in the stage run. Integration test
  first in `internal/indexer/http_integration_test.go` (fixture member; failing step keeps old
  facts) (depends T009; research R1)
- [X] T012 [P] [US2] Outcome rules as a pure function `decide(call, candidates, hosts, rules,
  modelAnswer, cutoff)` → outcome, provenance, class, confidence, note (data-model.md
  `http_link_calls.outcome`, `.provenance`, `.confidence_class`, `.model_note`); table tests
  first for every branch incl. none, error, below/above cutoff, no cutoff, external vs unresolved
  base, in `internal/httplink/outcome.go` and `outcome_test.go` (research R5)
- [X] T013 [P] [US2] Cutoff table `Cutoff(model, digest) (float64, bool)` with a test-only
  injectable entry, in `internal/httplink/cutoff.go` and `cutoff_test.go` (research R7; the
  measured value lands in T040)
- [X] T014 [P] [US2] Model availability: `/api/tags` digest lookup (unreachable → `cannot
  connect`, absent → `model not found`) and a consecutive-failure breaker (3 timeouts/connection
  errors → unavailable, `3 consecutive timeouts`); tests against `httptest` first, in
  `internal/httplink/digest.go`, `breaker.go` and their `_test.go` (FR-016, research R13)
- [X] T015 [P] [US2] Cache key `Key(version, model, digest, callerMaterial, candidateIdentities)`
  with tests that an endpoint's line move keeps the key and a material change alters it, in
  `internal/httplink/cache.go` and `cache_test.go` (research R6)
- [X] T016 [US2] Link step `Run(ctx, Input) (Summary, error)` in `internal/httplink/link.go` and
  `summary.go`: load active members' facts (skip `missing`; list `no_facts`), build hosts,
  shortlist per call over all endpoints, rules, cached or fresh model decisions (decider injected
  as `httpeval.Decider`, timeout per decision), build `LinkSet` + summary (contracts/cli.md), take
  the advisory lock, write via `ReplaceHTTPLinks`. Integration test first with a fake decider in
  `internal/httplink/link_integration_test.go`: second run reuses every decision; changing one
  member's endpoint re-asks only calls whose candidates include it; failed-member facts used with
  their commit; removed member absent; model down → completes, unresolved, reason set (depends
  T010–T015)
- [X] T017 [US2] `lens index-links [--json]` and the after-index hook for `bootstrap`, `reindex`
  (not `--dry-run`) and `index-all` (workspace-wide and `--repo`), stderr summary line, exit status
  unchanged by the hook; tests first in `cmd/lens/links_test.go` (hook wiring: only those three
  commands; `--repo` refused for index-links), code in `cmd/lens/links.go` and `cmd/lens/main.go`
  (contracts/cli.md; research R9, R10)
- [X] T018 [US2] Stand-in model: scriptable `/v1/systemone` choice (choose by a caller→option
  map with a score; default none), `nimble:9b` with a fixed digest in `/api/tags`, request log of
  bodies, and a stop switch; unit tests first in `internal/smoketest/fakeollama.go` and
  `fakeollama_test.go`
- [X] T019 [US2] Extend the fixture in `testdata/http-workspace/`: a call to an external host, a
  call the rules cannot settle (for the model), an unresolvable base, a comment-only call, a self
  call in `catalog-api`, a secret-looking config key, a URL with credentials and a query token;
  `links-expect.yaml` with every expected call outcome and label; update its `README.md`
- [X] T020 [US2] Smoke scenario `TestSmoke_HTTPLinks` in
  `internal/smoketest/http_links_smoke_test.go`: bootstrap the fixture with the stand-in; SC-001
  (every outcome in `links-expect.yaml`), SC-004 (re-index one member, 0 decisions for other
  members' calls), SC-005 (stand-in stopped: `index-all` exits 0, `index-links --json` says
  unavailable), SC-003 (each caller's `lens eval-http candidates` shortlist, deduplicated by
  identity, equals its stored candidate list), US2 scenario 7 (two `index-links` at once: both exit 0, one waits) (depends
  T017–T019)

**Checkpoint**: links exist in the catalog and stay current; MVP storage complete.

---

## Phase 4: User Story 1 — Who calls this endpoint (P1)

**Goal**: one MCP call answers "what breaks if I change this endpoint" (SC-007).

**Independent test**: smoke subtest "callers" on the fixture compares with `links-expect.yaml`.

- [X] T021 [P] [US1] Payload types `HTTPCaller`, `HTTPEndpoint`, `HTTPLinksPayload` (callers
  mode), `SymbolHTTP` with key-set tests first in `internal/mcpserver/types.go` and
  `types_test.go` (contracts/mcp-tools.md)
- [X] T022 [US1] Catalog reads for callers: endpoint lookup by `(repo, handler_scip | handler
  name)` or `(repo, method, normalised route)` with template-or-path matching via
  `httpeval.Normalize` + segment match (ambiguous → all matches), linked callers by label,
  unresolved callers by rank capped at 50 with total, `unresolved_repo` filter; integration tests
  first in `internal/storage/httplinks_read_integration_test.go`, code in
  `internal/storage/httplinks.go` (FR-019, FR-020)
- [X] T023 [US1] Tool `get_http_links` (callers mode first): definition in
  `internal/mcpserver/tools.go` and `toolnames.go`, handler in `internal/mcpserver/httplinks.go`,
  `members_without_facts` and `link_run` on every answer; handler tests with a seeded catalog in
  `internal/mcpserver/httplinks_integration_test.go` (depends T021, T022)
- [X] T024 [US1] `get_symbol_context` `http` block: served endpoints with counts by label and up
  to 10 callers, and the symbol's own calls with outcomes, from the catalog by `(repo,
  scip_symbol)`; test first in `internal/mcpserver/handlers_test.go` or the workspace integration
  test, code in `internal/mcpserver/workspace.go`/`handlers.go` (FR-021)
- [X] T025 [US1] Smoke subtest "callers" and "symbol context" in
  `internal/smoketest/http_links_smoke_test.go` (matched, possible-with-evidence, unresolved
  ranked, ambiguous route, concrete path finds template) (depends T020, T023, T024)

**Checkpoint**: US1 + US2 = MVP.

---

## Phase 5: User Story 4 — Code goes only where the operator allows (P1)

**Goal**: only redacted material, only to the configured endpoint, only for unsettled calls;
counts reported; off switch works.

**Independent test**: smoke subtest "SC-006 privacy".

- [X] T026 [US4] Smoke subtest "SC-006 privacy": the secret value, URL credentials and query token
  occur 0 times in every stand-in request body, every `http_*` row (member and catalog, dumped as
  text) and every command/MCP output; requests go only to the configured stand-in URL and only for
  calls not matched/external; summary redaction counts > 0, in
  `internal/smoketest/http_links_smoke_test.go`
- [X] T027 [US4] Off switch: `http_links.decider.enabled: false` → no request to any model,
  every unsettled call `unresolved` with `model_note: model_off`; unit test in
  `internal/httplink/link_test.go` and smoke subtest (FR-024, US4 scenario 4)
- [X] T028 [US4] Untracked config is never read: integration test that an untracked
  `appsettings.Local.json` with a URL is absent from `http_config_values`, in
  `internal/indexer/http_integration_test.go` (US4 scenario 3)

---

## Phase 6: User Story 3 — Dependencies, dependents, service map (P2)

**Independent test**: smoke subtest "map" on the fixture.

- [X] T029 [P] [US3] Payload types for `dependencies`, `dependents`, `map` with key-set tests in
  `internal/mcpserver/types.go` and `types_test.go`
- [X] T030 [US3] Catalog reads: calls by caller repo grouped by endpoint / external host /
  unresolved with candidates; dependents counts by label; map edges, self edges, external,
  unresolved counts; integration tests first in
  `internal/storage/httplinks_read_integration_test.go`, code in `internal/storage/httplinks.go`
- [X] T031 [US3] `get_http_links` modes `dependencies`, `dependents`, `map` in
  `internal/mcpserver/httplinks.go` with handler tests; smoke subtest "map" (depends T029, T030)

---

## Phase 7: User Story 5 — Run the link step on its own; status (P2)

- [X] T032 [US5] `index-links --json` key-set test and exit codes (0 with model down, 1 on
  unreachable database / unmigrated catalog) in `cmd/lens/links_test.go` and a smoke subtest
- [X] T033 [US5] `LinkRunView` from the latest `http_link_runs` row in
  `internal/workspace/status.go`; `http_links` in `lens status --json`/text
  (`cmd/lens/status.go`) and `index_status` (`internal/mcpserver/workspace.go`); key-set tests
  first (`TestIndexStatusPayloadJSONKeys`, status JSON test) (FR-022a)

---

## Phase 8: Polish & cross-cutting

- [X] T034 Amend the constitution's principle II (2.0.0, research R12) in
  `.specify/memory/constitution.md`, with the matching `AGENTS.md` lines (Local-first defaults;
  design decision for cross-service links) (FR-025)
- [X] T035 [P] Privacy design doc: the new egress rule, what the link step sends, accepted
  redaction residuals, in `docs/2026-05-21-privacy-egress-and-redaction-lessons.md`
- [X] T036 [P] `docs/operations.md`: `lens index-links`, hooks, `http_links` config and env,
  `get_http_links`, `get_symbol_context.http`, `index_status`/`status` `http_links`,
  troubleshooting (model unavailable, no HTTP facts)
- [X] T037 [P] `docs/internals.md`: facts step 9c, member and catalog tables, link step, cache,
  lock; Edge Trust: `http_rule`/`http_model` (FR-017's "rule"/"model") and the label → class
  mapping incl. external → `http_rule`/`inferred` (FR-017);
  `docs/architecture.md`: link layer component
- [X] T038 [P] `agent/skills/use-projectlens/SKILL.md`: when to call `get_http_links` (impact of an
  endpoint change, service dependencies) and how to read labels and `members_without_facts`
- [X] T039 [P] `docs/tasks.md`: spec 009 row to done-pending-merge with follow-ups (TUI action for
  index-links, eval-http on stored facts, coding-agent decider, more wrapper hops)
- [X] T040 Measure the cutoff (research R7): re-run the public bench and the private halves with
  `nimble:9b`; set the entry in `internal/httplink/cutoff.go` (value or none, digest, n); record
  method and public numbers in `bench/eval-http-oss/RESULTS.md` (SC-002); check SC-003 on the same
  sets (every labelled pair on an eval-http shortlist is stored as a candidate or link)
- [X] T041 Full verification: `make build`, `make test`, `make vet`, `go vet -tags integration
  ./...`, `go vet -tags smoke ./...`, `make test-int`, `make smoke`; `CGO_ENABLED=0 go build
  ./cmd/lens-mcp ./cmd/lens-tui` (FR-028)
- [X] T042 Run quickstart.md section 2 by hand on the fixture
- [X] T043 Rules never settle a call on a test-double endpoint: `httpeval.IsTestDouble` (path tokens fake, mock, stub, test, fixture...) skips such candidates in `Rules.Decide`; they stay on the shortlist for the model (FR-006)

---

## Dependencies & execution order

- Phase 1 → Phase 2 → US2 → US1 → (US4, US3, US5 in any order) → Polish.
- Within Phase 2: T003, T004 before T005; T006–T008 parallel; T009 after T005+T007; T010 after
  T008.
- US2: T012–T015 parallel; T016 after them and T010; T017 after T016; T018–T019 parallel; T020
  last.
- US1: T021 parallel with T022; T023 after both; T024 after T022; T025 last.
- T040 needs T003/T004 merged into the binary (extraction changes alter the bench).

## Parallel examples

- Phase 2: T006, T007, T008 together.
- US2: T012, T013, T014, T015 together; T018 and T019 together.
- Polish: T035–T039 together.

## Implementation strategy

MVP = Phases 1–4 (facts, links, `get_http_links mode=callers`, symbol context). Then privacy
checks (US4), map/dependencies (US3), status and standalone command polish (US5), docs, cutoff
measurement, full verification.
