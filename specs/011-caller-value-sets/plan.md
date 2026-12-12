# Implementation Plan: Caller Value Sets for HTTP Callers

**Branch**: `011-caller-value-sets` | **Date**: 2026-12-11 | **Spec**: [spec.md](spec.md)

**Input**: Feature specification from `/specs/011-caller-value-sets/spec.md`

## Summary

For each C# and Python HTTP call, the indexer computes the set of path values the member's code
shows for its URL, from the syntax trees it already parses: locals (every assignment), fields
(across the type hierarchy within the member), parameters (call sites up to 3 hops, defaults) and
call results (every `return` of every candidate). A new evaluator in `internal/syntax/resolve`
reuses the spec 005 binder and the resolver's call candidates; `httpeval` receives the sets through
a cgo-free interface keyed by the URL argument's position, turns each value into a path pattern with
its existing constant and config rules, and stores them in the member's HTTP call facts
(`ExtractorVersion` 3). A closed set other than one own-function literal gets the new path state
`several`. The link step ranks shortlists by the best value, matches `several` calls only when every
value is an own-function local reaching one endpoint, and copies patterns, value count and open
reason into the catalog (`c004`). The callers answer moves closed calls whose values cannot reach an
endpoint into a counted `not_fit` part, listed with a new `not_fit_repo` parameter. Status, the link
summary and `lens eval-http` count calls by state and open reason; `eval-http` scores from stored
facts.

## Technical Context

**Language/Version**: Go 1.26 (module `github.com/hman-pro/projectlens`); Python 3.9+ stdlib for the benchmark analysis

**Primary Dependencies**: existing only: tree-sitter (C#, Python grammars; `internal/syntax/{csharp,python}`), pgx v5, mark3labs/mcp-go, cobra

**Storage**: PostgreSQL. Member HTTP facts: JSONB, no migration, `ExtractorVersion` "2" → "3". Catalog: migration `c004_http_value_sets` on `http_link_calls`

**Testing**: `go test` (extractor table tests, evaluator tests over in-memory `FileResult`s, `httpeval` unit tests), `//go:build integration` with `internal/testdb`, `make smoke` (http-workspace scenario), `python3 -m unittest` in `bench/eval-http-oss`

**Target Platform**: macOS and Linux; `lens-mcp` and `lens-tui` built with `CGO_ENABLED=0`

**Project Type**: CLI plus MCP server (single Go module)

**Performance Goals**: full reindex of the largest public benchmark member ≤ +10% (SC-005); callers answer < 200 ms

**Constraints**: no cgo in `httpeval` (imported by `mcpserver`); no model and no new egress; patterns redacted before storage (FR-019); stored facts only in the link step (constitution III); value sets bounded (3 parameter hops, 16 values, memoised per run)

**Scale/Scope**: members of up to ~10k C#/Python files and a few thousand HTTP calls

## Constitution Check

*GATE: Must pass before Phase 0 research. Re-check after Phase 1 design.*

| Principle | Check | Status |
|---|---|---|
| I. Read-only target | Values come from the parse the indexer already does; nothing is written to the checkout | Pass |
| II. Operator-chosen models | No model, no egress; the prompt template is unchanged (FR-014); patterns pass the excerpt redactor before they are stored, served or prompted (FR-019) | Pass |
| III. Typed graph | Catalog columns derive from stored member facts; no new edge kind; `eval-http` now scores stored facts | Pass |
| IV. Test-first | Every task starts with a failing test: extractor fact tables, evaluator cases per form, `httpeval` state/shortlist/rules tests, `Classify` table, payload key-set, smoke scenario | Pass |
| V. Append-only storage | New catalog migration `c004`; member facts change inside JSONB with a version bump; no unvetted schema names | Pass |
| VI. One home per topic | `docs/operations.md` (tool parameter, payload, status, eval-http), `docs/internals.md` (value sets, storage, resolution rules), the skill | Pass |
| VII. Simplicity | One evaluator over the existing binder; hand-off types in `httpeval`; spec 003 promise change justified below | Pass with justification |
| VIII. Agent contracts | Deliberate break (`path_pattern` → `path_patterns`, new state, new keys and parameter) with operations doc, skill and key-set tests in the same PR | Pass |

Post-design re-check (after research.md, data-model.md, contracts): unchanged. The pattern list is
the only new text that reaches agents; it is built from source literals and redacted like caller
excerpts.

## Project Structure

### Documentation (this feature)

```text
specs/011-caller-value-sets/
├── plan.md
├── research.md
├── data-model.md
├── quickstart.md
├── contracts/
│   ├── mcp-tools.md
│   └── cli.md
└── tasks.md
```

### Source Code (repository root)

```text
internal/syntax/syntax.go               # ExprConcat, Call.ArgPos, Assign/Field.Aug, Local.Param/Default/Variadic, Return; Facts flag removed
internal/syntax/{csharp,python}/extractor.go   # collect the new facts; ctor initializers as base/this calls
internal/syntax/resolve/bindings.go     # ExprConcat treated as ExprLiteral for receiver typing
internal/syntax/resolve/resolve.go      # keep per-reference candidates from the run
internal/syntax/resolve/values.go       # NEW: value-set evaluator (research R6, R7)
internal/indexer/{indexer.go,http.go}   # keep the run's resolution; adapt resolve -> httpeval; every httpFactsStep path
internal/httpeval/values.go             # NEW: hand-off types, ValueSource, query building
internal/httpeval/{calls.go,wrappers.go}       # URL argument positions; unbindable call sites stay as open callers
internal/httpeval/{prepare.go,types.go,facts.go}  # Resolution fields, states, ExtractorVersion 3
internal/httpeval/{shortlist.go,rules*.go,notruledout.go}  # best-value scoring, several matching, Classify
internal/httpeval/run.go + cmd/lens/evalhttp.go  # score from stored facts, --reextract, counts
internal/httplink/{link.go,summary.go}  # copy new fields, host check per value, per-member counts
internal/storage/httplinks*.go          # new columns; read paths
migrations/catalog/c004_http_value_sets.{up,down}.sql
internal/mcpserver/{httplinks.go,types.go,tools.go}  # not_fit part, not_fit_repo, HTTPCaller keys, text form
testdata/http-workspace/                # fixture shapes of US1
docs/operations.md, docs/internals.md, agent/skills/use-projectlens/SKILL.md
bench/eval-http-oss/{analyze.py,RESULTS.md}
```

**Structure Decision**: single Go module, existing packages. The only new files are the evaluator
(`resolve/values.go`), the hand-off (`httpeval/values.go`) and the catalog migration.

## Order of work

1. **Held-out set first** (private kit, research R13): label the fresh blind held-out set before any
   rule; record the pre-feature baseline on all sets with today's build.
2. **Facts**: extractor facts (R4, R5) with table tests; binder keeps `ExprConcat` = literal.
3. **Evaluator** in the order the development sets miss most: field, local, call result, parameter.
4. **Hand-off and state** in `httpeval`, facts version 3; then linking, shortlist, catalog `c004`.
5. **Callers answer** (`Classify`, `not_fit`), status and summary counts, `eval-http` from stored
   facts.
6. **Docs, smoke, benchmark** (public SC-001/002/004/005; private SC-003/006 kept local).

## Complexity Tracking

| Violation | Why Needed | Simpler Alternative Rejected Because |
|---|---|---|
| Spec 003 SC-005 ("a workspace without a data declaration pays nothing for call facts") no longer holds: Calls and Constants are collected in every run | Value sets need call arguments (parameters, call results) in every workspace with HTTP calls, not only those with a data declaration | Collecting only when HTTP calls exist needs a pre-pass to know that; the parse already walks every call, and this spec's SC-005 (≤ +10% reindex) bounds the cost |
| The indexer keeps the run's in-memory resolution (resolver, binder, per-reference candidates) until the HTTP facts step | Parameters need every call site of a function and call results every candidate; stored edges keep only the first site per pair | Re-resolving in the facts step doubles resolution time on every run; reading stored edges loses call sites |
