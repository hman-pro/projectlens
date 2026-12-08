# Labeling brief: HTTP call → endpoint ground truth (open-source benchmark)

You label HTTP client calls with the server endpoint each one reaches. The labels become a public benchmark for
scoring automated deciders, so being right matters far more than being fast. Read the code; do not guess from names.

## Files (KIT = <kit>)

- Your skeleton (named in your dispatch): each case is a `caller:` id `member:path:line`, preceded by comment lines:
  `# call: METHOD urlExpression` (what the extractor saw) and up to 20 shortlisted endpoints. The shortlist is a hint,
  NOT the answer set. A case marked `(not extracted today; found by grep)` has no shortlist: the extractor does not see
  that call yet; label it anyway.
- The full extracted endpoint list for your workspace: `KIT/out/endpoints-<workspace>.tsv` (id, method, template as
  extracted, handler). Templates are as the extractor saw them: router prefixes, `include_router(prefix=...)`,
  `MapGroup(...)`, Flask blueprint prefixes and app mount points are NOT part of the template. Compose full paths yourself.
- Checkouts (read-only, pinned):

  | workspace | member | path |
  |---|---|---|
  | eshop | eshop | <src>/eShop |
  | airflow | airflow | <src>/apache-airflow |
  | sentry | sentry | <src>/sentry |
  | sentry | snuba | <src>/snuba |
  | sentry | launchpad | <src>/launchpad |

## What to decide per case

`expect:` is ONE endpoint id, or `none`.

1. Read the call at the caller line and trace the URL: base URL (constructor arg, settings, config, service discovery
   name), path (literal, constant, helper), HTTP method. Follow wrappers to the concrete path. When the caller line is a
   call to a wrapper that makes the request, label what that wrapper call reaches.
2. Decide which service the base URL points at in normal use (settings defaults, docs, service-discovery names such as
   Aspire `http://catalog-api`, config files).
3. Find the route in that service that serves this method + full path (compose every prefix and mount point).
4. If that route's registration line is an id in the endpoints TSV, that id is the label.

Rules (apply exactly):

- **External or out-of-workspace target** (third-party APIs, cloud SDK endpoints, OAuth providers, Slack, a service
  whose code is not in this workspace) → `none`, tag `external`.
- **Cross-language target** (a Python call into a Go/Rust/TypeScript service, a C# call into a JS app) → `none`, tag
  `cross-language`. This benchmark keeps links within one language.
- **Not an HTTP call** (dict/cache/session/ORM/repository `get(key)` / `GetAsync(id)` mistaken for HTTP) → `none`,
  tag `not-http`.
- **No matching route**: the call reaches a workspace service but no route serves that method and path → `none`.
- **Method matters.** A route accepting any method (Django `path()`, Flask route without `methods`) serves any method;
  Flask without `methods` defaults to GET (+HEAD, OPTIONS).
- **Dev/test-only routes are real if that is what the call reaches** (e.g. a dev eventstream posting to a `/tests/...`
  route); production client code that only a test fake could also answer → the production route.
- **Same member is fine**: a monorepo holds several services; a call from one to another inside one member is a link
  (tag `same-member`). An in-process test client call is `none`, tag `test-client`.
- **Route exists but the extractor missed it** (absent from the TSV: e.g. Django `re_path`, a FastAPI `add_api_route`,
  a route registered in a loop): set `expect:` to `member:path:line` of the line holding that registration's path
  argument, and tag `unextracted`.
- **Several registrations match**: pick the one the framework matches first and tag `ambiguous-route`.
- **One call, several targets by design** (a proxy forwarding any path, a loop over several services): label the
  main use, mark `sure: no`, tag `multi-target`.
- **Path depends on a function parameter**: label the main use (most call sites), tag `param`, `sure: no` if unclear.

## Tags (all that apply)

`same-member`, `cross-member`, `external`, `cross-language`, `not-http`, `config` (base URL from settings/config/service
discovery), `constants` (path from a constant), `wrapper`, `prefix` (needed a router/group/mount prefix), `lookalike`
(another endpoint with a near-identical path), `unextracted`, `uncaught-caller` (kept from the skeleton),
`ambiguous-route`, `multi-target`, `param`, `test-client`, `dev-tool`, `root-probe`.

## Output

Write `KIT/out/<output file from your dispatch>`: the skeleton's cases in the same order, same `workspace:` header,
comment lines dropped, and per case:

```yaml
  - caller: <unchanged>
    expect: <endpoint id or none>
    tags: [..]
    # why: METHOD full-path; base from <file:line or setting>; route <file:line> (<prefix wiring>)
    # sure: yes|no
```

The why line is for a human verifier: file:line evidence, no prose, one or two lines.

## Constraints

- Never read any `.env*` file. Never modify a checkout. No network calls.
- Write only your one output file. Do not read other `out/labels-*` files (labels are made blind, twice).
- Do not dispatch subagents.
- Return only: output path, count per label kind (link / none / unextracted), and the callers marked `sure: no`.
