# Data Model: Cross-Repository Data Consumers

Storage changes, in-memory facts and the join's output. Decisions are in [research.md](research.md).

## Migration 013_data_links (every member schema)

```text
outbound_calls                                     -- new, replaced each code run (R2, R9)
  id                BIGSERIAL PRIMARY KEY
  source_type       TEXT NOT NULL CHECK (source_type IN ('symbol','file'))
  source_id         BIGINT NOT NULL                -- symbols.id or files.id
  language          TEXT NOT NULL                  -- 'csharp' | 'python'
  name              TEXT NOT NULL                  -- called simple name
  line              INT  NOT NULL
  mode              TEXT NOT NULL CHECK (mode IN ('qualified','member'))
  targets           TEXT[] NOT NULL                -- 'module:Receiver.Path' | 'module:' | 'module:*'
  local_candidates  INT  NOT NULL DEFAULT 0        -- member mode only (FR-003)
  bound_types       INT  NOT NULL DEFAULT 0        -- distinct types the receiver is bound to, >= 2, else 0 (T027)
  INDEX (language, name)
  INDEX (source_type, source_id)

python_reexports                                   -- new, replaced each code run (R3)
  module         TEXT NOT NULL                     -- the importing module or package, e.g. shop_lib
  name           TEXT NOT NULL                     -- exported name or '*'
  target_module  TEXT NOT NULL                     -- e.g. shop_lib.db
  target_name    TEXT NOT NULL                     -- e.g. MainDb, or '*'
  file_path      TEXT NOT NULL
  line           INT  NOT NULL
  UNIQUE (module, name, target_module, target_name)

symbols
  + data_excluded BOOLEAN NOT NULL DEFAULT false   -- set by the data step (R4)
```

- The down migration drops both tables and the column.
- Targets are `<module or namespace>:<receiver chain>`; an empty receiver means a module-level
  function (`m:`), `*` any type's member in that module (member mode). Python member mode also
  lists `m.x:*` for `from m import x`.
- `outbound_calls` is written only by the data step (a declared workspace); without a
  declaration the step clears both tables and resets `data_excluded`.
- `bound_types` is set only when the receiver's bindings give it two or more types (FR-002,
  R2 way 3/5). The join treats a call with `bound_types > candidates` as having `bound_types`
  candidates, so it is never linked: the column only blocks a link, never makes one.
- Batch inserts use `COPY` (Postgres parameter limits).

## In-memory facts

```go
// internal/syntax/resolve
type Outbound struct {
    Language        string
    SourceScip      string   // "" for module-level code: File is the source
    File            string
    Name            string
    Line            int
    Mode            string   // "qualified" | "member"
    Targets         []string // as stored
    LocalCandidates int
    BoundTypes      int      // T027: >= 2 when the receiver is bound to several types, else 0
}
type Reexport struct{ Module, Name, TargetModule, TargetName, File string; Line int }

// Resolve keeps its signature; ResolveLinks returns edges, outbound calls and
// re-exports in one pass (the edges are identical to Resolve's).
func ResolveLinks(files []syntax.FileResult, cap int) ([]Edge, []Outbound, []Reexport)
```

Binding facts the extractors emit in every run, with or without `Facts` (T026/T027, `internal/syntax`):

```go
const ExprCond = "cond"  // c ? a : b, a if c else b: Args [a, b]; the condition is not kept
const ExprNull = "null"  // C# null, Python None: binds no type
type Local struct {  // a name bound in a function (T026): FromSymbol, Name, Line; it
                     // carries no value: a value assigned is an Assign
    Declared bool     // a declaration that binds no value of its own (annotation, typed local)
    Union    []string // a Python union annotation's members (A | B, Union[A, B], Optional[A | B];
                      // None dropped, two or more), on a declaration or a parameter
}
type Field struct {  // a field binding: class-body x = v / x: T, self.x = v, this.x = v,
                     // a C# field or property initializer, a C# object initializer's X = v
    FromSymbol int     // the binding member, the class (Python class body) or the C# field symbol
    Name       string
    Value      *Expr    // nil for an annotation without a value
    Union      []string
    Line       int
    Owner      string   // C# `new T { X = v }`: the field is T's (as written)
    Outside    bool     // x.f = v, self.a.f = v: another object's field, of a type nobody wrote
}
// FileResult gains Fields []Field.
```

The resolver's binder (`internal/syntax/resolve/bindings.go`) collects a name's bindings
flow-insensitively: every `x = A()`, both branches of a conditional and every union member is
a type; `null`/`None` binds none; a parameter, loop target or other call is an unknown value
(one more type unless a union annotation bounds it), and a parameter annotated with a union
holds one of its members. Locals use the function's bindings, module-level names the
module's. A field uses the bindings of its class, the class's indexed bases and its subtypes;
a field assigned a parameter takes that parameter's union members (no type without one); an
Outside binding of a field so named in the project adds an unknown value.

The indexer maps `SourceScip` to a symbol row exactly as `dataEdges` maps access sources
(skipping shared SCIP ids), and a module-level call to its file row.

## The join (internal/datalink, pure Go)

Inputs per member (fetched by `lens-mcp` fan-outs): helper lines (`storage.DataAccessLine` +
package and language of the source symbol), outbound calls by name, re-exports, definitions by
name (package, receiver, name, symbol id, scip, `data_excluded`), defined packages.

```go
type Helper struct {        // one stored read/write line of a symbol source
    Repo, Language, Package, Receiver, Name, Scip string
    SymbolID int64
    Node     storage.DataNode
    Direction string         // read | write
    Class     string         // extracted | inferred
    Hops      int
    Via, ViaScip string      // the method that touches the container
}
type Linked struct {         // one consumer line
    Repo string; SourceType string; SourceID int64; Line int
    Node storage.DataNode; Direction string
    Hops int; Via, ViaScip, Calls, ViaRepo string
}
type UnresolvedCall struct {
    Repo, Symbol, FilePath, Name string; Line, Candidates int
    Nodes []storage.DataNode // containers some candidate reaches
}
```

Rules (FR references):

| Rule | Where |
|---|---|
| exactly one definition group across members + `local_candidates` = 0 (member mode only) → link | FR-002, FR-003, R5.5 |
| a member-mode fallback is skipped when the qualified call at its call site matches a definition or names a defined module or type | FR-003, R2 |
| overload group links only with identical (node, direction) sets | FR-005, R4 |
| re-export expansion, visited set, depth ≤ 8 | FR-004, R3 |
| helper class extracted/inferred only, never references or ambiguous | FR-007, FR-008 |
| total hops = helper hops + 1 + consumer level ≤ 3 | FR-010, R6 |
| consumer callers along inferred `calls` edges, excluded callers skipped | FR-009, R5.6 |
| stored line beats linked line per (repo, source, direction) by `Preferred` | FR-011, R5.7 |

## Output: payload additions

See [contracts/mcp-tools.md](contracts/mcp-tools.md). Linked lines are `DataLine`s with
`confidence_class = inferred`, `provenance = data_access`, and the new `via_scip`, `calls`,
`via_repo` fields.
