# Data Model: Honest Callers for an HTTP Endpoint

## Member facts (member schema, `http_calls.caller` JSONB)

`Resolution` (stored inside the caller JSON, `internal/httpeval/types.go`) gains:

| Field | JSON | Meaning |
|---|---|---|
| `State` | `state` | `resolved`, `partial` or `unresolved` (research R1) |
| `Pattern` | `pattern` | the caller's path with `*` for opaque parts, no scheme, host, query (R2); empty when `resolved` |
| `Source` | `source` | `parameter`, `local`, `field`, `call_result`, `unknown`; empty when `resolved` (R3) |
| `SourceName` | `source_name` | the parameter, local, field or callee name; empty when none |
| `BaseKey` | `base_key` | the config key the leading variable resolved through; empty when none |
| `BaseHost` | `base_host` | lower-cased host of the config base value when absolute; empty otherwise |

No member migration: the column is JSONB. `ExtractorVersion` becomes `"2"`. Version-1 facts load
with the derived state and empty new fields (R9).

## Catalog (`migrations/catalog/c003_http_path_state.up.sql`)

`http_link_calls` gains:

| Column | Type | Rule |
|---|---|---|
| `path_state` | `TEXT NULL` | CHECK in (`resolved`, `partial`, `unresolved`); NULL only for rows written before this migration |
| `path_source` | `TEXT NULL` | CHECK in (`parameter`, `local`, `field`, `call_result`, `unknown`) |
| `path_source_name` | `TEXT NULL` | |
| `path_pattern` | `TEXT NULL` | |
| `placed_repo` | `TEXT NULL` | the member the host map places the call in |

`http_link_endpoints` gains `template TEXT NULL`: the endpoint's raw route template (from the member
facts' `FactEndpoint.Template`), which `MayReach` needs because `norm` collapses catch-all parameters
(`{k:path}`) to `{}`. NULL for rows written before this migration (MayReach then uses `norm`).

Index: `http_link_calls_open_idx ON http_link_calls (path_state) WHERE path_state IS DISTINCT FROM 'resolved'`.
Rows are replaced on every link run, so the next run fills the columns; until then NULL state reads
as `unresolved` with source `unknown`.

`http_link_runs.summary` (JSONB) gains `host_map: {declared, entries}` and, per member,
`path_states: {resolved, partial, unresolved}` and `path_sources` (false for version-1 facts).

## Workspace config

`config.HTTPLinksConfig` gains `Members []HTTPMemberHosts` (`http_links.members`):

| Field | YAML | Rule |
|---|---|---|
| `Member` | `member` | a member slug of this workspace (checked at registry load) |
| `Hosts` | `hosts` | hosts or URLs (a URL is reduced to its lower-cased host) |
| `ConfigKeys` | `config_keys` | config keys as the extractor tracks them |

An entry needs at least one host or key; a host or key may appear in one entry only; a member's own
config must not carry `http_links.members`.

## Precision table (`internal/httplink/precision.go`)

`PrecisionEntry{Decider, Model, Digest, Label string; N int; Precision, Low, High float64; Source string}`.
`Decider` is `rules` or `model`; model entries match on name and digest. Lookup returns "not
measured" for no entry or `N < 10`.

## Derived, not stored

- **Cannot-be-ruled-out call** for endpoint E: a catalog call with `path_state` not `resolved`,
  outcome not `external`, `placed_repo` null or E's member, method compatible with E, not linked
  to E, not an `unresolved` call listing E as a candidate, and `MayReach(path_pattern, E.norm)`;
  plus any call linked `possible`/`model_linked` to another endpoint with E among its candidates.
  Ordered by shared literal segments with E (descending), then repo, file, line.
