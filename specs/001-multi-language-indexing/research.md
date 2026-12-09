# Research: C# and Python Code Indexing

Phase 0 output. Every Technical Context unknown is resolved below. Spikes ran on macOS
arm64 (Go 1.27.4 toolchain, `go 1.26.1` in go.mod) and in Docker
(golang:1.26-alpine → alpine:3.21).

## R1. Tree-sitter runtime: cgo or pure Go

- **Decision:** Use the official cgo bindings: `github.com/tree-sitter/go-tree-sitter@v0.25.0`,
  `github.com/tree-sitter/tree-sitter-c-sharp@v0.24.0` and
  `github.com/tree-sitter/tree-sitter-python@v0.25.0`. They pull in one indirect dependency,
  `github.com/mattn/go-pointer`. Both grammars use ABI 15, which needs runtime ≥ v0.25.0.
- **Rationale:**
  - These bindings are the reference implementation and are maintained.
  - Measured speed: about 10 ms per 2,661-line C# file and about 7.6 ms per 2,690-line Python
    file (parse plus query), with a 4.5x speedup across 8 goroutines. That keeps SC-006
    (3,000 files in under 5 minutes) comfortable: under 1 minute single-threaded.
  - Binary cost: about 9 MB, for `lens` only.
- **Alternatives considered:**
  - *gotreesitter (pure Go, v0.58.0):*
    - Trees differ from the C reference. Python `expression_statement` nodes disappear, so
      module-level assignments are lost. C# produced extra ERROR nodes.
    - C# speed varied about 15x between versions, and it added about 17 MB to the binary.
    - It is too young for an indexer whose output must be correct.
  - *malivvan/tree-sitter (wazero):* v0.0.1, inactive.
  - *smacker/go-tree-sitter:* unmaintained since 2024-08, with old grammar snapshots.
- **Consequence (Complexity Tracking):** `lens` now needs a C compiler to build.
  `lens-mcp` and `lens-tui` stay `CGO_ENABLED=0`, because the cgo code is isolated (R2).

## R2. Where the cgo code lives (keep `lens-mcp` and `lens-tui` pure Go)

- **Decision:**
  - `internal/syntax` (pure Go): language-neutral `Reference`, `FileResult` and `Extractor`
    types. Symbols reuse `parser.Symbol`, extended with `Language`, `Exported`, `Scip`,
    `Roles` and `Project`.
  - `internal/syntax/csharp` and `internal/syntax/python` (cgo): the tree-sitter extractors.
  - `internal/syntax/resolve` (pure Go): the narrowing and resolution algorithm.
  - Only `internal/indexer` imports the cgo packages.
- **Rationale:** `go list -deps ./cmd/lens-mcp` already includes `internal/parser` and
  `internal/summaries`. Putting tree-sitter there would force cgo on the MCP server and its
  Docker image. The resolver stays pure, so it is unit-testable everywhere and contains no C.
- **Guard:**
  - The Dockerfile keeps `CGO_ENABLED=0 go build ./cmd/lens-mcp`, so the Docker build fails
    if cgo leaks into it.
  - CI adds a `CGO_ENABLED=0 go build ./cmd/lens-mcp ./cmd/lens-tui` step.

## R3. Symbol and reference extraction: queries or tree walk

- **Decision:** Walk the syntax tree directly in Go, with an explicit scope stack
  (namespace → type chain → function chain). Do not use upstream `tags.scm` queries.
- **Rationale:**
  - Upstream C# `tags.scm` has no patterns for record, struct, enum, property, constructor
    or file-scoped namespace, and its namespace pattern misses `qualified_name`.
  - Upstream tags carry no scope, but scope is required for `receiver`, the SCIP descriptor
    chain, narrowing step 1, partial classes and the `[n]` collision suffix.
  - Queries cannot be `go:embed`ded from the grammar modules anyway.
  - A walker over a fixed set of node types is easy to test, and it tolerates syntax errors:
    it skips ERROR and MISSING subtrees and keeps their siblings (FR-005).
- **Alternatives considered:** Vendoring and extending `tags.scm` was rejected: scope would
  still need a second pass, and query maintenance becomes a second language to review.

## R4. Re-parse everything or store references

- **Decision:** Each run parses **all** C# and Python files and resolves relationships in
  memory. Only changed files rewrite their `symbols`. All `provenance='syntax'` edges are
  replaced on every run. No new references table.
- **Rationale:**
  - This mirrors today's Go path, which already re-parses `./...` and rebuilds the call
    graph every run.
  - Parsing is cheap (R1).
  - It satisfies FR-027 (unchanged files are re-resolved when candidate sets change) without
    keeping stored references in sync.
  - It makes partial-class ownership a pure function of the current file set.
- **Alternatives considered:** A `syntax_refs` table with incremental re-resolution was
  rejected: more schema, a second source of truth, and harder correctness.

## R5. Language-scoped lookups without changing Go output

- **Decision:**
  - Add `symbols.language` and an index on `(language, name)`.
  - `GetSymbolByName` gains a language argument. Go edge resolution in
    `indexer.matchSymbol` and in `datastore` passes `"go"`, which keeps the first-candidate
    fallback only within Go (that bug is tracked separately).
  - MCP lexical, semantic and package queries take an optional language filter.
- **Rationale:**
  - FR-017 forbids cross-language attachment.
  - Go's candidate sets are unchanged in a Go-only repo, so SC-005 holds.

## R6. Export flag

- **Decision:** Store `symbols.exported`. Migration 010 backfills it for Go with
  `name ~ '^[A-Z]'`. The C# and Python extractors compute it per data-model rules. Every
  capital-letter check reads the flag instead:
  - `storage/symbols.go` (`GetExportedSymbolsByPackageLimited`, `CountSymbolsByPackage`)
  - `summaries/heuristic.go` and `summaries/package_summary.go`
  - `internal/summarize/summarize.go`
  - `mcpserver/handlers.go` `isExported`
  - `cmd/lens/main.go` inspect-package
- **Rationale:** One rule per language lives in exactly one place, the extractor. Go
  behavior is unchanged because the backfill uses the same predicate.

## R7. Callers and callees return only `calls` edges

- **Decision:** `GetCallers` and `GetCallees` filter to `edge_type = 'calls'`.
  `implementors`, `bases` and `derived` carry the hierarchy.
- **Rationale:**
  - Today any symbol→symbol edge leaks into callers and callees, including `implements`
    and `imports`. Adding `inherits` would make that worse.
  - The payload shape is unchanged, and the contents become correct. This is a
    backward-compatible correction, documented in `docs/operations.md` and the skill.
- **Alternatives considered:** Excluding only `inherits` was rejected: C# `implements`
  edges would show up as callees.

## R8. Include and exclude configuration

- **Decision:**
  - Wire `cfg.Index` into `classifier.Config` (adding `IncludePatterns`).
  - Patterns use doublestar glob matching. `github.com/bmatcuk/doublestar/v4` is
    pure Go and small, and is a new direct dependency.
  - Legacy substring entries with no glob metacharacters (`vendor/`) keep substring
    semantics.
  - Generated markers keep their existing substring semantics.
  - The census accepts `.go`, `.cs` and `.py`, and skips hidden directories.
- **Rationale:**
  - FR-007 needs user-adjustable patterns.
  - With the shipped `configs/index.yaml`, ProjectLens's Go file set matches
    `DefaultConfig()` today. Both exclude vendor, third_party, testdata and node_modules,
    and `*_test.go` is dropped as test code anyway. No Go files live in hidden directories
    (checked).
- **Alternatives considered:** `path.Match` was rejected because it has no `**` support.

## R9. Project boundaries and Python module roots

- **Decision:**
  - C# project: the nearest ancestor directory holding `*.csproj`.
  - Python root: the nearest ancestor holding `pyproject.toml`, `setup.py` or `setup.cfg`.
    The module path is relative to `<root>/src` when the file is under it, otherwise to
    `<root>`.
  - Files with no project marker fall into an implicit root project per language.
  - The census computes all of this once from the set of marker files found.
- **Rationale:** Matches the spec assumptions and FR-015's project step, and needs no
  toolchain (FR-004).

## R10. Test-project detection for C#

- **Decision:** A `.csproj` counts as a test project, checked in this order, when:
  1. its file name ends in `.Tests` or `.Test` (case-insensitive);
  2. otherwise, it sets `<IsTestProject>` to `true` (an explicit `false` makes it production;
     the last value in the file wins; `Condition` is not evaluated);
  3. otherwise, it declares a `PackageReference` or `Reference` whose `Include` id is exactly
     (case-insensitive) one of `xunit`, `xunit.core`, `xunit.v3`, `xunit.v3.core`, `nunit`,
     `nunit.framework`, `mstest`, `mstest.testframework`,
     `microsoft.visualstudio.qualitytools.unittestframework`,
     `microsoft.visualstudio.testplatform.testframework`, `microsoft.net.test.sdk`, `tunit`,
     `tunit.core` (a `Reference` id is the text before its first comma), or uses the
     `MSTest.Sdk` SDK.

  Anything else, including an unreadable file, is production. Every `.cs` file under a test
  project is `is_test`. The file is read with an XML token decoder (`isTestCsproj` in
  `internal/syntax/projects.go`); imported `.props`/`.targets` files are not read.
- **Rationale:** FR-008, with no toolchain or MSBuild evaluation. Revised 2026-12-09: the first
  rule matched those names as substrings anywhere in the file, so a production project
  referencing a test logger package (`XunitXml.TestLogger`) was dropped from the index whole.
  The two errors are not symmetric: a production project called test loses its code silently,
  a test project called production only adds noise. So only explicit evidence makes a test
  project, and assertion or mocking packages alone (`xunit.assert`, `Moq`) do not.

## R11. Per-language run metrics

- **Decision:** The code stage's `index_runs.metrics` gains
  `languages: {<lang>: {files, symbols, edges, status, reason?}}`. MCP `index_status`
  exposes it as additive top-level `languages`. The report renders it, and the TUI picks it
  up generically.
- **Rationale:** FR-028. `metrics` is already a free-form JSONB bag, so no migration is
  needed.

## R12. Build and CI changes

- **Decision:**
  - Dockerfile builder: `apk add --no-cache git gcc musl-dev`, then `CGO_ENABLED=1` for
    `lens`. `lens-mcp` stays `CGO_ENABLED=0`, and the runtime image is unchanged (musl is
    present).
  - CI: job-level `CGO_ENABLED: "1"` on build-and-test and smoke, plus the pure-Go guard
    step from R2.
  - Makefile: `build` checks that a C compiler exists and prints a clear message if not.
- **Gotchas recorded for implementers:**
  - Close every `Parser`, `Tree`, `Query` and `QueryCursor`, because v0.25 sets no
    finalizers.
  - Use one `Parser` per goroutine.
  - musl malloc contention makes parallel parsing slow on Alpine. The indexer stays
    sequential in this feature.

## R13. Confidence numbers for syntax edges

- **Decision:** `inferred` gets 0.8, and `ambiguous` gets 0.8/n. `properties` records
  `candidates` and `narrowed_by`.
- **Rationale:** Ranks syntax edges below parser `extracted` edges and below single
  `inferred` ones. `narrowed_by` makes each edge's trust auditable.
