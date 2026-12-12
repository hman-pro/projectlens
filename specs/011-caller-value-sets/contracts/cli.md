# CLI contract changes

## `lens index-links --json` and `lens status --json`

Per member in the link run summary:

```json
{
  "path_states": {"resolved": 40, "several": 9, "partial": 12, "unresolved": 31},
  "open_reasons": {"unknown_binding": 20, "library_call": 8, "no_call_site": 9,
                   "too_many_values": 1, "ambiguous_call": 2, "go": 3},
  "path_sources": true,
  "value_sets": true
}
```

`open_reasons` and `value_sets` are written together with `path_states` or all left out. A member
with `value_sets: false` re-indexes once to get them. The text summary's per-member line adds
`several` and the open reasons. Exit codes unchanged.

## `lens eval-http` (hidden, experimental)

- Reads each member's stored HTTP call facts (value sets included) when their facts version is
  current; a stale or missing member fails the run with a message naming it, unless `--reextract`
  is given (text re-extraction as before spec 011; no value sets, said in the report).
- `eval-http candidates` lists every caller's shortlist from the same stored facts (the shortlist
  the link step stores, closed sets ranking reachable endpoints first), with the same version check
  and error; `--reextract` lists them from the checkout text as before spec 011.
- Per case: `path_state` may be `several`; new `path_values`, `path_open_reason`, `not_fit` (bool:
  the call is in the expected endpoint's `not_fit` part).
- Totals: `path_states` and `open_reasons` counts, `not_fit_link_cases` (link cases whose call is in
  `not_fit` for the true endpoint).
