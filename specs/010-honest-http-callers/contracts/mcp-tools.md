# MCP contract changes

Deliberate changes to agent-facing payloads (constitution VIII). Existing keys keep their meaning;
the new keys are additive. A key-set test pins every payload below.

## `HTTPCaller` (every caller and call in every `get_http_links` mode and in `get_symbol_context.http`)

New keys:

```json
{
  "path_state": "partial",
  "path_source": "parameter",
  "path_source_name": "url",
  "measured": {"precision": 0.84, "n": 19, "low": 0.62, "high": 0.94,
               "source": "bench/eval-http-oss CUTOFF.md, 2026-12-10"}
}
```

- `path_state`: `resolved`, `partial` or `unresolved`; always present.
- `path_source`, `path_source_name`: present when `path_state` is not `resolved` (`unknown` and no
  name for older facts).
- `measured`: present on linked callers (`matched`, `model_linked`, `possible`). Not measured
  (fewer than 10 measured links, or no entry for that label and decider; `model_linked` has none
  yet): `{"status": "not_measured"}`.
- Existing `confidence`, `provenance`, `confidence_class` and `rank` are unchanged.

## `get_http_links mode=callers`

New keys on the payload:

```json
{
  "not_ruled_out": [ /* HTTPCaller, with "label" set to the call's current outcome and
                        "endpoint" to its current link target, if any */ ],
  "not_ruled_out_total": 143,
  "not_ruled_out_by_member": {"storefront": 120, "billing-api": 23},
  "not_ruled_out_capped": true,
  "host_map_declared": false,
  "members_without_path_state": []
}
```

- `members_without_path_state` lists members whose facts carry no path sources (extractor version 1,
  or a run from before this spec): their calls cannot be narrowed. A member with no facts is not
  listed (it is in `members_without_facts`).
- Listed at most 50, ordered by literal segments shared with the route (most first), then member,
  file, line. `unresolved_repo` narrows this part to one member and lifts the cap, as it does for
  `unresolved`.
- A call appears in exactly one part: linked to this endpoint → `callers`; `unresolved` with this
  endpoint among its candidates → `unresolved`; otherwise, when it cannot be ruled out →
  `not_ruled_out`. A `possible` or `model_linked` call linked to another endpoint that lists this
  one among its candidates is in `not_ruled_out` whatever its path state.

Text form, after the unresolved block:

```text
Cannot be ruled out (143: storefront 120, billing-api 23; showing 50):
  storefront/src/api.py:42 fetch GET url [unresolved; parameter url] -> possible billing-api:...
  ...
This answer is not closed: 143 calls may reach this endpoint and are not linked to it.
Follow each path source in the code, or pass unresolved_repo=<member> to list one member in full.
No host map is declared; declaring http_links.members narrows this list (docs/operations.md).
```

## `get_symbol_context` http block

`calls[]` carry `path_state` and source; `serves[].counts` gains `not_ruled_out`.

## `index_status.http_links` and `lens status --json`

`HTTPLinkRunView` gains `host_map: {"declared": bool, "entries": int}` (absent without a completed
run, or for a run from before this spec) and, per member, `path_states: {"resolved": n, "partial":
n, "unresolved": n}` and `path_sources: bool`. The two member keys are written together (`false`
included) or both left out; a member with no facts has only `no_facts`.
