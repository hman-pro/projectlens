# Data Model: SQL Tables Through Generic Base Classes

No migration. The tables of [spec 013](../013-django-model-tables/data-model.md) hold these facts too.

## Stored

- `edges.properties.for_classes` on `orm` edges: a sorted, non-empty list of closing class names. Present
  only when every access behind the function's edges to that table is one a base function makes for a
  closing class.
- `model_tables_meta.version`: `3`. Members with an older version need a re-index (FR-016).
- `model_tables_meta.metrics.unattached.generic_entity`: smaller; what still counts is FR-009.

## In memory

- `dataaccess.TableAccess.For []string`: closing classes of a base function's access, sorted; nil for any
  other access. One `TableAccess` per place, table, direction, class and `via`.
- In `efcore`: `tref.bind`, `instance.self` ([research.md](research.md) R1); on a value and an access the
  type parameter that is its entity, as (declaring type, name).

## Rules

| Rule | Where |
|---|---|
| An access with `For` is `inferred` or `ambiguous` | reader |
| The number of closing classes is no candidate count | reader |
| All edges of one (source, table) carry the same `for_classes`, or none | index step |
| A merged answer line names the union, or none if an edge has none | answers |
