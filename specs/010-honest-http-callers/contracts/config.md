# Workspace config: `http_links.members`

Only in the workspace's `config_path` (the file that may also hold `datastore.data`). A member's
own config carrying it fails registry load.

```yaml
http_links:
  members:
    - member: billing-api                         # a member slug of this workspace
      hosts: [billing.internal, "http://billing-api:8080"]
      config_keys: [services.billing.base_url]
    - member: catalog-api
      config_keys: [catalog.url]
```

Rules:

- `member` must be a member of the workspace; error: `http_links.members[0].member "x" is not a member of workspace w`.
- Each entry needs at least one `hosts` or `config_keys` value.
- A URL in `hosts` is reduced to its lower-cased host (no port); hosts compare case-insensitively.
- `config_keys` compare exactly with the keys the extractor tracks (`http_config_values.key`).
  Those are dotted paths of two or more segments from a member's YAML or JSON config (for example
  `services.billing.base_url`); a key without a dot is rejected at load, because no call can carry it.
- Do not list a gateway host that fronts several members: every call through it would be confined to
  one member's endpoints.
- A host or key listed in two entries is an error naming both.
- Absent or empty: no placement; every answer says `host_map_declared: false`.

Effects: declared hosts are workspace hosts (calls to them are never `external`); a call whose base
host or config key matches one entry is placed in that member: its shortlist and rules see only
that member's endpoints, and it is ruled out for every other member's endpoints.
