# Research: Honest Callers for an HTTP Endpoint

All decisions read the code on `main` at `83bf0c4`. File references are to that tree.

## R1. Path state from the stored resolution

**Decision**: Derive the path state from the `Resolution` the extractor already stores with each
call (`internal/httpeval/types.go`, `Caller.Res`): `resolved` when `Res.Full != ""` (the extractor
joined the whole path, `prepare.go`), `partial` when `Full == ""` and `Res.Segments` is non-empty,
`unresolved` otherwise. A joined path with no leading `/` and no scheme (for example `pools/{}`, a
client method's path relative to a base the client adds at run time) is `partial`, not `resolved`:
its base is unknown, so its pattern is `*/` followed by the path with each `{}` as `*`. The rules
still read `Full`, so links do not change. Store it explicitly as `Res.State` so readers never re-derive it, and
derive it from `Full`/`Segments` when reading facts of an older extractor version.

**Rationale**: `Full` is exactly what the rules and the shortlist call "resolved" (`resolvePath`),
so the state an agent sees matches what the link step saw. `Segments` already holds every literal
segment the shortlist scores with (string literals, constants, single-assignment locals, the config
base), so `partial` means "the shortlist had some signal".

**Alternatives considered**: a new parser pass (duplicates `callerParts`); deriving state at
query time from `url_expr` (the catalog does not have the constants or config the extractor used).

## R2. The caller's path pattern, and when a pattern contradicts a route

**Decision**: At extraction, store `Res.Pattern`: the caller's URL as the extractor joins it
(`callerParts` after constant substitution, a leading config base substituted when `configBase`
resolves), with `*` for every opaque part, scheme and host removed, query and fragment dropped.
`httpeval.MayReach(pattern, norm, foldCase)` reports whether some concrete path fits both the
pattern and the endpoint's normalised template:

- A `*` matches any text, slashes included (an opaque part can hold several segments).
- A template parameter matches one non-empty segment; a catch-all parameter (`{x:path}`, `{*x}`,
  `<path:x>`) matches any run of segments.
- A pattern segment that mixes literal text and `*` (for example `dag-*`, `/api*`) matches one
  segment by glob, or, because `*` may hold slashes, a run of segments whose first starts with the
  literal prefix and whose last ends with the literal suffix. ASP.NET `{*x}`/`{**x}` and Go `{x...}`
  catch-alls may also be empty.
- `MayReach` takes the endpoint's raw template (`FactEndpoint.Template`, stored in the catalog as
  `http_link_endpoints.template`), never `norm`: `Normalize` collapses catch-alls to `{}`.
- A pattern that starts with a literal `/` is anchored at the start; otherwise its first `*`
  absorbs any prefix (a base path). A pattern that ends in a literal is anchored at the end.
- C# templates compare case-insensitively (`FoldsCase`).

The check runs on segment tokens with a small dynamic program (pattern tokens × template tokens),
so it is exact for this token model and never rules a call out on a guess. An empty pattern (older
facts) is `*` and contradicts nothing.

**Rationale**: FR-004 asks for the link step's segment matching, extended to partial paths. Using
the order of literal segments rules out real lookalikes (`*/orders/*` against `/xcoms/{id}`), and
treating every unknown as "anything" keeps the rule honest: a call is ruled out only when no
filling of its unknown parts could reach the route.

**Alternatives considered**: an unordered "shares a literal segment" test (rules out calls whose
literal is a parameter value, which would hide true callers); full regular-language intersection
(more machinery than the token model needs).

## R3. Path source

**Decision**: At extraction, for a call whose state is not `resolved`, classify the first opaque
part of its URL expression (for a wrapper caller, the bound argument at the wrapper's call site)
by reading the enclosing function's text, which the corpus already has (`Caller.scope`,
`wrapperParam` in `wrappers.go` parses parameter lists):

| Source | Rule | Name |
|---|---|---|
| `field` | `self.x`, `this.x`, `cls.x`, or a C# `_x`/`m_x` name not declared in the function | `x` |
| `parameter` | the head identifier is a parameter of the enclosing function | the parameter |
| `local` | the head identifier is assigned in the function body before the call line | the identifier |
| `call_result` | the part is a call expression (`f(...)`, `self.f(...)`) | the callee's last name |
| `unknown` | anything else, top-level code, or older facts | none |

Store as `Res.Source` and `Res.SourceName`. Names are identifiers already visible in `url_expr`,
so nothing new is exposed. The source never feeds linking (FR-008).

**Rationale**: the four shapes are exactly the miss causes measured on the public benchmark; the
name tells the agent what to search for.

**Alternatives considered**: tree-sitter (cgo would reach `httpeval`, which `lens-mcp` imports;
constitution VII and the cgo boundary rule).

## R4. Computing "cannot be ruled out": at query time from the catalog

**Decision**: The link step writes per call, in `http_link_calls`, the new columns `path_state`,
`path_source`, `path_source_name`, `path_pattern` and `placed_repo`. The callers answer reads the
candidate set with one query (path state not `resolved`, outcome not `external`, `placed_repo` null
or the endpoint's member, method compatible, not linked to this endpoint, not an `unresolved` call
that already lists this endpoint as a candidate) and filters it in Go with `MayReach`. A call
linked `possible`/`model_linked` elsewhere that lists this endpoint among its candidates is shown
here whatever its path state (it appears nowhere today). The `unresolved_repo` argument narrows this part the same way it
narrows the unresolved part.

**Rationale**: a stored (endpoint, call) set is quadratic: on the private workspace about 250
unresolved GET calls × 500 GET endpoints. The query-time set is bounded by the workspace's calls
(hundreds to a few thousand), is filtered in microseconds, and is always consistent with the
snapshot the rest of the answer reads (`HTTPLinkSnapshot`).

**Alternatives considered**: storing pairs in the link step (large, rewritten every run); computing
from member facts at query time (constitution III says links come from the catalog's stored set).

## R5. Declared host map

**Decision**: The workspace config (the workspace's `config_path`, beside `datastore.data`)
accepts:

```yaml
http_links:
  members:
    - member: orders
      hosts: [orders.internal, "http://orders-svc:8080"]   # a URL is reduced to its host
      config_keys: [services.orders.base_url]
```

Loading fails when an entry names a member outside the workspace, has neither hosts nor keys, or a
host or key appears in two entries; a member's own config must not carry `http_links.members` (as
`datastore.data`, `internal/workspace/registry.go:172`). A call is placed in a member when its
resolved base host (`Res.Host`, or the host of the config base value, new `Res.BaseHost`) or the
config key its leading variable resolved through (new `Res.BaseKey`) equals an entry's host
(case-insensitive) or key (exact). Matches in two members place it nowhere.

The link step uses the map in three places: declared hosts count as workspace hosts, so a call to
one is never `external`; a placed call's shortlist and rules see only its member's endpoints; the
row records `placed_repo`. The link run summary records `host_map: {declared, entries}`.

**Rationale**: the "declared, never guessed" rule (spec 003) applied to hosts; config keys cover
the common case where the base is an environment value with no literal host in the code.

**Alternatives considered**: inferring the member from a key's tokens (a guess); a registry-level
map in `workspaces.yaml` (the workspace config already owns workspace-wide declarations).

## R6. Measured precision per label

**Decision**: `internal/httplink/precision.go` holds `builtinPrecision`, entries of decider
(`rules`, or model name and digest), label, n, precision, interval and source, beside
`builtinCutoffs`. Values come from the per-label table of `bench/eval-http-oss/CUTOFF.md`, which
`cutoff.py` computes from committed results: `matched` (rules) n=19, 0.84 [0.62-0.94]; `possible`
(`nimble:9b`, digest `13ae0a50…9792`) n=57, 0.77 [0.65-0.86]; `model_linked` has no entry. An
entry with n < 10 shows as not measured. `test_cutoff.py` parses `precision.go` and checks it
against `cutoff.py`'s output on the committed results (SC-006).

**Rationale**: the table follows the cutoff table's lifecycle (per model and digest, measured by
the same script) and ships only public numbers.

**Alternatives considered**: computing precision at run time from labelled cases (none ship with a
user's workspace); operator-supplied numbers (a later option; nothing stops it).

## R7. Measuring the spec on labelled sets

**Decision**: `lens eval-http` reports, per labelled link case, the caller's path state and source,
whether the case is covered (the expected endpoint is on the shortlist and the call is not matched
by rules to another endpoint, or the call is not `resolved` and `MayReach` the endpoint and the host map does not place it elsewhere), and the size
of the cannot-be-ruled-out part for the expected endpoint (every call of the workspace counted
with the same rule, all outcomes ignored except a resolved rule match elsewhere). `lens eval-http
candidates` gains a hidden `--shortlist-size N` (0 = every endpoint) so the depth curve
regenerates. `analyze.py` adds sections: recall by shortlist depth, miss causes by path state,
coverage (SC-001) and the cannot-be-ruled-out size per labelled endpoint, median and p90 (SC-002).
The `sentry` benchmark workspace gets its own config with a host map, so the "with a map" number
exists; the other two are single-member workspaces.

**Rationale**: the same functions decide in eval and in the link step (spec 009 FR-027), so the
benchmark measures what agents get, and every number regenerates from committed results.

**Alternatives considered**: measuring through the MCP answer (needs a model run for every case;
coverage does not depend on the model's choice).

## R8. Contract shape

**Decision**: `HTTPCaller` gains `path_state`, `path_source`, `path_source_name` (omitted when
empty) and `measured` (`{precision, n, low, high, source}` or `{"status": "not_measured"}`) on
linked callers. `HTTPCallersPayload` gains `not_ruled_out`, `not_ruled_out_total`,
`not_ruled_out_by_member`, `not_ruled_out_capped`, `host_map_declared` and
`members_without_path_state`. The link run view gains `host_map` and per-member `path_states`.
The text form adds a "Cannot be ruled out" block and an "answer is not closed" line. Details:
[contracts/mcp-tools.md](contracts/mcp-tools.md).

**Rationale**: additive fields keep existing readers working; the break is in meaning (the answer
is no longer presented as closed), which the skill and `docs/operations.md` explain.

## R9. Facts version and old data

**Decision**: Bump `ExtractorVersion` to `"2"` (new `Resolution` fields). Facts of version 1 still
load: state is derived (R1; a caller with no stored resolution is `unresolved`), pattern is empty
(`*`), source is `unknown` when the state is not `resolved`, base key and host are
empty (no placement). The link run summary marks such members `path_sources: false` and the
callers answer lists them in `members_without_path_state`. Re-indexing a member re-extracts.

**Rationale**: old facts stay usable and honest; the answer says what is missing instead of
failing.
