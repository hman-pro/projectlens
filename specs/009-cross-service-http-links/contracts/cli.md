# CLI contracts: cross-service HTTP links

## `lens index-links`

Runs the workspace link step alone. Workspace-scoped (`--registry`, `--workspace` as for other
commands); `--repo` is refused ("index-links is workspace-wide").

| Exit | When |
|---|---|
| 0 | a summary was produced, including with the model unavailable or off |
| 1 | the workspace cannot be opened, the catalog is unmigrated, the database is unreachable, or writing the link set fails |

`--json` prints the summary (the same object is stored in `http_link_runs.summary`):

```json
{
  "workspace": "http-demo", "run_id": 12, "trigger": "index-links",
  "counts": { "matched": 4, "model_linked": 0, "possible": 1, "unresolved": 2, "external": 1 },
  "decisions": { "sent": 3, "reused": 0, "errors": 0 },
  "model": { "name": "nimble:9b", "digest": "sha256:…", "enabled": true, "available": true,
             "reason": "", "cutoff": null },
  "redaction": { "config_dropped": 1, "stripped": 2, "masked": 1 },
  "members": { "storefront": { "facts_commit": "abc1234" }, "legacy": { "no_facts": true } },
  "duration_ms": 2412
}
```

`model.reason` is set when unavailable: `cannot connect`, `model not found`,
`no /v1/systemone route`, `3 consecutive timeouts or connection failures`. Text output: one line per count group plus a line per member without
facts ("legacy: no HTTP facts, re-index").

## Hooks on index commands

`bootstrap`, `reindex` and `index-all` (workspace-wide or `--repo`) run the link step after the
index body. They print `http links: <counts> (model <available|unavailable: reason|off>)` to
stderr, or `http links: failed: <error>`; their exit status is the index body's. `reindex
--dry-run` does not run it. No other command runs it.

## `lens status --json`

New key `http_links` (same `LinkRunView` as `index_status`), omitted before the first link run.
Text output adds `http links: run <id> <status> at <time>: <counts>; model <name> <available|…>`.
