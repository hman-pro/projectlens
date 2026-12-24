# Data Model: SQL Tables Through EF Core Models

No migration. The tables of [spec 013](../013-django-model-tables/data-model.md) hold EF Core's facts.

## New values

- `mapped_models.framework`: `efcore`.
- `mapped_models.model`: the entity's qualified class name. An entity without a class in the member
  keeps the name the snapshot gives it, `file_path` `''` and `line` 0.
- `mapped_models.name_source`: `explicit` for a name the snapshot, `ToTable` or `[Table]` states,
  `default` for EF Core's rule, `builtin` for Identity's defaults, `unreadable`. An entity mapped to
  no table (a view, a query) has no row.
- One row per (entity, table): an entity whose snapshots disagree, or that two contexts map to
  different tables, has several. An extra table of an owned type or of a join is a row whose model is
  the owned type or the join as the source names it.
- `model_tables_meta.version`: `2`.
- `model_tables_meta.metrics.snapshots`: digest of the snapshot files read; `""` when there are none.
  Not shown in any answer.

## Unattached reasons

Spec 013's `unknown_model` (a set of an entity no context maps), `no_table_name`, `too_many_models`,
and new: `generic_entity` (the set's entity is a type parameter), `raw_sql`, `no_table` (the entity is
mapped to a view, a query or nothing).

## In memory

- `syntax.Node`: `Kind`, `Field`, `Text`, `Line`, `EndLine`, `Children`.
- `efcore.Input`: the C# `FileResult`s, the snapshot paths, `Source(path) ([]byte, error)`,
  `Parse(src) (*syntax.Node, error)`, the ambiguity cap.
- Result: `dataaccess.ORMResult`.
