# MCP contracts: cross-service HTTP links

All three read the workspace catalog only. Key sets are pinned in
`internal/mcpserver/types_test.go`.

## Shared shapes

`HTTPCaller` (one call):

```json
{
  "repo": "storefront", "file": "shop/billing_client.py", "line": 14,
  "symbol": "get_invoice", "scip_symbol": "…", "method": "GET",
  "url_expr": "f\"{BILLING_URL}/invoices/{id}\"",
  "label": "matched | model_linked | possible | unresolved | external",
  "provenance": "http_rule | http_model", "confidence_class": "inferred | ambiguous",
  "confidence": 1.0, "model": "nimble:9b", "model_digest": "sha256:…",
  "evidence": "…redacted material…", "model_note": "none",
  "rank": 2, "external_host": "api.example.com", "facts_commit": "abc1234",
  "endpoint": "billing-api|/invoices/{}|GetInvoice"
}
```

Fields that do not apply are omitted (`omitempty`): `rank` only in an unresolved list,
`external_host` only for external, `endpoint` (the identity of the endpoint reached) only for linked
calls (matched, model_linked, possible), model fields only when the model decided, `evidence` only for
model outcomes.

`HTTPEndpoint`:

```json
{ "identity": "billing-api|/invoices/{}|GetInvoice", "repo": "billing-api",
  "methods": ["GET"], "route": "/invoices/{id}", "handler": "GetInvoice",
  "scip_symbol": "…", "file": "Controllers/InvoicesController.cs", "line": 21,
  "facts_commit": "def5678" }
```

`members_without_facts`: `["legacy-api"]` on every answer whose scope includes such a member
(FR-016a); the text rendering says "legacy-api: no HTTP facts, re-index".

## Tool `get_http_links`

Arguments:

| Name | Type | Notes |
|---|---|---|
| `mode` | string, required | `callers`, `dependencies`, `dependents`, `map` |
| `repo` | string | member; for `dependencies`/`dependents` it defaults to the home member on a per-repo endpoint and is required on the workspace endpoint (one member, not `*`); required with `method`+`route` |
| `symbol` | string | `callers`: handler SCIP id or name |
| `method`, `route` | string | `callers`: route as template or concrete path (FR-020) |
| `unresolved_repo` | string | `callers`: list unresolved callers from this member only, uncapped (FR-019) |

`callers` payload:

```json
{ "mode": "callers", "endpoint": HTTPEndpoint, "ambiguous": false, "candidates": [HTTPEndpoint],
  "callers": { "matched": [HTTPCaller], "model_linked": [...], "possible": [...] },
  "unresolved": [HTTPCaller], "unresolved_total": 73, "unresolved_capped": true,
  "members_without_facts": [], "link_run": LinkRunView }
```

`ambiguous: true` → `endpoint` omitted, `candidates` lists the matches, `callers` empty.
No match → `not_found: true`. `unresolved` is ordered by `rank`, then repo/file/line, capped at 50
unless `unresolved_repo` is given.

`dependencies` payload (calls made by `repo`):

```json
{ "mode": "dependencies", "repo": "storefront",
  "endpoints": [ { "endpoint": HTTPEndpoint, "calls": [HTTPCaller] } ],
  "external": [ { "host": "api.example.com", "calls": [HTTPCaller] } ],
  "unresolved": [ { "call": HTTPCaller, "candidates": [HTTPEndpoint] } ],
  "members_without_facts": [], "link_run": LinkRunView }
```

`dependents` payload (who calls `repo`):

```json
{ "mode": "dependents", "repo": "billing-api",
  "members": [ { "repo": "storefront", "counts": { "matched": 3, "model_linked": 0, "possible": 1 } } ],
  "unresolved_candidates": 4, "members_without_facts": [], "link_run": LinkRunView }
```

`map` payload:

```json
{ "mode": "map",
  "edges": [ { "from": "storefront", "to": "billing-api", "counts": { "matched": 3, "model_linked": 0, "possible": 1 } } ],
  "self": [ { "repo": "catalog-api", "counts": { … } } ],
  "external": [ { "from": "storefront", "host": "api.example.com", "calls": 1 } ],
  "unresolved": [ { "repo": "storefront", "calls": 2 } ],
  "members_without_facts": [], "link_run": LinkRunView }
```

## `get_symbol_context` addition

New key `http` (omitted when the symbol neither serves an endpoint nor makes a call):

```json
"http": {
  "serves": [ { "endpoint": HTTPEndpoint,
                "counts": { "matched": 3, "model_linked": 0, "possible": 1, "unresolved": 2 },
                "callers": [HTTPCaller] } ],
  "calls": [HTTPCaller],
  "members_without_facts": []
}
```

`serves` and `calls` are always arrays (possibly empty); `members_without_facts` is omitted when
empty and comes from the latest completed link run (FR-016a).

`serves[].callers` lists at most 10 linked callers (matched first); the full list is
`get_http_links mode=callers`.

## `index_status` addition

New key `http_links` (`LinkRunView`, omitted before the first link run):

```json
"http_links": {
  "run_id": 12, "trigger": "index-all", "status": "completed",
  "started_at": "…", "completed_at": "…",
  "counts": { "matched": 40, "model_linked": 0, "possible": 9, "unresolved": 7, "external": 3 },
  "model": { "name": "nimble:9b", "digest": "sha256:…", "available": true, "enabled": true, "cutoff": null },
  "members": { "storefront": { "facts_commit": "abc1234" }, "legacy-api": { "no_facts": true } }
}
```

`run_id`, `trigger`, `status`, `started_at` and `completed_at` describe the latest run. `error`
(string) is present only when that run `failed`. `counts`, `model` and `members` come from the
latest completed run and are absent when there is none (only failed runs so far).
