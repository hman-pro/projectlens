# Implementation Plan: C# and Python Code Indexing

**Branch**: `001-multi-language-indexing` | **Date**: 2026-11-29 | **Spec**: [spec.md](spec.md)

**Input**: Feature specification from `specs/001-multi-language-indexing/spec.md`

## Summary

Add C# and Python to the indexing pipeline next to Go.

- **Parsing:** tree-sitter (official cgo bindings), walking the syntax tree directly. This
  produces language-neutral `parser.Symbol` records plus runtime `Reference`s.
- **Resolution:** a pure-Go resolver turns references into `calls`, `inherits` and
  `implements` edges with the new `syntax` provenance. It narrows candidates by class →
  file → module/namespace → imports → project, then applies the inferred, ambiguous or
  dropped rule with a cap.
- **Go:** stays on `go/packages` + CHA, unchanged apart from language-scoped lookups.
- **Storage:** one append-only migration adds `symbols.language`, `symbols.exported`,
  language-keyed summaries and the `syntax` provenance value.
- **MCP:** the tools gain additive `language` filters and fields, plus `bases` and
  `derived`.
- **Config:** the classifier finally honors `configs/index.yaml` patterns, with C# and
  Python defaults.
- **Build:** cgo is confined to packages imported only by `lens`, so `lens-mcp` and
  `lens-tui` stay pure Go.

## Technical Context

**Language/Version**: Go 1.26.1 (go.mod)

**Primary Dependencies**:
- Existing: pgx/v5, mark3labs/mcp-go, golang.org/x/tools (go/packages, SSA, CHA).
- New: `github.com/tree-sitter/go-tree-sitter v0.25.0`,
  `github.com/tree-sitter/tree-sitter-c-sharp v0.24.0`,
  `github.com/tree-sitter/tree-sitter-python v0.25.0`,
  `github.com/bmatcuk/doublestar/v4` (research R1, R8).

**Storage**: PostgreSQL 16 + pgvector. Migration `010_multi_language` (see
[data-model.md](data-model.md)).

**Testing**:
- `go test ./...` for unit tests: extractors, resolver, classifier, key sets.
- `//go:build integration` for the migration, storage and indexer.
- `//go:build smoke` for `make smoke`, run end to end on the extended
  `testdata/smoke-repo`.

**Target Platform**: macOS and Linux developer machines. Docker image is Alpine.
CI is ubuntu-latest.

**Project Type**: CLI, indexer and MCP server (single Go module, `internal/` packages)

**Performance Goals**: code-stage extraction + resolution for ~3,000 C#/Python files in
< 5 min (SC-006). The spike measured ~10 ms per 2.6k-line file.

**Constraints**:
- No toolchain or build needed on the target (FR-004).
- Read-only target repo.
- Additive agent contracts.
- Go output identical (SC-005).
- `lens-mcp` and `lens-tui` stay `CGO_ENABLED=0`.

**Scale/Scope**: repositories with thousands of files across several C#/Python projects.
Sequential parsing (research R12).

## Constitution Check

*GATE: Must pass before Phase 0 research. Re-checked after Phase 1 design.*

| Principle | Status | How |
|---|---|---|
| I. Read-only target | ✅ | Extractors only read files. No writes to the repo. |
| II. Local-first, injected providers | ✅ | No provider changes. Nothing leaves the machine. No credentials. |
| III. Typed graph | ✅ | New edges are typed (`calls`/`inherits`/`implements`) with `provenance='syntax'` and `confidence_class`. Migration 010 extends the provenance CHECK in the same migration. |
| IV. Test-first | ✅ | tasks.md orders a failing test before each implementation task. Integration tests use the `integration` tag. |
| V. Append-only, safe storage | ✅ | New migration 010 only. Batch inserts reuse `InsertSymbols`/`InsertEdges`, which already respect parameter limits. Schema quoting is unchanged. |
| VI. One canonical home | ✅ | Docs are updated in the same PR (see Documentation below). |
| VII. Simplicity | ⚠️ justified | Adds a cgo dependency and a new `internal/syntax` package family. See Complexity Tracking. No global state; dependencies are passed explicitly; errors are wrapped. |
| VIII. Agent contracts | ✅ | Only additive fields and params. callers/callees contents are corrected (research R7). Key-set tests pin the new shapes. `docs/operations.md`, the skill and `AGENT_SETUP.md` are updated in the same PR. |

**Post-design re-check (after Phase 1):** still passing.
- The data model adds no FKs or tables beyond migration 010.
- The contracts are additive.
- The cgo boundary is enforced by the Dockerfile and a CI guard.

## Project Structure

### Documentation (this feature)

```text
specs/001-multi-language-indexing/
├── plan.md
├── research.md
├── data-model.md
├── quickstart.md
├── contracts/
│   ├── mcp-tools.md
│   ├── config.md
│   └── scip-ids.md
├── checklists/requirements.md
└── tasks.md            # /speckit-tasks
```

### Source Code (repository root)

```text
migrations/
└── 010_multi_language.{up,down}.sql      # NEW

internal/
├── parser/              # Symbol gains Language, Exported, Scip, Roles, Project (pure Go; Go parser sets them)
├── syntax/              # NEW pure Go: Reference, FileResult, Extractor interface, project/module-root detection
│   ├── csharp/          # NEW cgo: tree-sitter C# walker → symbols + references
│   ├── python/          # NEW cgo: tree-sitter Python walker → symbols + references
│   └── resolve/         # NEW pure Go: narrowing + cap → edges
├── classifier/          # IncludePatterns, glob matching, per-language test/generated rules
├── census/              # accepts .go/.cs/.py, skips hidden dirs, records project markers
├── config/              # resolution.ambiguity_cap; Index passed through
├── indexer/             # language dispatch, gated Go stages, syntax resolve step, orphan-edge cleanup, per-language metrics
├── storage/             # symbols.language/exported, language-scoped lookups, calls-only callers/callees, bases/derived, orphan cleanup
├── summaries/, summarize/   # exported flag, language-aware prompt
├── retrieval/           # language filter, snake_case/dotted exact-symbol routing
├── mcpserver/           # tool params, payload fields, index_status languages
├── report/              # per-language line
└── smoketest/           # C#/Python assertions
cmd/lens/main.go         # cfg.Index → classifier; inspect-package uses exported flag
testdata/smoke-repo/     # + services/billing (C#), services/reports + services/notify (Python), excluded junk
docker/Dockerfile, .github/workflows/ci.yml, Makefile    # cgo for lens only + guard
```

**Structure Decision**: single Go module. New code lives in `internal/syntax/...`, and the
existing packages get targeted edits. `internal/indexer` is the only importer of the cgo
packages.

## Implementation Phases (input for /speckit-tasks)

1. **Foundation:**
   - migration 010
   - `parser.Symbol` fields
   - storage language/exported plumbing
   - language-scoped `GetSymbolByName`, with Go callers passing `"go"`
   - orphan-edge cleanup
   - classifier and census changes
   - config wiring
   - build/CI cgo setup and the pure-Go guard
2. **US1 (P1), symbols and search:**
   - C# and Python extractors (symbols, kinds, SCIP IDs, exported, partial classes,
     syntax-error recovery)
   - indexer dispatch and Go gating
   - chunks for the new symbols
   - MCP language filters and fields
   - package lookup for namespaces and modules
   - router identifier fix
   - per-language metrics and `index_status.languages`
3. **US2 (P2), calls:**
   - reference extraction (calls, imports)
   - resolver
   - syntax resolve step in the indexer
   - callers/callees limited to `calls`
4. **US3 (P3), hierarchy:**
   - base references
   - `inherits`/`implements` classification
   - `bases`, `derived`, and implementors for any type
5. **US4 (P3), history and knowledge:** fixture commits touching `.cs` and `.py` files; smoke
   assertions for change history, coupling and knowledge anchors.
6. **Polish:**
   - docs and skill/hook text, `tasks.md` rows, the graphify reversal note
   - Go regression diff (SC-005), stability check (SC-004), benchmark (SC-006)

## Documentation (same PR, constitution VI and VIII)

- `docs/internals.md`: schema (010), the syntax pipeline, the resolution rules.
- `docs/architecture.md`: the parser seam, the cgo boundary.
- `docs/operations.md`: config (`index`, `resolution`), MCP tool changes, the build
  prerequisite (C compiler for `lens`).
- `agent/skills/use-projectlens/SKILL.md` and `agent/claude/settings-snippet.json`: the
  supported languages and how to read `syntax`/`ambiguous`.
- `docs/AGENT_SETUP.md`: hook text change.
- `CLAUDE.md`: Design Decisions (C#/Python syntax best-effort; chunks follow symbols in all
  languages).
- `docs/history/2026-05-21-graphify-comparison.md`: reversal note.
- `docs/tasks.md`: Active 001; Planned spec 2 (cross-service); P0 Go `matchSymbol` fallback;
  P2 Go import edges; P3 index test code.

## Complexity Tracking

| Violation | Why Needed | Simpler Alternative Rejected Because |
|-----------|------------|-------------------------------------|
| cgo dependency (tree-sitter C runtime + grammars) for `lens` | FR-004 requires parsing with no toolchain on the target, error-tolerant (FR-005), for two languages | The only maintained pure-Go runtime (gotreesitter) produced trees that differ from the reference and lost Python module assignments (research R1). Sidecars would need .NET or Python installed. |
| New package family `internal/syntax/{,csharp,python,resolve}` | Keeps cgo out of `lens-mcp`/`lens-tui` (which import `internal/parser`) and keeps the resolver pure and testable | Putting extractors in `internal/parser` would force cgo onto the MCP server and its image (research R2). |
| Re-parsing all C#/Python files every run | Gives FR-027 consistency and partial-class ownership without a stored references table | A references table adds schema and a second source of truth (research R4). Parsing is about 10 ms per large file. |
