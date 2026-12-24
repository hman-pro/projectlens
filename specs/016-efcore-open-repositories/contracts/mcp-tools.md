# Contract: answers with generic repositories used without a subclass

Payload shapes are those of [spec 014](../../014-efcore-model-tables/contracts/mcp-tools.md) and
[spec 015](../../015-efcore-generic-bases/contracts/mcp-tools.md). No key is added or removed.

| Where | Change |
|---|---|
| `get_data_context` `repos[].lines[]`, `reference_lines[]` | also functions that reach the table through `IRepository<Order>`; `via` and `via_scip` name the repository function |
| `get_symbol_context` `data_access[]` | the same, on the calling function; not on the repository function |
| `list_data_containers` | counts include these functions |
| `index_status`, `lens status` | `unattached.generic_entity` is smaller; `model_tables` is `null` (re-index needed) for facts older than version 4 |
| `model_tables_missing[]` | also members with facts of version 3 |

Example line for the orders table:

```json
{"direction": "write", "symbol": "OrderController.Delete", "kind": "method", "line": 41,
 "confidence_class": "inferred", "provenance": "orm", "via": "Repository.Remove",
 "via_scip": "scip-..."}
```

A function that both reads and writes the table is one line, `both`, with one `via`.
