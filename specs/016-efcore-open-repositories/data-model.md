# Data Model: SQL Tables Through Generic Repositories Used Without a Subclass

No migration, no new column or property. The tables of [spec 013](../013-django-model-tables/data-model.md) hold
these facts too.

## Stored

- `orm` edges from the function that holds a use to the entity's table, `inferred` or `ambiguous`, with
  `properties.via` and `via_scip` naming the repository function.
- `model_tables_meta.version`: `4`. Members with an older version need a re-index (FR-016).
- `model_tables_meta.metrics.unattached.generic_entity`: smaller; what still counts is FR-017 and FR-018.

## In memory (`efcore`)

- Binding of a type parameter: none, inherited, **by a use**, closed ([research.md](research.md) R2).
- Instance: the type arguments a use names.
- Registration: interface, class, and whether it is for every entity or for the arguments written.
- Access: the generic classes a use went through, for FR-017.

## Rules

| Rule | Where |
|---|---|
| An access of a use is never `extracted` and always has `via` | reader |
| One place in the source counts once per reason | reader |
| An access of a use has `for_classes` only inside a base function (FR-005) | reader |
