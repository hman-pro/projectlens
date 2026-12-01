# Go edges match their symbols exactly (P0 `matchSymbol` fix)

## Problem

`storeGoEdges` (`internal/indexer/indexer.go`) turns each CHA graph edge into a stored edge by
looking up Go symbols **by bare name**. It then keeps the first one whose short package name
matches, and **falls back to the first symbol with that name** when none does. The graph builder
has already thrown the receiver away (`cleanFuncName` turns `(*storage.DB).Close` into `Close`).

That stores three kinds of wrong edge:

- **Same-named methods in one package** (`KnowledgeEntry.Validate` and
  `KnowledgeListFilters.Validate`): every call lands on the one with the lower id.
- **Packages that share a short name** (`cmd/lens`, `cmd/lens-mcp` and `cmd/lens-tui` are all
  `package main`): the helpers in them are confused.
- **No package match at all**: the edge goes to an arbitrary symbol.

## Decision (approach A, chosen 2026-11-30)

The Go type checker and SSA know each endpoint exactly, so the edge carries that identity and
is matched on the symbol's SCIP id. Nothing is matched by name, and nothing is labelled
`ambiguous`.

- **The graph** (`internal/graph`) emits each endpoint's declared name, its receiver type as
  written in source, and the file that declares it. The receiver is formatted by the same
  function the parser uses, so the two sides agree by construction.
- **The indexer** builds the id the parser stored (`go . <dir> . <Name>` or
  `go . <dir> . <Recv>.<Name>()`, where `<dir>` is the declaring file's repo-relative
  directory) and looks it up in one map loaded per run. An id with no row means no edge.
- **Generic instances** (`Get[string int]`, marked synthetic by SSA) resolve through
  `Function.Origin()` to their generic declaration. They are dropped today.
- **Closures** (`Run$1`) have no symbol row and stay unattributed, as today. Crediting them to
  the enclosing function is a follow-up.
- **`imports` edges** are no longer stored. Their endpoint is a package, not a symbol, so no
  exact symbol match exists; the existing `P2` row decides how to model them.
- **Receivers with several type parameters** (`*Cache[K, V]`): the parser formats these as
  `*ast.IndexListExpr` today. It now writes `*Cache[K, V]`, which changes those symbols' SCIP
  ids. That is a fix, since the old form collides across types.

## Acceptance

- No Go edge is attached to a symbol other than the one the type checker resolved.
- Go edge counts on ProjectLens itself before and after are recorded in `docs/tasks.md`,
  broken down by edge type.
- `make test`, the integration tests touched here, and `make smoke` pass.

## Not changing

There are no schema or migration changes and no MCP or CLI contract changes. Go
`calls`/`implements` keep their provenance and confidence class (`callgraph`/`inferred`,
`parser`/`extracted`). C#/Python resolution is untouched.
