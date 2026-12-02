# Contract: MCP Tool Changes

Additive changes to spec 003's [`get_data_context`, `list_data_containers`](../../003-shared-data-containers/contracts/mcp-tools.md)
and `get_symbol_context`. No field is removed or renamed; tool names and arguments are unchanged.
`docs/operations.md` and the use-projectlens skill are updated in the same PR.

## `DataLine` (lines of `get_data_context`)

New optional fields, set on lines that a consumer gets through a helper in another project:

| Field | Type | Meaning |
|---|---|---|
| `via_scip` | string | Stable id of the method that touches the container (`via` names it). Also set now on spec 003's in-project inferred lines. |
| `calls` | string | Display name (`Class.method` / `func`) of the library function the consumer calls, when it differs from `via`. |
| `via_repo` | string | Repository that defines the helper. Absent on in-project lines. |

`hops` counts across the boundary (research R6). `confidence_class` is `inferred`.

Example line:

```json
{"direction": "read", "symbol": "OrdersApi.get_customer", "kind": "method",
 "scip_symbol": "…", "file_path": "src/orders_svc/api.py", "line": 41,
 "confidence_class": "inferred", "provenance": "data_access",
 "via": "MainDb.find_user", "via_scip": "…", "calls": "MainDb.load_profile",
 "via_repo": "shop-lib", "hops": 2}
```

## `get_data_context` payload

| Field | Type | Meaning |
|---|---|---|
| `unresolved_calls` | array (≤ 20) | Calls with several candidate helpers, one of which reaches this container. |
| `unresolved_call_count` | int | Full number of such calls. |

`unresolved_calls[]`: `{"repo", "symbol", "file_path", "line", "name", "candidates"}`.
Ordered by repo, file, line. Present on found, not-found and ambiguous answers alike, like
`unresolved`. Omitted when empty.

Readers and writers counts per repo include linked lines; the 200-line cap and `truncated`
apply to them (FR-016).

A repo-limited call (`repo` set) whose repo names none of the matched containers answers for the
containers its linked lines reach (found for one, ambiguous for several), so it agrees with a
repo-limited `list_data_containers` (FR-014). With neither stored nor linked lines in the repo it
stays spec 003's `not_found`. A repo-limited call whose repo has its own lines in one matched
container answers for that container only, although the repo may also reach a container of the
same name in another database through linked lines alone: `list_data_containers` with the same
`repo` lists both, and pass `database` to ask about the other (the counts then agree).

## `list_data_containers` payload

| Field | Type | Meaning |
|---|---|---|
| `unresolved_call_count` | int | Unresolved calls across the workspace (research R7). A call that matches no definition counts only when a member defines the type (or module) it names, and only without a `kind` or `database` filter. |

Container `readers` / `writers` and `repos` include linked consumers (FR-014). A container a
consumer reaches only through a library is listed for that consumer, also on a repo-limited call.
When `unresolved_call_count` is not 0, the text ends with:

```text
26 unresolved call(s): several helpers or no definition match; none is attributed.
```

## `get_symbol_context` `data_access` hits

`DataAccessHit` gains optional `hops`, `via_scip`, `calls`, `via_repo` with the same meanings. A
container the symbol reaches directly keeps its direct hit.

## Text output

A linked line is spec 003's line (direction, class, symbol, file and line) followed by the
helper, its repository, the function called (when it is not the helper) and the hops:

```text
  read  inferred  OrdersApi.get_customer  src/orders_svc/api.py:41  via MainDb.find_user (shop-lib), calls MainDb.load_profile, 2 hops
```

An answer with unresolved calls ends with (shown of total; the called name only, since the
call's qualifier is not stored):

```text
Unresolved calls (18 of 18): several helpers match; none is attributed
  billing-svc  StoreConsumer.LookupRecord  Users/StoreConsumer.cs:60  FindRecord → 2 candidates
  billing-svc  StoreConsumer.LookupAccount  Users/StoreConsumer.cs:68  FindAccount → 2 candidates
  billing-svc  StoreConsumer.CountEither  Users/StoreConsumer.cs:108  CountAll → 2 candidates
  billing-svc  StoreConsumer.CountReassigned  Users/StoreConsumer.cs:116  CountAll → 2 candidates
  billing-svc  StoreConsumer.SaveToRecordStore  Users/StoreConsumer.cs:126  SaveUser → 2 candidates
  billing-svc  RecordHolder.Save  Users/StoreConsumer.cs:143  SaveUser → 2 candidates
  billing-svc  RecordKeeper.Save  Users/StoreConsumer.cs:157  SaveUser → 2 candidates
  billing-svc  BaseRecordWriter.Save  Users/StoreConsumer.cs:171  SaveUser → 2 candidates
  billing-svc  RecordSlot.Save  Users/StoreConsumer.cs:190  SaveUser → 2 candidates
  orders-svc  user_from_either  src/orders_svc/consumers.py:266  find_user → 2 candidates
  orders-svc  user_from_own_or_library  src/orders_svc/consumers.py:293  find_user → 2 candidates
  orders-svc  user_from_module_db  src/orders_svc/consumers.py:305  find_user → 2 candidates
  orders-svc  user_from_mixed_db  src/orders_svc/consumers.py:317  find_user → 2 candidates
  orders-svc  EitherUsers.user  src/orders_svc/consumers.py:329  find_user → 2 candidates
  orders-svc  SwitchingUsers.user  src/orders_svc/consumers.py:341  find_user → 2 candidates
  orders-svc  UnionParamUsers.user  src/orders_svc/consumers.py:352  find_user → 2 candidates
  orders-svc  BaseUserReader.user  src/orders_svc/consumers.py:371  find_user → 2 candidates
  orders-svc  HeldUsers.user  src/orders_svc/consumers.py:387  find_user → 2 candidates
```

## Index metrics

`metrics.data` gains `outbound_calls` (rows stored) and `reexports` (rows stored).
