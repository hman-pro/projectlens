# Contract: `configs/workspaces.yaml`

This file replaces `configs/projects.yaml`, which is now rejected (research R15). Lookup order and
path rules are in research R1.

```yaml
database_url: postgres://projectlens:projectlens@localhost:5433/projectlens?sslmode=disable  # optional
default_workspace: projectlens        # optional

workspaces:
  - slug: projectlens                 # demo: a one-repository workspace (FR-029)
    config_path: index.yaml           # relative to this file's directory
    repos:
      - slug: projectlens
        path: ..                      # the ProjectLens checkout

  - slug: mvision
    root: /Users/me/src/mvision       # discover git repositories below it
    discover:
      max_depth: 3                    # default 3
      include: ["**"]                 # doublestar, relative to root
      exclude: ["archive/**"]
    config_path: /Users/me/src/mvision-lens.yaml
    repos:                            # optional: extra members or overrides
      - path: /Users/me/src/legacy-billing
        slug: billing                 # defaults to the sanitized directory name
        config_path: billing.yaml     # may change include/exclude, not the embedding model or size
```

## Database URL

`database_url` is optional. The effective URL is `--db`, else `PROJECTLENS_DATABASE_URL`, else
`database_url`. When none is set, a command that connects fails with an error naming the three
sources. Never put a URL with a password in this file (constitution II): set
`PROJECTLENS_DATABASE_URL` from the OS keyring instead. `lens workspace init` writes `database_url`
only for a URL without a password, or for the compose default above (the local dev credential);
otherwise it omits the key and says so.

## Validation errors (exact wording is not a contract; the conditions are)

| Condition | Message gist |
|---|---|
| top-level `projects:` key | "old projects.yaml format … see docs/operations.md#workspaces", plus a converted example |
| no `workspaces` | at least one workspace is required |
| neither `root` nor `repos` | workspace needs `root` or `repos` |
| two members resolve to the same slug | "duplicate repo slug X in workspace W (paths A, B): set `slug:` on one of them" |
| one path in two workspaces | "repository P is in workspaces W1 and W2; a repository belongs to one workspace" |
| slug `mcp` or `workspace`, or a slug containing `__` (with `-` read as `_`, so `a--b` too) | reserved or invalid slug (`workspace` labels workspace-wide knowledge in MCP scope reports) |
| repo slug `home` | reserved slug (a scope report's `requested` says `home` for the home member) |
| derived schema invalid, over 63 bytes, or duplicated | names the schema and suggests `storage_schema:` |
| member embedding model or size differs from the workspace's | "member X uses embedding M/D; workspace W uses M'/D' (FR-005)" |
| `default_workspace` names no workspace | names the value |
