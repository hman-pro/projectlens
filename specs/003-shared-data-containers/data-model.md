# Data Model: Shared Data Containers

Storage changes, in-memory facts and the recogniser's output. Decisions are in
[research.md](research.md).

## Migration 011_data_access (every member schema)

```text
datastore_tables
  + database        TEXT NOT NULL DEFAULT ''          -- '' = unknown / not applicable
  + catalog         TEXT NOT NULL DEFAULT ''          -- qualified catalog class, query-time mapping
  + catalog_member  TEXT NOT NULL DEFAULT ''          -- member identifier in that catalog
  + origin          TEXT NOT NULL DEFAULT 'migration' CHECK (origin IN ('migration','code'))
  - UNIQUE (name, engine)
  + UNIQUE (engine, database, name, catalog, catalog_member, origin)

data_catalog_values                                   -- new, replaced each code run
  id         BIGSERIAL PRIMARY KEY
  catalog    TEXT NOT NULL                            -- e.g. shop_lib.catalog.Containers
  member     TEXT NOT NULL                            -- e.g. users
  value      TEXT NOT NULL                            -- e.g. users (stored name)
  file_path  TEXT NOT NULL
  line       INT  NOT NULL
  UNIQUE (catalog, member)

edges.provenance CHECK  + 'data_access'
```

- `engine` is the store kind: `postgres` for migration tables (unchanged), the declared kind
  (for example `cosmos`) for containers.
- A container row has either `name` set (a literal container name) or `catalog`/`catalog_member`
  set with `name = ''`. Catalog-named accesses always use the catalog key, even when the catalog
  is in the same member (R6).
- `origin = 'code'` rows are deleted and re-created by the code stage; `origin = 'migration'`
  rows belong to the datastore stage, as today.
- The down migration restores `UNIQUE (name, engine)` after deleting `origin = 'code'` rows,
  drops the new columns and table, and restores the CHECK without `data_access` after deleting
  those edges.

## Edges written by the recogniser

| Field | Value |
|---|---|
| `source_type`, `source_id` | `symbol` (innermost enclosing definition) or `file` (module-level code, FR-009) |
| `target_type`, `target_id` | `datastore_table`, the node row |
| `edge_type` | `reads_table`, `writes_table` or `references_table` (readwrite = both read and write edges) |
| `provenance` | `data_access` |
| `confidence_class` | `extracted`, `inferred` (helper hop) or `ambiguous` (database not determined) |
| `confidence` | 1.0 extracted, 0.8 inferred, 1/n ambiguous |
| `properties` | `{"line": int, "via": "<Class.method>"?, "via_scip": "<scip>"?, "hops": n?, "candidate_databases": ["main","archive"]?}` — the single definition; contracts read these keys |

One edge per (source, node, edge_type): several accesses of one container by one symbol keep
one, ranked extracted over ambiguous over inferred, then the smallest line (then the fewest
hops). `references_table` is not written when the same source already has a read or
write edge to the node.

## In-memory facts (internal/syntax)

```go
// syntax.FileContext gains Facts bool: the extractor collects the three fact lists only when it
// is set (the indexer sets it when the workspace has a data declaration; SC-005).
// syntax.FileResult gains:
Calls     []Call      // every call expression, nested ones included (in a receiver chain or an argument)
Assigns   []Assign    // simple-name assignments (Python `x = ...`, C# `var x = ...` / `T x = ...` / `x = ...`)
Constants []Constant  // class-body string constants

const ( ExprName = "name"; ExprAttr = "attr"; ExprCall = "call"; ExprSubscript = "subscript";
        ExprString = "string"; ExprOther = "other" )
const MaxExprDepth = 6 // root is depth 1; a deeper node is ExprOther. Six keeps `self` in
                       // self.archive.containers[C.users].query_items(q) (five levels)

type Expr struct {
    Kind string   // one of the Expr* kinds
    Text string   // name; attr: member name; call: called simple name without generic args
                  // ("" when the callee is neither a name nor a member access: Recv then holds it);
                  // string: literal value as written between the quotes
    Key  string   // keyword-argument name (Python `k=v`, C# `k: v`), "" if positional
    Recv *Expr    // attr: object; call: object the method is called on (nil for a bare-name call); subscript: object
    Args []Expr   // call: arguments in order; subscript: the index expressions
}
type Call     struct { FromSymbol int; Expr Expr; Line int }   // Expr.Kind == "call"; Line of the called name
type Assign   struct { FromSymbol int; Target string; Value Expr; Line int }
type Constant struct { Class, Name, Value string; Line int }
```

- `a.b.c(x)` is `{call c, Recv: {attr b, Recv: {name a}}, Args: [x]}`; `a[i]` is
  `{subscript, Recv: a, Args: [i]}`. `containers(X).UpsertItemAsync(y)` yields two Call facts: the
  outer one (Recv is the inner call) and the inner one.
- Transparent: parentheses, `await`, C# `?.` (`x?.M()` is `x.M()`). `self`/`this`/`base` stay a
  `name` receiver, so a recogniser can tell self-calls apart.
- `string`: Python plain, r/u-prefixed, single/double/triple-quoted (f-, t- and b-strings are
  `other`); C# regular and verbatim `@"..."` (`""` unescaped); interpolated `$"..."` and raw
  literals are `other`. Escape sequences are kept as written.
- `Assign` only for a single simple-name target: Python in functions and at module level (a class
  body gives Constants instead); C# local declarations (including `using`/`for` declarators) and
  `x = ...` with the plain `=` operator.
- `Constant`: Python class-body `NAME = "literal"` (also annotated, any class including enums) in a
  class nested only in classes, `Class = <module>.<Class>[.<Nested>]`; C# `const string` and
  `static readonly string` fields with a literal initializer in a non-interface type,
  `Class = <Namespace>.<Outer>.<Type>` (`string?` included).

`FromSymbol` follows `Reference.FromSymbol` (-1 = module or file level). The existing `Refs` are
unchanged, so call resolution and Go output are untouched.

## Declaration (config.DataDeclaration)

Shape and validation: [contracts/config.md](contracts/config.md). In memory it is compiled
into lookup maps: catalogs by qualified and simple name, access classes by qualified name,
access methods by (class, name) and by name, SDK directions and getters by kind, excluded
classes and path globs.

## Recogniser output (internal/dataaccess)

```go
type NodeKey struct { Kind, Database, Name, Catalog, Member string }

type Access struct {
    FromSymbol int        // index into the file's Symbols, -1 = file
    File       string
    Line       int
    Node       NodeKey
    Direction  string     // "read","write","readwrite","reference"
    Class      string     // "extracted","inferred","ambiguous"
    Via        string     // inferred: helper display name "Class.method"
    ViaScip    string     // inferred: helper SCIP id
    Hops       int        // inferred: 1..3
    CandidateDatabases []string // ambiguous: candidate databases (empty for unknown database)
}

type Result struct {
    Accesses        []Access
    CatalogValues   []CatalogValue      // catalog, member, value, file, line
    MatchedDecls    []string            // declaration ids that matched something in this member
}

// Unresolved catalog members are a query-time notion (another member may define the value):
// index_status and get_data_context compute them across members from data_catalog_values.

func Recognise(files []syntax.FileResult, calls []resolve.Edge, decl *Compiled) Result
```

## Recognition rules (order per call fact)

1. Skip the fact if its file matches `exclude.paths`, its module/namespace is under
   `exclude.modules`, it sits inside an excluded class, or it sits in a declared catalog's file
   (the file that defines the catalog class: the class and its own definitions beside it, such
   as partition-key or index tables). A container passed in as a parameter is not followed
   (nothing is recorded).
2. **Access method:** callee name is a declared access method of the class bound by R7 and the
   declared container argument is a catalog member or literal → access with the method's
   direction; `none` → nothing.
3. **Container object:** callee name is an SDK method of the kind (declared or built-in) and
   its receiver is a container object: a getter call/subscript whose container argument is a
   catalog member or literal, or a local name assigned one in the same function → access with
   the SDK direction.
4. **Literal SDK call:** a getter called with a string literal whose receiver resolves to no
   access class → steps 3 with ambiguous database binding (R7 step 4 rules).
5. **Reference:** any other catalog-member expression of a declared catalog in a call argument
   or assignment value → `reference` direction, database from the enclosing access class if
   any, else ambiguous over the kind's databases.

A catalog member is an `attr` expression whose object resolves (same-module class, Python
`from m import C` / `import m as x`, C# `using` namespaces or same namespace) to a declared
catalog; any use inside that catalog's own file is ignored (rule 1).

## Lifecycle per code run (declaration present)

1. Parse (existing) → facts.
2. Resolve C#/Python calls (existing) → keep this run's `inferred` call edges in memory.
3. `dataaccess.Recognise`.
4. Storage, one transaction: upsert this run's nodes (ids stay stable); replace
   `data_catalog_values`; delete `data_access` edges; insert edges (batched); delete
   `origin='code'` nodes no edge references.
5. Record run metrics `data: {accesses, extracted, inferred, ambiguous, references, matched_decls}`.

Also on the "nothing to do" path (research R9: hop edges from an in-memory `resolve.Resolve`).
Without a declaration, steps 3–5 are skipped and existing `data_access` rows (from an earlier
declaration) are deleted once. Test files are never parsed (census), so FR-021 holds.
