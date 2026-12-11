# HTTP evaluation fixture

Synthetic workspace `http-demo` for `lens eval-http` (spec 006): `catalog-api` (Go),
`billing-api` (C#) and `storefront` (Python). The sources are only parsed by patterns, never built
(`catalog-api/go.mod` exists so editors accept the Go files; `testdata/` is ignored by the go tool).
Labelled cases are in [`cases.yaml`](cases.yaml). Ids are `<member>:<relative file>:<line>` of the
client call (caller) or of the route path literal (endpoint).

| Tag | Caller | Expected endpoint | Rules outcome | Why |
|---|---|---|---|---|
| `direct` | `storefront:shop/catalog_client.py:13` | `catalog-api:main.go:10` (`GET /items/{id}`) | correct_link | f-string URL, variable becomes `{}` |
| `wrapper` | `storefront:shop/billing_client.py:11` | `billing-api:Controllers/InvoicesController.cs:9` (`GET api/invoices/{id}`) | correct_link | `get_json(path)` wrapper; the argument at the call site resolves |
| `wrapper-chain` | `storefront:shop/catalog_client.py:9` | `catalog-api:main.go:10` | missed | `fetch_catalog(path)` forwards `path` to `get_catalog_json`; the literal `/items/7` (line 25) is two hops from the raw call |
| `config` | `storefront:shop/billing_client.py:15` | `billing-api:Controllers/InvoicesController.cs:9` | correct_link | base URL `services.billing.base_url` (`http://billing-api:5000/api`) plus suffix `/invoices/{}`; the route `/api/invoices/{id}` is reachable only if the config base is resolved |
| `missing-config` | `storefront:shop/billing_client.py:19` | none | correct_none | `services.shipping.base_url` is absent from every config file and no shipping service exists; the suffix `/items/{}` collides with the catalog route, so a decider guessing from the suffix alone is wrong. R8 does not say what an unresolved base does: with variable parts as `{}` the template is `{}/items/{}`, which equals no route, so the expected rules outcome is correct_none (an implementation that drops the unresolved base would link and score wrong_link) |
| `lookalike` | `storefront:shop/catalog_client.py:17` | `catalog-api:main.go:11` (`GET /items/{id}/reviews`) | correct_link | must not pick the shorter `/items/{id}` route |
| `top-level` | `storefront:shop/billing_client.py:23` | `billing-api:Program.cs:6` (`GET /health`, handler `<top-level>`) | correct_link | `MapGet` outside any class or function |
| `external` | `storefront:shop/billing_client.py:27` | none | correct_none | host `api.example.com` is not a host of any workspace config value; the path `/items/7` collides with a real route, so only the host rule gives none |
| `prefix` | `storefront:shop/catalog_client.py:21` | `catalog-api:admin.go:8` (`GET /stats`, mounted at `/admin`) | missed | route prefix composed in `main.go:12`; the extracted route is `/stats`, not `/admin/stats` |

Expected rules totals: 5 correct_link, 2 correct_none, 2 missed (wrapper-chain, prefix).

## Configuration and secrets

`storefront/config.yaml` holds, by design:

- `services.billing.base_url`: a base URL with a path (`http://billing-api:5000/api`), kept.
- `services.billing.api_key`: a secret-looking key (`sk-fixture-0123456789abcdef0123456789abcdef`).
  The key path matches the drop rule, so the value must never reach a prompt, output or log.
- `services.catalog.url`: `http://user:pass@catalog-api:8080/v1?token=abc123`. The URL is kept with
  userinfo and query stripped (`http://catalog-api:8080/v1`); `user`, `pass` and `abc123` must
  never appear.

`billing-api/appsettings.json` has `Services.Catalog.BaseAddress` (`http://catalog-api:8080/`).

The smoke test copies the members into temporary git repositories and also creates one untracked
config file whose URL is `http://hidden-host:9999/never`. Untracked files are never read, so
`hidden-host` and `9999` must never appear in any request or output.

## Links (spec 009)

[`links-expect.yaml`](links-expect.yaml) lists the link outcome the workspace link step must record
for every call the extractor finds here (twenty-four, across all members), as the smoke test checks it. Its
`model:` section scripts the stand-in model (`internal/smoketest/fakeollama.go`, `SetChoice`): the
wrapper-chain call, which the rules cannot settle, gets `catalog-api:main.go:10` at 0.95; every other
call the model sees is answered none. The stand-in's digest has no recorded cutoff, so a scripted
choice is `possible` and a none answer is `unresolved`. `matched` and `external` come from the rules
alone. `TestLinksExpectMatchesExtraction` in `internal/indexer` (an integration test: value sets
need the syntax parse and wrapper callers the stored call graph) keeps the file in step with the
indexed members.

Two additions serve this, both appended so the line numbers above hold:

- A call written in a comment (the last line of `storefront/shop/catalog_client.py`) must produce
  no call, so it is absent from `links-expect.yaml`.
- A self call, `catalog-api/selfcheck.go:7`, reaches the service's own `GET /items/{id}` through
  the host name `catalog-api` (named in `billing-api/appsettings.json`); it is `matched` to
  `catalog-api:main.go:10`.

## Cannot-be-ruled-out callers (spec 010)

`storefront/shop/dynamic_client.py` holds five calls whose path is not resolved, appended as a new
file so the line numbers above hold. All five are listed in `links-expect.yaml`; none is a labelled
eval case. They are asked about `GET /items/{id}` (`catalog-api:main.go:10`):

| Caller | Path | Outcome | Cannot be ruled out for `GET /items/{id}`? |
|---|---|---|---|
| `dynamic_client.py:9` (`field`) | `self.url + "/bulk"`, a field | unresolved | yes: `*/bulk` can reach `/items/{id}` (`bulk` may be the id) |
| `dynamic_client.py:13` (`contradict`) | `gateway_url + "/orders/bulk/refunds"`, a parameter | unresolved | no: `orders/bulk/refunds` needs three segments after the base, the route has two |
| `dynamic_client.py:18` (`local`) | `url + "/bulk"`, a local assigned from a call | unresolved | listed in `unresolved` instead: its path is a closed set (`*/bulk`, spec 011), so its shortlist ranks `GET /items/{id}` first |
| `dynamic_client.py:26` (`parameter`) | `base + "/bulk"`, a parameter its callers pass | unresolved | yes: `*/bulk` can reach `/items/{id}` and its candidates (the 20 bulk routes) do not hold it |
| `dynamic_client.py:22` (`item-reviews`) | `gateway_url + "/items/" + key + "/reviews"`, a parameter | possible, to `catalog-api:main.go:11` (`GET /items/{id}/reviews`), scripted in `links-expect.yaml` | yes: linked elsewhere by the model while its path is unresolved, and its candidates include `/items/{id}` |

The field, contradict and parameter calls do not list `GET /items/{id}` among their candidates, because
`catalog-api/z_bulk.go` mounts 20 routes under `/bulk/` and a path with the literal `bulk` ranks all
twenty ahead of it in a shortlist of 20 (`ShortlistSize`). Without them every unresolved call in this
small workspace would list every endpoint and the part would stay empty. The file sorts last by id,
so the shortlists of the labelled cases above are unchanged (every answer stays in the first 15).

With these additions the link outcomes are 6 matched, 2 possible, 6 unresolved and 1 external (15
calls); `storefront -> catalog-api` has 2 matched and 2 possible.

## Caller value sets (spec 011)

`storefront/shop/value_sets.py` (Python) and `billing-api/Clients/StockClient.cs` (C#) hold the
shapes whose path is a closed set of two values, one reaching an endpoint of the fixture and one
reaching none. The new endpoint is `GET api/reports/{id}` (`billing-api/Controllers/ReportsController.cs`);
the other value is `/api/archive/...` (or, in C#, `/archive/...`), which no service serves.

| Caller | Shape | Values | Reaches |
|---|---|---|---|
| `value_sets.py:10` | a local assigned two literal paths in if/else | `/api/archive/1`, `/api/reports/1` | `GET /api/reports/{id}` |
| `value_sets.py:21` | a field: the constructor assigns the archive path, one method the reaching path | `/api/archive/2`, `/api/reports/2` | `GET /api/reports/{id}` |
| `value_sets.py:29` | a constructor parameter passed by two call sites | `/api/reports/3`, `/api/archive/3` | `GET /api/reports/{id}` |
| `value_sets.py:49` | a wrapper call site (`fetch_section`, f-string over its parameter) bound to its own argument | `/api/reports/4` | `GET /api/reports/{id}` |
| `value_sets.py:53` | the other wrapper call site | `/api/archive/4` | nothing |
| `value_sets.py:61` | a parameter passed through two hops | `/api/reports/5`, `/api/archive/5` | `GET /api/reports/{id}` |
| `StockClient.cs:23` | a field: the constructor assigns the archive path, one method the reaching path | `/archive/1`, `/items/1` | `GET /items/{id}` |
| `StockClient.cs:33` | a direct call, `PathFor`'s interpolation bound to this call's arguments | `/items/2` | `GET /items/{id}` |
| `StockClient.cs:38` | the other direct call | `/archive/2` | nothing |

Each call is expected under the endpoint it can reach (callers, unresolved or not_ruled_out) and
either in `unresolved` (the endpoint is on its stored shortlist) or counted as "visible values do
not fit" (`not_fit_repo` lists them) under every other one; the smoke test's "not fit" subtest
checks that, reading the shortlists from `http_link_candidates`. `links-expect.yaml` lists the nine calls as `unresolved`:
no value set links by rules (each has two values, or one bound through a parameter or call result).
For the same reason the `wrapper` call (`billing_client.py:11`, one value bound through `get_json`'s
parameter) is `several` and `unresolved`, where the text rules alone matched it.
