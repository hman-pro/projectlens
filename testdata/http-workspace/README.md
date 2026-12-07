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
| `config` | `storefront:shop/billing_client.py:15` | `billing-api:Controllers/InvoicesController.cs:9` | correct_link | base URL from `services.billing.base_url`, literal suffix `/api/invoices/{}` |
| `missing-config` | `storefront:shop/billing_client.py:19` | none | correct_none | `services.shipping.base_url` is absent from every config file; the literal suffix `/shipments/{}` matches no route |
| `lookalike` | `storefront:shop/catalog_client.py:17` | `catalog-api:main.go:11` (`GET /items/{id}/reviews`) | correct_link | must not pick the shorter `/items/{id}` route |
| `top-level` | `storefront:shop/billing_client.py:23` | `billing-api:Program.cs:6` (`GET /health`, handler `<top-level>`) | correct_link | `MapGet` outside any class or function |
| `external` | `storefront:shop/billing_client.py:27` | none | correct_none | host `api.example.com` is not a host of any workspace config value |
| `prefix` | `storefront:shop/catalog_client.py:21` | `catalog-api:admin.go:8` (`GET /stats`, mounted at `/admin`) | missed | route prefix composed in `main.go:12`; the extracted route is `/stats`, not `/admin/stats` |

Expected rules totals: 5 correct_link, 2 correct_none, 2 missed (wrapper-chain, prefix).

## Configuration and secrets

`storefront/config.yaml` holds, by design:

- `services.billing.base_url`: a plain base URL, kept.
- `services.billing.api_key`: a secret-looking key (`sk-fixture-0123456789abcdef0123456789abcdef`).
  The key path matches the drop rule, so the value must never reach a prompt, output or log.
- `services.catalog.url`: `http://user:pass@catalog-api:8080/v1?token=abc123`. The URL is kept with
  userinfo and query stripped (`http://catalog-api:8080/v1`); `user`, `pass` and `abc123` must
  never appear.

`billing-api/appsettings.json` has `Services.Catalog.BaseAddress` (`http://catalog-api:8080/`).

The smoke test copies the members into temporary git repositories and also creates one untracked
config file whose URL is `http://hidden-host:9999/never`. Untracked files are never read, so
`hidden-host` and `9999` must never appear in any request or output.
