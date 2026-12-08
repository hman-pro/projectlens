# Benchmark labels

How the 160 labelled cases in [`cases/`](cases/) were produced and checked. Each case maps one HTTP client call
site (`caller`) to the server route it reaches (`expect`) or to `none`.

## Method

| Step | What happened |
|---|---|
| Scan | `lens` indexed the pinned repos ([`repos.lock`](repos.lock)) and listed every extracted HTTP caller. |
| Sample | eShop: all 47 extracted callers. Airflow: 84 (airflow-ctl 36; task-sdk 24, core 6, providers 14, other 4). Sentry, Snuba and Launchpad: 32 (10 sentry-to-snuba `urlopen` sites found by grep that the extractor misses, tagged `uncaught-caller`; eap/write; Launchpad 4; 17 negatives). Seed 20261208. |
| Drawn | 163 cases. |
| Labeling | Two independent AI labelers per group, blind to each other, each following [`labeling-brief.md`](labeling-brief.md). Each traced the base URL, composed the full path with every prefix and mount point, and named the route (or `none`). |
| Agreement | The two labelers gave the same `expect` on all 160 kept cases. For 2 kept cases one labeler marked `sure: no` (e001, a024). |
| Dropped | 3 cases with no single target (see below), leaving 160: eShop 46, Airflow 83, Sentry 31. |
| Maintainer review | The maintainer (a human) reviewed the judgment calls below, the two unsure cases and a random 20% (32 cases, seed 7), and changed nothing. Every ruling below is therefore the labelers' choice. |

Each case carries a `# why` comment with the traced path and `file:line` evidence.

## Judgment calls

| # | Case | Call | Ruling | Alternative |
|---|---|---|---|---|
| J1 | eShop `ClientApp/Services/Catalog/CatalogService.cs:31` | Builds `api/catalog//items` (double slash). | Link to the intended v2 `/items` (`CatalogApi.cs:27`). | `none`: ASP.NET routing may not match an empty segment, so it could 404 at runtime. |
| J2 | Airflow airflow-ctl `api/operations.py:371` | POST `/auth/token/cli`. | Link to the default SimpleAuthManager route `simple/routes/login.py:110`. | FAB or Keycloak serve the same path when configured. |
| J3 | Airflow airflow-ctl `ctl/commands/auth_command.py:79` | SSO login token POST. | Link to Keycloak `routes/token.py:54` (only Keycloak advertises that flow). | None. |
| J4 | Sentry to Snuba `/tests/...` routes (eventstream, insert, insert_bytes) | Dev/test eventstream posts. | Link, tagged `dev-tool` (the routes exist only when Snuba runs in debug/testing). `analyze.py` also reports results without `dev-tool` cases. | `none`, if the benchmark should count production routes only. |
| J5 | Launchpad `sentry_client.py:184`, `:207` | Base `http://getsentry.default`. | The Django routes (`preprod/api/endpoints/urls.py:286`, not extracted today). | The apigw proxy catch-all `/<any:p>` (`src/apigw/views/proxy.py:290`). |
| J6 | eShop `RequestProvider.cs:43`, `:80`, `:109` | Wrapper overloads that nothing calls. | Kept as `none`. | Drop them (dead code says nothing about linking). |
| J7 | eShop catalog calls with `api-version=2.0` | v1 and v2 register the same path. | The v2 registration: the version picks the endpoint. | None. |

## Dropped cases

No single target:

- eShop `RequestProvider.cs:24`: one GET wrapper, 7 call sites, 6 routes.
- Launchpad `sentry_client.py:388`: one JSON wrapper, 6 Sentry routes.
- Airflow task-sdk `api/client.py:978`: by-name vs by-uri, call sites split 2/2.

## Stale cases

Labels use the true target, even when today's extractor cannot see the caller or the route. Examples: FastAPI
`path=` keyword decorators, concatenated path prefixes, ASP.NET `MapMethods`, Django `re_path`, and grep-found
`urlopen` callers. `lens eval-http` reports such cases as `stale` and does not score them, until the extractor
catches up.

## Tag glossary

Tags of the form `eNNN`, `aNNN` and `sNNN` are per-case ids (eShop, Airflow, Sentry).

| Tag | Meaning |
|---|---|
| `same-member` | Caller and route are in the same repository member (a monorepo holding several services). |
| `cross-member` | Caller and route are in different members (for example Sentry calling Snuba). |
| `external` | Target is a third-party or out-of-workspace service; label is `none`. |
| `cross-language` | Target is in another language (links never cross languages); label is `none`. |
| `not-http` | Not an HTTP call (session, ORM, cache or repository `get`); label is `none`. |
| `test-client` | In-process test client call; label is `none`. |
| `config` | Base URL comes from settings, config or service discovery. |
| `constants` | Path comes from a constant. |
| `wrapper` | The call goes through a wrapper that makes the request. |
| `prefix` | Full path needed a router, group or mount prefix. |
| `lookalike` | Another endpoint has a near-identical path. |
| `param` | Path depends on a function parameter; the label is the main use. |
| `multi-target` | One call reaches several targets by design; the label is the main use. |
| `unextracted` | The route exists but the extractor does not see it; `expect` points at its registration line. |
| `uncaught-caller` | Caller found by grep because the extractor misses it. |
| `dev-tool` | Dev, test or script use; the route exists only in debug/testing or is a local tool call. |
