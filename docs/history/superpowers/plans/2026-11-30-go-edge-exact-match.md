# Go Edge Exact Match Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Every stored Go `calls`/`implements` edge points at the exact symbol the type checker resolved. Nothing is matched by bare name, and there is no first-candidate fallback.

**Architecture:** `internal/graph` emits each endpoint's declared name, its receiver as written in source (formatted by the parser's own function), and its declaring file. `internal/indexer` rebuilds the SCIP id that `toSymbolRecord` stored and looks it up in one map per run. An id with no row means no edge.

**Tech Stack:** Go 1.26, `golang.org/x/tools` v0.44.0 (`go/packages`, `go/ssa`, `callgraph/cha`), pgx, Postgres integration tests.

**Spec:** `docs/superpowers/specs/2026-11-30-go-edge-exact-match-design.md`

## Global Constraints

- Branch `fix/go-edge-exact-match`. Commit messages are one concise line, with no body and no attribution trailer.
- There are no schema or migration changes and no MCP or CLI contract changes.
- Go `calls` keep `callgraph`/`inferred`, and `implements` keep `parser`/`extracted` (`edgeProvenance`, unchanged).
- C#/Python (`provenance = 'syntax'`) behavior is unchanged.
- `lens-mcp` and `lens-tui` stay `CGO_ENABLED=0`. `internal/parser` is pure Go, so `internal/graph` may import it.
- Errors are wrapped as `fmt.Errorf("context: %w", err)`.

## Review Focus

1. **A method on a value receiver and one on a pointer receiver share a name in one package** (`E.Validate`, `*F.Validate`). Each call lands on its own symbol. Covered in Task 1 (graph) and Task 2 (integration).
2. **Two `package main` directories hold same-named helpers** (`cmd/one.run`, `cmd/two.run`). Each `main` calls its own `run`. Covered in Tasks 1 and 2.
3. **A call to a generic method instance** (`Cache[string,int].Get`) resolves to the generic declaration `*Cache[K, V].Get()`. Covered in Tasks 1 and 2.
4. **A call from inside a closure** (`Run$1 → Helper`) stores no edge and does not crash. Covered in Tasks 1 and 2.
5. **The repo path is a symlink** (macOS `t.TempDir()` lives under `/var`, which links to `/private/var`). The directory is computed with the indexer's existing `relativeToRepo`, the same function the parse path already uses on `go/packages` filenames. The Task 2 integration test runs under `t.TempDir()`.

---

### Task 1: Graph emits exact endpoint identity

**Files:**
- Modify: `internal/parser/parser.go` (`exprString` around line 326; add an exported wrapper)
- Modify: `internal/graph/graph.go` (`Edge`, `extractCallEdges`, `extractImplementsEdges`; delete `cleanFuncName`)
- Test: `internal/parser/parser_test.go`, `internal/graph/graph_test.go`

**Interfaces:**
- Produces: `func parser.ReceiverString(expr ast.Expr) string`, which returns exactly what `extractFunc` stores in `Symbol.Receiver`.
- Produces: `graph.Edge` gains `SourceRecv, TargetRecv string`. This is the receiver as `parser.ReceiverString` writes it, and `""` for functions and types. `SourceName`/`TargetName` become the declared identifier (`decl.Name.Name` / the type name). `SourceFile`/`TargetFile` become the absolute path of the file that declares the endpoint. `EdgeType` and the `imports` edges are unchanged.

- [ ] **Step 1: Write the failing parser test** `TestReceiverString_MultiTypeParams`. It parses `package a; type Cache[K comparable, V any] struct{}; func (c *Cache[K, V]) Get() {}` and asserts the `Get` symbol's `Receiver == "*Cache[K, V]"`. It also asserts `ReceiverString` gives the same result on that receiver's AST expression. Today it yields `*ast.IndexListExpr`.

- [ ] **Step 2: Run** `go test ./internal/parser -run TestReceiverString` and expect FAIL.

- [ ] **Step 3: Implement.** Add an `*ast.IndexListExpr` case to `exprString` (`X` + `[` + indices joined with `", "` + `]`) and an `*ast.ParenExpr` case (the inner expression). Add `ReceiverString(expr ast.Expr) string`, which calls `exprString`, and have `extractFunc` call it.

- [ ] **Step 4: Run** `go test ./internal/parser` and expect PASS.

- [ ] **Step 5: Write the failing graph test** `TestBuild_ExactEndpoints`. Use `writeFile` and this module:

```go
// go.mod: module example.com/x  (go 1.26)
// a/a.go
package a
type Cache[K comparable, V any] struct{ m map[K]V }
func (c *Cache[K, V]) Get(k K) V { return c.m[k] }
type Validator interface{ Validate() error }
type E struct{}
func (E) Validate() error { return nil }
type F struct{}
func (*F) Validate() error { return nil }
func Run() {
	c := &Cache[string, int]{m: map[string]int{}}
	_ = c.Get("x")
	_ = E{}.Validate()
	_ = (&F{}).Validate()
	func() { Helper() }()
}
func Helper() {}
// cmd/one/main.go and cmd/two/main.go, identical:
package main
func main() { run() }
func run()  {}
```

Key each `calls`/`implements` edge as `relDir(SourceFile)|SourceRecv|SourceName -> relDir(TargetFile)|TargetRecv|TargetName type`, where `relDir` is the file's directory relative to the temp dir (resolve both with `filepath.EvalSymlinks`). Assert the set equals exactly:

```
a||Run -> a|*Cache[K, V]|Get calls
a||Run -> a|E|Validate calls
a||Run -> a|*F|Validate calls
cmd/one||main -> cmd/one||run calls
cmd/two||main -> cmd/two||run calls
a||E -> a||Validator implements
a||F -> a||Validator implements
```

There is no edge from or to `Run$1` and none into `Helper`.

- [ ] **Step 6: Run** `go test ./internal/graph -run TestBuild_ExactEndpoints` and expect FAIL. The new fields don't exist yet, and the generic call is missing.

- [ ] **Step 7: Implement** `func declOf(fn *ssa.Function, fset *token.FileSet) (name, recv, file string, ok bool)` in `graph.go`, and use it for both the caller and the callee in `extractCallEdges`:
  - Resolve `o := fn.Origin()`, falling back to `fn`.
  - Return `ok=false` when `o.Parent() != nil` (a closure), or when `o.Syntax()` is not an `*ast.FuncDecl` (wrappers, bound methods and other synthetics).
  - Otherwise `name = decl.Name.Name`.
  - `recv = parser.ReceiverString(decl.Recv.List[0].Type)` when `decl.Recv` is set.
  - `file = fset.Position(decl.Pos()).Filename`.

  Drop the current `Synthetic != ""` skips for the callee: generic instances are synthetic and must resolve through `Origin()`. The `init` skip stays. `extractImplementsEdges` sets `SourceRecv`/`TargetRecv` to `""`, and its files already come from the declaration. Delete `cleanFuncName`.

- [ ] **Step 8: Run** `go test ./internal/graph ./internal/parser` and expect PASS. `TestBuild` must still pass unchanged.

- [ ] **Step 9: Commit**

```bash
git add internal/parser internal/graph
git commit -m "fix(graph): emit each Go edge endpoint's declared name, receiver and file"
```

---

### Task 2: Indexer matches Go edges by SCIP id

**Files:**
- Modify: `internal/indexer/indexer.go` (`storeGoEdges` ~line 970, `toSymbolRecord` ~line 1290; delete `matchSymbol` ~line 1265)
- Test: `internal/indexer/indexer_test.go` (replace `TestMatchSymbol` and its copy helpers, lines ~65–140), `internal/indexer/indexer_integration_test.go`

**Interfaces:**
- Consumes: `graph.Edge{SourceName, SourceRecv, SourceFile, TargetName, TargetRecv, TargetFile, EdgeType}` from Task 1. Also `(*storage.DB).GetSymbolIDsByLanguage(ctx, "go") (map[string]int64, error)` (existing; definition rows, `roles = 1`) and the existing `relativeToRepo(repo, abs string) (string, error)`.
- Produces: `func goScip(dir, recv, name string) string`, which returns `go . <dir> . <name>` when `recv == ""` and `go . <dir> . <recv>.<name>()` otherwise. `toSymbolRecord` uses it: it passes `s.Receiver` when `s.Kind == "method"` and `""` otherwise. The stored ids are unchanged except for the multi-type-parameter receivers fixed in Task 1.

- [ ] **Step 1: Write the failing unit test** `TestGoScip`, a table test:

```
("internal/storage", "",             "Connect")  -> "go . internal/storage . Connect"
("internal/storage", "*DB",          "Close")    -> "go . internal/storage . *DB.Close()"
("a",                "*Cache[K, V]", "Get")      -> "go . a . *Cache[K, V].Get()"
(".",                "",             "main")     -> "go . . . main"
```

Delete `TestMatchSymbol`, `symbolCandidate`, `storageSymbolRecord` and `matchSymbolTest`. They test a copy of the logic, not the real function.

- [ ] **Step 2: Run** `go test ./internal/indexer -run TestGoScip` and expect FAIL (undefined).

- [ ] **Step 3: Implement** `goScip` and route `toSymbolRecord` through it. Rewrite `storeGoEdges`:
  - Load the id map once.
  - For each `calls`/`implements` edge, compute each endpoint's dir as `filepath.Dir` of `relativeToRepo(idx.repo, file)`, converted with `filepath.ToSlash`.
  - Look up `goScip(dir, recv, name)` for both ends.
  - Skip the edge when either id is missing or the path is outside the repo, and count it as `no_symbol_row`.
  - Skip every `imports` edge and count it as `imports_skipped`.
  - Log the two counts with `logger.Info("skipped go edges", ...)` when either is non-zero.
  - Delete `matchSymbol`. `storeGoEdges` no longer calls `GetSymbolByName`. Leave that function, since other callers use it.

- [ ] **Step 4: Run** `go test ./internal/indexer` and expect PASS.

- [ ] **Step 5: Write the integration test** `TestIndexer_GoEdgesExact` in `indexer_integration_test.go`. Use `tempRepo` with Task 1's module (`go.mod`, `a/a.go`, `cmd/one/main.go`, `cmd/two/main.go`), `scratchIndexDB(t, "ix_goexact")` and `runIndexer(..., true)`. Assert that `edgeRows(t, db, "ss.language = 'go'")` equals exactly:

```
go . a . E|go . a . Validator|implements|parser|extracted||
go . a . F|go . a . Validator|implements|parser|extracted||
go . a . Run|go . a . *Cache[K, V].Get()|calls|callgraph|inferred||
go . a . Run|go . a . *F.Validate()|calls|callgraph|inferred||
go . a . Run|go . a . E.Validate()|calls|callgraph|inferred||
go . cmd/one . main|go . cmd/one . run|calls|callgraph|inferred||
go . cmd/two . main|go . cmd/two . run|calls|callgraph|inferred||
```

If Postgres renders the empty confidence and properties columns differently, adjust only those trailing columns. The ids and edge types are the contract. Use the sort order `edgeRows` returns (`ORDER BY 1`), and compare with `diffLines` on failure.

- [ ] **Step 6: Run** `make test-int` (or `go test -tags integration ./internal/indexer -run 'TestIndexer_'`, which needs the compose Postgres). Expect PASS, including `TestIndexer_GoRowsUnchanged` and `TestIndexer_Polyglot`.

- [ ] **Step 7: Commit**

```bash
git add internal/indexer
git commit -m "fix(indexer): match Go edges to symbols by exact SCIP id, no name fallback"
```

---

### Task 3: Measure on ProjectLens, update docs, run the gate

**Files:**
- Modify: `docs/tasks.md` (P0 row at line 34; the P2 imports row at line 41; the "Next" list around line 317)
- Modify: `docs/internals.md` (line 88; writers table lines 162–163)

- [ ] **Step 1: Measure before and after on the same source.**
  1. Make two worktrees of `main` at `63794a3` under the scratchpad: `pl-a` and `pl-b`.
  2. Build `lens` from `main` (before) and from this branch (after).
  3. Write a scratch registry with two workspaces: `glbefore`, whose repo is `pl-a`, and `glafter`, whose repo is `pl-b`.
  4. With the URL in `PROJECTLENS_DATABASE_URL` (env, not argv), run `lens --registry R --workspace <ws> migrate` and then `reindex` with each binary.
  5. In each member schema, run `SELECT edge_type, provenance, count(*) FROM edges GROUP BY 1,2 ORDER BY 1,2`. Also collect three example `calls` edges that existed before and now point at a different target (join `symbols` for the `scip_symbol` values).
  6. Drop the four scratch schemas and remove the worktrees.

- [ ] **Step 2: Update `docs/tasks.md`.**
  - Replace the P0 row with a done entry: the before/after table and the three examples, linking the design doc.
  - On the P2 imports row, note that Go `imports` edges are no longer stored.
  - Add a `P3` row: "Credit calls made inside Go closures to the enclosing function (`ssa.Function.Parent`)".
  - Update the "Next" list.

- [ ] **Step 3: Update `docs/internals.md`.**
  - Line 88: Go edges match their symbols by exact SCIP id, built from the declaring file's directory, the receiver and the name. A generic instance resolves to its declaration, and there is no fallback.
  - Writers table: `imports` leaves the `parser` row, with a note that Go `imports` edges are not stored (see `tasks.md` P2).

- [ ] **Step 4: Run the gate.**
  - `gofmt -l .` prints nothing.
  - `make build test vet`.
  - `go vet -tags integration ./... && go vet -tags smoke ./...`.
  - `CGO_ENABLED=0 go build ./cmd/lens-mcp ./cmd/lens-tui`.
  - `make smoke`.

  All must pass. The smoke test's Go assertion (`NewWidget` callers include `main`) must still hold.

- [ ] **Step 5: Commit**

```bash
git add docs/tasks.md docs/internals.md
git commit -m "docs: record exact Go edge matching and its edge-count change"
```
