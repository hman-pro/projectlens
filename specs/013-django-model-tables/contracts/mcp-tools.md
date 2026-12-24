# Contract: MCP tools and status

All changes are additive.

## `get_data_context`, `list_data_containers`, `get_symbol_context`

- A mapped table has `kind: "sql"` and no `database`. Joined with a migration table it has that
  table's `kind` and `name`; `kind: "sql"` and the migration's kind both find it.
- Lines from models have `provenance: "orm"`. `via` and `via_scip` name the project method an access
  goes through; `hops` is absent.
- Ambiguity between members lists `repo` in `candidates`, as for migration tables.
- `get_data_context` gains `models[]`: `{repo, model, file_path, line, name_source}`, the classes that
  map the answered table. Absent when none does.
- An `orm` line never produces a line in another member and never appears in `unresolved_calls`.
- `list_data_containers`: a mapped table carries `repo`, as a migration table does.
- `get_data_context` and `list_data_containers` gain `model_tables_missing[]`: members in scope whose
  model facts are missing or old and that hold Python files. Absent when empty.
- The not-found text also names model classes and `lens reindex` as a source of tables.

## `index_status` and `lens status` (`--json` and text)

Each indexed member gains `model_tables`:

```json
{"tables": 334, "models_without_table": 1, "accesses": 5012, "unattached": {"unknown_model": 41}}
```

`null` when the member's facts are missing or old (re-index it); absent when it is not indexed.
Text: `model tables: 334 (1 model without a table name), 5012 accesses, 41 unattached (unknown_model=41)`,
the reasons sorted by name and left out when nothing is unattached, or `model tables: unknown, re-index`.
