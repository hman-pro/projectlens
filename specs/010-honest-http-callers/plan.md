# Implementation Plan: Honest Callers for an HTTP Endpoint

**Branch**: `010-honest-http-callers` | **Date**: 2026-12-10 | **Spec**: [spec.md](spec.md)

**Input**: Feature specification from `/specs/010-honest-http-callers/spec.md`

## Summary

`get_http_links mode=callers` stops presenting a partial list as complete. The extractor records
per HTTP call a path state (`resolved`, `partial`, `unresolved`), a path pattern with `*` for
unknown parts, and a path source (parameter, local, field, call result). The link step copies them
into the catalog, applies an optional declared host map (workspace config `http_links.members`),
and records per-member path-state counts. The callers answer adds a "cannot be ruled out" part
computed at query time: catalog calls whose path is not resolved, whose method fits, whose pattern
can reach the route (`httpeval.MayReach`), and that the host map does not place elsewhere. Linked
callers carry measured precision from a table shipped beside the model cutoff table. `lens
eval-http` and `analyze.py` measure coverage and the size of the new part on labelled sets.

## Technical Context

**Language/Version**: Go 1.26 (module `github.com/hman-pro/projectlens`); Python 3.9+ stdlib for the benchmark analysis

**Primary Dependencies**: pgx v5, mark3labs/mcp-go, cobra, gopkg.in/yaml.v3 (all existing)

**Storage**: PostgreSQL; member HTTP facts JSONB (no member migration, `ExtractorVersion` 2); one catalog migration `c003` adding columns to `http_link_calls`

**Testing**: `go test` (unit), `//go:build integration` with `internal/testdb`, `make smoke` (HTTP fixture scenario), `python3 -m unittest` in `bench/eval-http-oss`

**Target Platform**: macOS and Linux; `lens-mcp` and `lens-tui` built with `CGO_ENABLED=0`

**Project Type**: CLI plus MCP server (single Go module)

**Performance Goals**: callers answer < 200 ms on ~1000 endpoints / 500 calls; index and link step each ≤ +10%

**Constraints**: no new egress or model calls; no cgo in `httpeval` (imported by `mcpserver`); stored facts only (constitution III)

**Scale/Scope**: workspaces of up to a few thousand HTTP calls; the not-ruled-out filter is linear in calls per answer

## Constitution Check

*GATE: Must pass before Phase 0 research. Re-check after Phase 1 design.*

| Principle | Check | Status |
|---|---|---|
| I. Read-only target | Extraction reads member checkouts as today; nothing is written to them | Pass |
| II. Operator-chosen models | No model call, no egress; path sources are identifiers already in `url_expr` | Pass |
| III. Typed graph | New catalog columns are derived from stored member facts and the workspace config; no new edge kind, so no provenance CHECK change; ends keep stable identities | Pass |
| IV. Test-first | Each task starts with a failing test (MayReach table tests, source classification, payload key-set, smoke scenario) | Pass |
| V. Append-only storage | New catalog migration `c003`; member facts change only inside JSONB with a version bump; schema names via existing sanitised paths | Pass |
| VI. One home per topic | `docs/operations.md` (tool, config, status), `docs/internals.md` (storage, path state), skill, `CUTOFF.md`, bench README/RESULTS | Pass |
| VII. Simplicity | Query-time filter instead of stored pairs; no globals; errors wrapped | Pass |
| VIII. Agent contracts | Deliberate, additive break documented in operations and the skill, key-set tests | Pass |

Post-design re-check (after research.md, data-model.md, contracts): unchanged, all pass. The host
map loads only from the workspace config, like `datastore.data`, so a member cannot widen it.

## Project Structure

### Documentation (this feature)

```text
specs/010-honest-http-callers/
├── plan.md
├── research.md
├── data-model.md
├── quickstart.md
├── contracts/
│   ├── mcp-tools.md
│   ├── config.md
│   └── cli.md
└── tasks.md
```

### Source Code (repository root)

```text
internal/httpeval/
├── types.go          # Resolution: State, Pattern, Source, SourceName, BaseKey, BaseHost
├── prepare.go        # fill the new fields at extraction
├── pathsource.go     # NEW: path pattern and source classification (R2, R3)
├── mayreach.go       # NEW: MayReach(pattern, norm, fold) (R2)
├── facts.go          # ExtractorVersion "2"; version-1 fallback (R9)
├── run.go, report.go # eval-http: path state, covered, not_ruled_out per case (R7)
internal/config/
├── config.go         # HTTPLinksConfig.Members + validation (R5)
internal/workspace/
├── registry.go       # member slugs checked; members' own configs refused
├── httplinks_status.go  # host_map, path_states, path_sources in the run view
internal/httplink/
├── link.go           # placement, declared hosts, per-member path counts, new row fields
├── hostmap.go        # NEW: Place(call) by host / config key (R5)
├── precision.go      # NEW: builtinPrecision + lookup (R6)
├── summary.go        # summary fields
internal/storage/
├── httplinks.go, httplinks_read.go  # new columns; NotRuledOutCandidates query
migrations/catalog/
├── c003_http_path_state.up.sql / .down.sql
internal/mcpserver/
├── httplinks.go      # not_ruled_out part, text form, symbol context counts
├── types.go          # payload fields
cmd/lens/
├── evalhttp.go       # --shortlist-size on candidates
testdata/http-workspace/  # contradict case, field/local cases, index-hostmap.yaml
internal/smoketest/   # HTTP scenario assertions
bench/eval-http-oss/
├── analyze.py, test_analyze.py, cutoff.py, test_cutoff.py, index-sentry.yaml, RESULTS.md
docs/operations.md, docs/internals.md, agent/skills/use-projectlens/SKILL.md
```

**Structure Decision**: Existing single-module layout. Path logic stays in `internal/httpeval`
(pure Go, shared by `lens`, `lens-mcp` and `eval-http`), link-step policy in `internal/httplink`,
reads in `internal/storage`, answers in `internal/mcpserver`.

## Phases (for /speckit-tasks)

1. **Path facts** (Story 2 foundation): `MayReach`, pattern and source at extraction, version bump
   and fallback; unit tests from the measured miss shapes.
2. **Catalog and link step**: migration `c003`, row fields, per-member path counts in the summary.
3. **Cannot be ruled out** (Story 1): storage query, Go filter, payload, text form, symbol context
   count; fixture cases and smoke assertions.
4. **Precision** (Story 3): table, lookup, payload, `test_cutoff.py` cross-check.
5. **Host map** (Story 4): config, registry validation, placement in the link step, declared hosts,
   status/summary; fixture `index-hostmap.yaml`.
6. **Measurement**: eval-http per-case fields, `--shortlist-size`, `analyze.py` sections, bench
   `index-sentry.yaml`, RESULTS.md regenerated; private-set check run locally.
7. **Docs and contracts**: operations, internals, skill, key-set tests; performance check.

## Complexity Tracking

No constitution violations.
