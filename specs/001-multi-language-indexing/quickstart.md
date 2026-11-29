# Quickstart: Validate C# and Python Code Indexing

Runnable checks that prove the feature end to end. Shapes are in
[`contracts/`](contracts/), schema in [`data-model.md`](data-model.md).

## Prerequisites

- Go toolchain from `go.mod`, and Docker. A C compiler is needed only if research R1 chose
  cgo; on macOS that is Xcode CLT, on Linux build-essential.
- Postgres with pgvector on `localhost:5433`: `make docker-up`, or the CI service image
  `pgvector/pgvector:pg16`.
- `export PROJECTLENS_DATABASE_URL=postgres://projectlens:projectlens@localhost:5433/projectlens?sslmode=disable`

## 1. Build and unit tests (no DB)

```bash
make build && make test && make vet
go vet -tags integration ./... && go vet -tags smoke ./...
```

Expected: all pass. Unit tests cover the C# and Python extractors (symbols, kinds,
`scip_symbol`, `exported`, references, syntax-error recovery), the resolver (each
narrowing step, the cap, and cross-project/cross-language isolation), the classifier
(default excludes, generated, test rules, glob vs. legacy substring patterns), and payload
key sets.

## 2. Integration tests (DB)

```bash
make test-int
```

Expected:

- The migration 010 up/down round-trip passes.
- The storage tests for language-scoped lookups and orphan-edge cleanup pass.
- The indexer integration test against `testdata/smoke-repo` passes.

## 3. End-to-end smoke (fixture with Go + C# + Python)

```bash
make smoke
```

The fixture (`testdata/smoke-repo`, extended) holds:

- `services/billing/Billing.csproj`, with an interface, two implementations, a base class
  and a derived class, an overload pair, a partial class split over two files, and a
  syntax-error file.
- `services/reports/pyproject.toml`, with a base class and subclasses, `self.` calls, an
  `__all__` module, and a module with a duplicate name.
- A second Python project, `services/notify/`, that defines a same-named function, to prove
  that calls never cross projects.
- `bin/`, `obj/`, `.venv/`, `*_pb2.py`, `*.g.cs`, and test files that must stay excluded.

Expected, using MCP calls through the smoke driver:

| Check | Expected |
|---|---|
| `index_status` | `languages.csharp` and `languages.python` are `ok` with files > 0; the code stage is completed |
| `find_symbol name=InvoiceService language=csharp` | 1 hit, `language: "csharp"`, `package_name: "Acme.Billing"` |
| `find_symbol name=charge language=python` | Python hits only |
| `search_go_context query="invoice charging" language=csharp` | C# hits only, not degraded |
| `get_symbol_context` on the C# interface | `implementors` lists both classes |
| `get_symbol_context` on the C# and Python base classes | `derived` lists subclasses; the subclass's `bases` lists the base |
| `get_symbol_context` on a uniquely called method | caller present, `provenance: "syntax"`, `confidence_class: "inferred"` |
| Ambiguous name (2 candidates) | 2 callee hits, each `ambiguous` |
| Over-cap name (6 candidates, cap 5) | 0 edges |
| Cross-project `notify` name | never appears as a callee of `reports` code |
| `get_package_summary package_name=reports.service` | exported symbols exclude `_private`; honors `__all__` |
| `get_change_history` and `get_coupling` on a `.cs` and a `.py` file | 3 commits; the co-changed file is listed |
| `save_knowledge` / `search_knowledge` anchored to a C# method's `scip_symbol` | round-trips |
| Excluded paths | none of `bin/`, `obj/`, `.venv/`, `*_pb2.py`, `*.g.cs`, or test files appear in `files` |

## 4. Go regression (SC-005)

```bash
git stash -u   # or use a worktree of main
lens bootstrap   # on main: index ProjectLens into schema A
lens export graph > /tmp/before.json
# on the feature branch: index into schema B
lens export graph > /tmp/after.json
# compare Go-only nodes and edges (language == "go"); expect zero differences
```

## 5. Stability (SC-004)

Run `lens reindex --full` twice on the fixture and diff
`SELECT language, scip_symbol FROM symbols ORDER BY 1,2`. Expect no differences.

## 6. Performance (SC-006)

A benchmark (`go test -bench . ./internal/syntax/...`) parses a generated set of 3,000
C#/Python files. Expect code-stage extraction and resolution to finish well under 5 minutes
on a laptop. Record the measured figure in the PR.
