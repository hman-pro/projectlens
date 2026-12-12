# MCP contract changes

Deliberate changes to agent-facing payloads (constitution VIII; no backward compatibility is owed
before v1, but `docs/operations.md` and the use-projectlens skill change in the same PR). A key-set
test pins every payload below.

## `HTTPCaller` (every caller and call in every `get_http_links` mode, and `get_symbol_context.http`)

```json
{
  "path_state": "several",
  "path_source": "field",
  "path_source_name": "orders_path",
  "path_values": 2,
  "path_patterns": ["/api/orders/*", "/api/invoices/*"]
}
```

- `path_state` gains `several`: a closed value set other than one own-function literal.
- `path_values` and `path_patterns`: present when the set is closed (`several`, and `resolved` from
  a value set). `path_patterns` is sorted and redacted.
- `path_open_reason`: present when the call is `partial` or `unresolved`: `unknown_binding`,
  `library_call`, `no_call_site`, `too_many_values`, `ambiguous_call`, `go`, or `no_value_sets` for
  facts from before this spec.
- Spec 010 kept the single pattern in storage only; `path_patterns` is the first pattern key in the
  payload (one element for an open call).

## `get_http_links mode=callers`

New request parameter `not_fit_repo` (string, optional): a member slug, or `*` for every member;
lists that part in full.

New payload keys:

```json
{
  "not_fit": [ /* HTTPCaller, only when not_fit_repo is given */ ],
  "not_fit_total": 37,
  "not_fit_by_member": {"storefront": 30, "billing-api": 7},
  "members_without_value_sets": []
}
```

- A call is in at most one part, checked in order `callers`, `unresolved`, `not_ruled_out`,
  `not_fit`.
- `not_fit`: every spec 010 rule for `not_ruled_out` passes except that no pattern of the call's
  closed value set may reach the route.

Text form, after the cannot-be-ruled-out block:

```text
Visible values do not fit (37: storefront 30, billing-api 7):
  These calls' values in their own member's code cannot reach this endpoint; they could still
  reach it through a value set outside that code. Pass not_fit_repo=<member> to list them.
```

With `not_fit_repo`, each listed call follows as in the cannot-be-ruled-out block, with its
patterns: `storefront/src/api.py:42 fetch GET [several 2; field orders_path] /api/orders/*, /api/invoices/*`.

## `get_symbol_context` http block

`calls[]` carry the `HTTPCaller` keys above; `serves[].counts` gains `not_fit`.

## `index_status.http_links`

Per member: `path_states` gains `several`; new `open_reasons` (every reason, zeros included) and
`value_sets` (bool), written together with `path_states`.
