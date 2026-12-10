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

Exit codes unchanged. The text summary adds one line per member with the path-state counts and one
line for the host map.

## `lens eval-http` (hidden, experimental)

- The JSON report's per-case entries gain `path_state`, `path_source`, `covered` (bool) and
  `not_ruled_out` (size of the expected endpoint's cannot-be-ruled-out part); totals gain
  `covered` and `not_ruled_out_median`, `not_ruled_out_p90` over labelled link cases.
- `lens eval-http candidates` gains `--shortlist-size N` (default 20; 0 lists every endpoint) and
  prints each caller's path state and source in its comment block.
