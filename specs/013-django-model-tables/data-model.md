# Data Model: SQL Tables Through Django Models

## Migration 017 (member schema): `017_model_tables`

### `datastore_tables`

`origin` CHECK gains `model`. A mapped table is one row: `engine = 'sql'`, `database = ''`,
`name` = the table name (`schema.table` when the mapping names a schema), `catalog = ''`,
`catalog_member = ''`, `columns` NULL.

### `edges`

`provenance` CHECK gains `orm`. `reads_table`, `writes_table` or `references_table` from a `symbol`
or a `file` to a `datastore_table`; `properties` `{"line", "via"?, "via_scip"?}`.

### `mapped_models`: one row per model

| Column | Type | Meaning |
|---|---|---|
| `id` | BIGSERIAL PK | |
| `framework` | TEXT NOT NULL | `django` |
| `model` | TEXT NOT NULL | qualified class name |
| `table_id` | BIGINT NULL | the mapped table; NULL = name not readable |
| `name_source` | TEXT NOT NULL, CHECK (`explicit`, `default`, `builtin`, `unreadable`) | |
| `file_path`, `line` | TEXT, INT NOT NULL | the class; `''` and 0 for a built-in |

### `model_tables_meta`

| Column | Type | Meaning |
|---|---|---|
| `id` | SMALLINT PK, CHECK (id = 1) | single row; none = facts missing |
| `version` | TEXT NOT NULL | fact version, `"1"` |
| `metrics` | JSONB NOT NULL | `{"tables", "models_without_table", "accesses", "unattached": {reason: n}}` |

The down migration deletes `orm` edges and `model` rows before restoring the CHECKs.

## Unattached reasons

`unknown_model` (the name resolves to no model of the member), `no_table_name`, `abstract_model`,
`too_many_models` (above `resolution.ambiguity_cap`), `unknown_instance` (`save()` or `delete()` on a
name that some binding shows to be a model instance, while another binding is unknown, or on what a
project manager method returns when its body does not show a row of the model). A `save()` on a
name nothing connects to a model is not an access and is not counted.

## Lifecycle

The code stage replaces mapped tables, models, `orm` edges and the meta row in one transaction, after
the syntax edges and before the data step. Table ids stay stable by upsert; a table no model maps is
deleted with its edges. A source whose SCIP id several files declare, or that has no row, is skipped,
as for data access. The run logs the number skipped; they are in neither the `accesses` nor the
`unattached` metric.

## In memory

- `dataaccess.ORMResult`: `Models []MappedModel`, `Accesses []TableAccess`, `Unattached map[string]int`.
- `dataaccess.TableAccess`: file, enclosing symbol, line, table, direction, class, via, via SCIP id.
