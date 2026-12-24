# Contract: answers with generic base classes

Payload shapes are [spec 014's](../../014-efcore-model-tables/contracts/mcp-tools.md). Additive:

| Where | Change |
|---|---|
| `get_data_context` `repos[].lines[]`, `reference_lines[]` | new optional `for_classes: string[]`: the line is a function of a generic base class, and these are the subclasses it touches the table for |
| `get_symbol_context` `data_access[]` | the same optional `for_classes`, per table |
| `get_symbol_context` | at most 200 entries in `data_access[]`; new optional `data_access_count`, the full number, present only when the list is cut |
| `list_data_containers` | counts include these functions |
| `index_status`, `lens status` | `unattached.generic_entity` counts only what is still not attached; `model_tables` is `null` (re-index needed) for facts of version 1 and 2 |
| `model_tables_missing[]` | also members with facts of version 2 |

`for_classes` is absent when the function also touches the table in its own right. Names are class names
(`Outer.Inner` for a nested class), with namespace, then project in parentheses, only where needed to
tell two closing classes apart.

Example line for the orders table:

```json
{"direction": "write", "symbol": "Repository.DeleteAsync", "kind": "method", "line": 41,
 "confidence_class": "inferred", "provenance": "orm", "for_classes": ["OrderRepository"]}
```

In text the line ends in `for OrderRepository`. Callers of `DeleteAsync` are in no answer readers or
writers; `get_symbol_context` of the base function lists them.
