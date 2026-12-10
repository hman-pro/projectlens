# Data Model: Cross-Service HTTP Links

## Member schema (migration `015_http_facts`)

Written only by the facts step (research R1), replaced whole per member in one transaction.

### `http_facts_meta` (one row)

| Column | Type | Notes |
|---|---|---|
| `id` | `SMALLINT PK CHECK (id = 1)` | singleton |
| `commit_sha` | `TEXT NOT NULL` | commit of the code run that extracted the facts |
| `extractor_version` | `TEXT NOT NULL` | `httpeval.ExtractorVersion` + `RedactorVersion`; a mismatch re-extracts in the no-op path |
| `extracted_at` | `TIMESTAMPTZ NOT NULL` | |
| `metrics` | `JSONB NOT NULL` | files read/skipped, endpoints, calls, duplicates folded, config values kept/dropped, redaction counts |

No row = the member has no HTTP facts (FR-016a).

### `http_endpoints`

| Column | Type | Notes |
|---|---|---|
| `identity` | `TEXT PK` | `<norm>\|<handler>` (member prefix added in the catalog) |
| `language` | `TEXT` | |
| `methods` | `TEXT[] NOT NULL` | sorted; empty = any method |
| `template`, `norm` | `TEXT NOT NULL` | raw source template (matching) and normalised route |
| `shown_template`, `shown_handler` | `TEXT NOT NULL` | redacted display forms (prompts, answers) |
| `handler` | `TEXT NOT NULL` | raw handler text |
| `handler_scip` | `TEXT NULL` | resolved handler symbol (R3) |
| `file_path`, `line` | `TEXT`, `INT` | display only |

### `http_calls`

| Column | Type | Notes |
|---|---|---|
| `id` | `BIGSERIAL PK` | internal, never referenced outside the member |
| `file_path`, `line` | `TEXT`, `INT` | caller site (wrapper callers: the call site of the wrapper) |
| `symbol_name` | `TEXT NOT NULL` | `<top-level>` outside every symbol |
| `symbol_scip` | `TEXT NULL` | enclosing symbol's SCIP id |
| `language`, `method` | `TEXT` | |
| `url_expr` | `TEXT NOT NULL` | redacted |
| `caller` | `JSONB NOT NULL` | the prepared `httpeval.Caller` (exported fields incl. `Res`, `Wrapper`, snippets — all redacted) |

### `http_config_values`

| Column | Type | Notes |
|---|---|---|
| `file_path`, `line`, `key`, `value` | | redacted values `ReadConfig` kept; feed workspace hosts and prompt config |

## Catalog schema (migration `c002_http_links`)

Replaced by each link step in one transaction (R8), except `http_link_decisions` (upserted,
pruned) and `http_link_runs` (appended, last 20 kept).

### `http_link_runs`

| Column | Type | Notes |
|---|---|---|
| `id` | `BIGSERIAL PK` | |
| `started_at`, `completed_at` | `TIMESTAMPTZ` | |
| `trigger` | `TEXT NOT NULL` | `bootstrap`, `reindex`, `index-all`, `index-links` |
| `status` | `TEXT CHECK IN ('completed','failed')` | |
| `summary` | `JSONB NOT NULL` | the `lens index-links --json` summary (contracts/cli.md) |

### `http_link_endpoints`

| Column | Type | Notes |
|---|---|---|
| `identity` | `TEXT PK` | `<member>\|<norm>\|<handler>` |
| `repo` | `TEXT NOT NULL` | member slug |
| `language`, `methods`, `norm`, `shown_template`, `shown_handler`, `handler_scip`, `file_path`, `line` | | copied from member facts |
| `facts_commit` | `TEXT NOT NULL` | |

Index: `(repo, handler_scip)`, `(repo, norm)`.

### `http_link_calls`

One row per outbound call.

| Column | Type | Notes |
|---|---|---|
| `id` | `BIGSERIAL PK` | internal to one link set |
| `repo`, `file_path`, `line`, `symbol_name`, `symbol_scip`, `language`, `method`, `url_expr` | | caller, by stable identity (repo + symbol_scip) plus display |
| `outcome` | `TEXT NOT NULL CHECK IN ('matched','model_linked','possible','unresolved','external')` | |
| `endpoint_identity` | `TEXT NULL` | set iff outcome in matched, model_linked, possible |
| `external_host` | `TEXT NULL` | set iff outcome = external |
| `provenance` | `TEXT NULL CHECK IN ('http_rule','http_model')` | NULL iff unresolved |
| `confidence_class` | `TEXT NULL CHECK IN ('inferred','ambiguous')` | NULL iff unresolved; matched/model_linked/external → inferred, possible → ambiguous |
| `confidence` | `REAL NULL` | 1.0 for rule outcomes; model score otherwise |
| `model`, `model_digest` | `TEXT NULL` | set when the model decided |
| `model_note` | `TEXT NULL` | unresolved only: `none`, an error reason, `model_unavailable`, `model_off` |
| `evidence` | `TEXT NULL` | the redacted material sent (model outcomes, and a `none`) |
| `facts_commit` | `TEXT NOT NULL` | caller member's facts commit |
| `decided_at` | `TIMESTAMPTZ NOT NULL` | from the cache row when reused |

A table CHECK ties the columns to the outcome (endpoint vs host vs neither, provenance/class NULL
iff unresolved). Indexes: `(endpoint_identity)`, `(repo, symbol_scip)`, `(repo, outcome)`.

### `http_link_candidates`

| Column | Type | Notes |
|---|---|---|
| `call_id` | `BIGINT REFERENCES http_link_calls(id) ON DELETE CASCADE` | |
| `rank` | `SMALLINT` | 1-based, shortlist order |
| `endpoint_identity` | `TEXT NOT NULL` | |

PK `(call_id, rank)`; index `(endpoint_identity, rank)`.

### `http_link_decisions` (cache)

| Column | Type | Notes |
|---|---|---|
| `key` | `TEXT PK` | sha256 hex (R6) |
| `choice` | `TEXT NOT NULL` | endpoint identity or `none` |
| `score` | `REAL NOT NULL` | |
| `model`, `model_digest` | `TEXT NOT NULL` | |
| `material` | `TEXT NOT NULL` | redacted prompt material sent |
| `decided_at`, `used_at` | `TIMESTAMPTZ NOT NULL` | `used_at` drives pruning |

## State and lifecycle

- **Member facts**: absent → present after the first code run with this feature; replaced every
  code run; kept unchanged when the facts step or the whole run fails; dropped with the member
  schema.
- **Link set**: replaced by every link step; a removed (`missing`) member's endpoints and calls
  are absent from the next set (FR-015).
- **Decision**: created on a model answer; reused while its key matches; pruned when the latest
  successful run did not use it.

## Validation rules (from requirements)

- Exactly one outcome per call (FR-005); `matched` only from Rules with one candidate (FR-006);
  `external` only from a resolved absolute host outside every member's config (FR-007).
- `model_linked` only with a cutoff recorded for (model, digest) and score ≥ cutoff (FR-008/009).
- No row anywhere stores an unredacted config value, URL credential or query token (FR-023).
- No catalog row stores a member row id (FR-012).
