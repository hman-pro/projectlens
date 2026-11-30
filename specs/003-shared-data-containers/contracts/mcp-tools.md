# Contract: MCP Tools

Breaking changes are allowed before v1 (FR-023). Each change below is documented in
`docs/operations.md` and `agent/skills/use-projectlens/SKILL.md` in the same PR and pinned by a
key-set test.

## `get_table_context` → removed

Replaced by `get_data_context`. No alias.

## `get_data_context` (new)

Who reads and writes one data container or SQL table, across every member of the workspace.

Arguments:

| Arg | Type | Required | Meaning |
|---|---|---|---|
| `name` | string | yes | Stored name: container name or table name (`edges`, `public.edges`). |
| `database` | string | no | Database; required to disambiguate a name in several databases. |
| `kind` | string | no | Store kind (`postgres`, `cosmos`, ...). |
| `repo` | string | no | Limit to one member; default every member (`*`). |

Matching: a node matches when its stored name (literal, or catalog value mapped at query time)
equals `name` (exact; for SQL tables, the existing schema-qualified or bare-name match, where an
exact table name in any member wins over `.<name>` suffix matches), and `database`/`kind` when
given. Matches fall into groups: a code container's `(kind, database)`, merged across members,
or one member's migration (SQL) table — each member's migration tables are its own database, so
the same table name in two members is two groups. When the matches span more than one group and
the filters (`database`, `kind`, `repo`) do not narrow them → ambiguous answer. Without
`database`, only a group the container definitely lives in counts (a migration table or at
least one non-ambiguous line), so ambiguous lines alone never make a name ambiguous; when no
group is definite, every group the ambiguous lines name is a candidate. A single-member
workspace answers SQL tables exactly as `get_table_context` did.

Structured payload:

```json
{
  "name": "users",
  "kind": "cosmos",
  "database": "main",
  "not_found": false,
  "ambiguous": false,
  "candidates": [ {"kind": "cosmos", "database": "main"}, {"kind": "cosmos", "database": "archive"},
                  {"kind": "postgres", "database": "", "repo": "orders-svc"} ],  // repo: migration tables only
  "columns": [ /* SQL tables only, TableColumn as before */ ],
  "repos": [
    {
      "repo": "orders-svc",
      "readers": 2, "writers": 1, "references": 0,
      "lines": [
        {
          "direction": "read",                 // read | write | both
          "symbol": "OrdersRepo.GetUser",      // "" for file-level
          "kind": "method",
          "scip_symbol": "csharp . ...",
          "file_path": "src/Orders/OrdersRepo.cs",
          "line": 42,
          "confidence_class": "extracted",     // extracted | inferred | ambiguous
          "provenance": "data_access",         // or sql_scanner
          "via": "SharedRecords.Upsert",       // inferred only: properties.via
          "hops": 1,                           // inferred only
          "candidate_databases": ["main","archive"] // ambiguous only: properties.candidate_databases
        }
      ],
      "reference_lines": [ /* same shape, direction "reference" */ ]
    }
  ],
  "unresolved": [ {"repo": "orders-svc", "catalog": "...", "member": "...", "file_path": "...", "line": 7} ],
  "truncated": false,
  "trust": {"worst_class": "inferred"},
  "scope": { /* ScopeReport, as other workspace tools */ }
}
```

Rules:
- `repos` sorted by repo slug; lines ordered by file then line. A symbol with both a read and a
  write edge to the node is one line with `direction: "both"` (line = the smaller line).
- Lines (all groups, readers/writers and references together) are capped at **200**;
  `truncated` is then true. `readers`, `writers` and `references` per repo are always the full
  counts. References are never counted as readers or writers.
- `ambiguous: true` → `candidates` (and `unresolved`), no lines. A migration table candidate
  carries `repo`: call again with that `repo`. `not_found: true` → only `unresolved`.
- `unresolved` lists catalog-named accesses (any member) whose catalog member has no value in
  any indexed member: they might be this container, so the agent is told. On an answer they are
  of the answer's kind; on `not_found` and `ambiguous` of `kind` when given, else of any kind.
  Capped at 20, with `unresolved_count` giving the total; both are omitted when there are none.
- An ambiguous line (database not determined) appears under every candidate database it names,
  and under no other.

Text output: one header line per container, one line per access
`  read  extracted  OrdersRepo.GetUser  src/Orders/OrdersRepo.cs:42`, a "References" sub-list,
then counts.

## `list_data_containers` (new)

Every data container and SQL table the workspace knows, grouped by database.

Arguments: `kind` (optional), `database` (optional), `repo` (optional, default every member).

Payload:

```json
{
  "databases": [
    {
      "kind": "cosmos", "database": "main",
      "containers": [
        {"name": "users", "readers": 3, "writers": 2, "references": 1, "repos": ["billing-svc","orders-svc","shop-lib"]}
      ]
    },
    { "kind": "cosmos", "database": "", "containers": [ /* unknown database (ambiguous over > 5) */ ] },
    { "kind": "postgres", "database": "", "containers": [
        {"name": "public.users", "repo": "orders-svc", "readers": 1, "writers": 0, "references": 0, "repos": ["orders-svc"]}
    ] }
  ],
  "unresolved_count": 0,
  "scope": { }
}
```

Counts are distinct (repo, symbol-or-file) per direction; a `both` symbol counts once as reader
and once as writer. Ambiguous edges count under each candidate database. A migration table is
its member's own: one entry per member, with `repo` (omitted on code containers, which merge
across members). Sorted by kind, database, name, repo.

## `get_symbol_context` (changed, additive)

Gains:

```json
"data_access": [
  {"direction": "read", "kind": "cosmos", "database": "main", "name": "users",
   "line": 42, "confidence_class": "extracted", "via": "", "candidate_databases": []}
]
```

From the target's outgoing `reads_table`/`writes_table`/`references_table` edges (both
provenances), catalog values mapped across the workspace. Sorted by kind, database, name.

## `index_status` (changed, additive)

Each member gains `data` (present only when the workspace declares data), from its latest code
run's metrics plus `unresolved`, computed at query time against every member's
`data_catalog_values`:

```json
"data": {"accesses": 12, "extracted": 9, "inferred": 2, "ambiguous": 1, "references": 1, "unresolved": 0}
```

The payload gains, at top level, `data_declarations_unmatched: ["catalogs[0] shop_lib.catalog.Containers", ...]`:
declaration entries that matched nothing in any member's latest code run. It is judged over
**every** workspace member, whatever the call's `repo` scope, when the workspace declares data
and every member has a latest code run that recorded its matches; it is then an array, `[]` when
everything matched. When it cannot be judged (a member missing, not ready, not indexed, or last
indexed before the declaration) the key is omitted. `lens status` (text and `--json`) reports
the same list under the same key.
