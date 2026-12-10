# CLI contract changes

## `lens index-links --json` and `lens status --json`

The link run summary gains:

```json
{
  "host_map": {"declared": true, "entries": 2},
  "members": {
    "storefront": {"facts_commit": "abc123", "path_states": {"resolved": 40, "partial": 12, "unresolved": 31},
                   "path_sources": true}
  }
}
```

`path_states` and `path_sources` are written together (`path_sources: false` included) or both left
out; a member with no facts has only `no_facts`. In `lens status --json`, `host_map` is absent
without a completed run or for a run from before this spec. Exit codes unchanged. The text summary adds one line per member with the path-state counts and one
line for the host map.

## `lens eval-http` (hidden, experimental)

- The JSON report's per-case entries gain `path_state`, `path_source`, `covered` (bool) and
  `not_ruled_out` (size of the expected endpoint's cannot-be-ruled-out part); totals gain
  `covered` and `not_ruled_out_median`, `not_ruled_out_p90` over labelled link cases. Every case
  with a known caller reports its path state and source; `covered` and `not_ruled_out` are measured
  for link cases only (0 and false for `expect: none`).
- Each case also carries `wrong_rule_match_resolved` (bool): the rules decider linked the call to a
  different endpoint and its path is resolved. SC-001 sets these cases apart (the answer shows that
  wrong link). Totals gain `link_cases` and a `wrong_rule_match_resolved` count of them.
- Endpoints are keyed as the answer keys them: by identity, folded across registrations (methods
  unioned, any method if one registration has none), candidates and the rules target compared by
  identity.
- `lens eval-http candidates` gains `--shortlist-size N` (default 20; 0 lists every endpoint) and
  prints each caller's path state and source in its comment block.
