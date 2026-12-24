# Contract: answers with EF Core tables

Payload shapes are [spec 013's](../../013-django-model-tables/contracts/mcp-tools.md). No key is added
or removed. What changes:

| Where | Change |
|---|---|
| `get_data_context` `models[].framework` | may be `efcore` |
| `get_data_context` lines, provenance `orm` | also C# functions; `via` names an extension method or an entity method |
| `list_data_containers`, `get_symbol_context` | also tables of EF Core entities and C# functions |
| `index_status`, `lens status`: `model_tables.unattached` | new reasons `generic_entity`, `raw_sql`, `no_table` |
| `model_tables_missing[]` | also members that hold C# files and have missing or old facts |
| `model_tables` | `null` (re-index needed) for facts of version 1 |
| tool descriptions | name EF Core beside Django |
