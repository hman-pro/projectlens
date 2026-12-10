# Implementation Plan: Cross-Service HTTP Links

**Branch**: `009-cross-service-http-links` | **Date**: 2026-12-10 | **Spec**: [spec.md](spec.md)

**Input**: Feature specification from `specs/009-cross-service-http-links/spec.md`

## Summary

Turn the `lens eval-http` pipeline (specs 006–008) into indexed links. Each member's code run gains
an **HTTP facts step** (indexer step 9c) that runs `internal/httpeval`'s extraction over the member
alone and stores its endpoints, its outbound calls (each with its member-local URL resolution
precomputed, R2) and its redacted config values in three member tables (R1, R3). A new pure-Go
package `internal/httplink` runs the **workspace link step**: it reads every active member's facts,
builds each call's candidate list with `httpeval.Shortlist`, applies the external-host rule and
`httpeval.Rules`, asks `nimble:9b` through `httpeval.Autotrust` about the rest (cached by material,
R6), labels each outcome against a cutoff measured per model digest (R7), and replaces the
catalog's link tables in one transaction under a catalog advisory lock (R8). The step runs after
`bootstrap`, `reindex` and `index-all` (R9) and alone as `lens index-links --json` (R10). Agents
read links through a new MCP tool `get_http_links` (callers, dependencies, dependents, map),
`get_symbol_context`'s new `http` block, and `index_status`/`lens status` (R11). Principle II is
amended (constitution 2.0.0) with the new egress rule (R12); principle III is reworded (2.1.0) so
the link step's links to the same member live in the catalog with the rest of its set.

## Technical Context

**Language/Version**: Go (version in `go.mod`)

**Primary Dependencies**: pgx v5 pools; `internal/httpeval` (cgo-free, lexical); Ollama's
`/v1/systemone` choice endpoint and `/api/tags` (model digest); mcp-go in `lens-mcp`

**Storage**: PostgreSQL. Member migration `015_http_facts` (`http_endpoints`, `http_calls`,
`http_config_values`, `http_facts_meta`); catalog migration `c002_http_links` (`http_link_runs`,
`http_link_endpoints`, `http_link_calls`, `http_link_candidates`, `http_link_decisions`)

**Testing**: unit tests (httpeval prepared resolution, httplink outcome rules, cache keys,
breaker); integration tests (`//go:build integration`, `internal/testdb`) for storage, the facts
step, the link step and MCP reads; `make smoke` scenario `TestSmoke_HTTPLinks` over
`testdata/http-workspace` with the stand-in Ollama; opt-in live decider test (env-gated)

**Target Platform**: macOS and Linux developer machines; CI on Linux

**Project Type**: CLI + MCP server (single Go module)

**Performance Goals**: facts step adds < 10% to a member's code run (lexical scan of files the
run already read); link step with a warm cache < 5 s on a few-thousand-call workspace; one model
decision ~0.8 s on the reference GPU host

**Constraints**: `lens-mcp` and `lens-tui` stay cgo-free (`internal/httplink` imports no
extractor); nothing sent but redacted material, only to the configured endpoint; a link step
never changes an index command's exit status; readers never see a half-replaced link set

**Scale/Scope**: workspaces of a handful to ~20 members; up to a few thousand outbound calls and
endpoints per workspace; candidate lists of at most 20 (`httpeval.ShortlistSize`)

## Constitution Check

*GATE: Must pass before Phase 0 research. Re-check after Phase 1 design.*

| Principle | Status | Notes |
|---|---|---|
| I. Read-only target repository | Pass | The facts step reads indexed files and `git ls-files`-tracked config from the working tree; writes only the member schema. |
| II. Local-first, injected providers | **Amend** | The model step is on by default and sends redacted code to the configured endpoint. This plan amends principle II (MAJOR → 2.0.0, R12) together with `AGENTS.md` and the privacy design doc, as FR-025 requires. The decider is config-driven and constructor-injected (`httplink.Decider` interface over `httpeval.Decider`); no credential is involved. |
| III. Typed graph | Pass (2.1.0) | Links from the workspace link step (cross-member, and a member's links to itself) live in typed catalog tables, name ends by stable identity (member + SCIP symbol / endpoint identity), are derived from member facts only, and carry `provenance` (`http_rule`, `http_model`) and `confidence_class` with CHECKs in the same migration. |
| IV. Test-first | Pass | Each task starts from a failing test; the fixture's expectations drive integration and smoke tests. |
| V. Append-only, safe storage | Pass | New migrations 015 and c002; schema names via `ValidateStorageSchema` + `Sanitize()`; batch inserts by `COPY`. |
| VI. One canonical home | Pass | `docs/operations.md` (command, MCP tool, payloads, config), `docs/internals.md` (tables, steps, edge trust), `docs/architecture.md` (link layer), privacy doc, skill, `AGENTS.md`, `docs/tasks.md`. |
| VII. Simplicity | Pass | One new package (`internal/httplink`); facts step reuses `httpeval.LoadCorpus`; no global state. |
| VIII. Agent-facing contracts | Pass | New tool, `get_symbol_context.http`, `index_status.http_links`, `lens status --json` `http_links`, `lens index-links --json`: documented in `docs/operations.md` and the skill, each pinned by a key-set test. |

Post-design re-check: Pass. Principle II's amendment lands in this PR (FR-025).

## Project Structure

### Documentation (this feature)

```text
specs/009-cross-service-http-links/
├── plan.md
├── research.md
├── data-model.md
├── quickstart.md
├── contracts/
│   ├── mcp-tools.md     # get_http_links, get_symbol_context.http, index_status.http_links
│   ├── cli.md           # lens index-links, status/index hooks, exit codes
│   └── config.md        # http_links config block and env override
└── tasks.md             # /speckit-tasks
```

### Source Code (repository root)

```text
migrations/015_http_facts.{up,down}.sql             # member fact tables
migrations/catalog/c002_http_links.{up,down}.sql    # catalog link tables
internal/httpeval/
├── calls.go, endpoints.go   # skip calls written in comments (FR-003)
├── types.go, extract.go     # Caller.Res (prepared resolution), MemberFacts, ExtractFacts
├── paths.go, shortlist.go, rules.go, run.go, prompt.go   # read Caller.Res
└── identity.go              # endpoint identity, caller material key
internal/indexer/http.go     # step 9c: facts step (LoadCorpus for the member → ExtractFacts → store)
internal/storage/httpfacts.go   # replace/read member facts
internal/storage/httplinks.go   # catalog: replace link set, runs, decisions, reads for MCP/status
internal/httplink/           # link step: load, candidates, outcome, cache, breaker, cutoff table
├── link.go, outcome.go, cache.go, breaker.go, cutoff.go, digest.go, summary.go
internal/config/config.go    # http_links block + PROJECTLENS_HTTP_DECIDER_ENDPOINT
cmd/lens/links.go            # lens index-links; afterIndex hook for bootstrap/reindex/index-all
cmd/lens/status.go           # http_links block
internal/workspace/status.go # LatestHTTPLinkRunView
internal/mcpserver/
├── httplinks.go             # get_http_links handler
├── tools.go, toolnames.go   # registration
├── handlers.go / workspace.go  # get_symbol_context http block
└── types.go                 # payloads
internal/smoketest/fakeollama.go          # scriptable systemone choice + model digest in /api/tags
internal/smoketest/http_links_smoke_test.go
testdata/http-workspace/     # external host, secret config, credentialed URL, comment call, expect file
configs/index.yaml, .specify/memory/constitution.md, AGENTS.md,
docs/{operations,internals,architecture}.md, docs/2026-05-21-privacy-egress-and-redaction-lessons.md,
agent/skills/use-projectlens/SKILL.md, docs/tasks.md, bench/eval-http-oss/RESULTS.md
```

**Structure Decision**: extend `internal/httpeval` so extraction output is storable, add the
indexer step beside the data step, and put the workspace join in a new cgo-free
`internal/httplink`, mirroring spec 004's `internal/datalink` seam. MCP reads only the catalog.

## Complexity Tracking

No violations. (Principle II changes by amendment in this PR, not by exception.)
