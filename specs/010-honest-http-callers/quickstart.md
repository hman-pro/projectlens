# Quickstart: validating honest callers

Prerequisites: `make build`, Postgres (`make docker-up`), `PROJECTLENS_DATABASE_URL` exported. No
model is needed: every check below holds with the decider off.

## 1. Fixture: the silent miss is gone (Story 1, 2)

```bash
make smoke            # includes the http-workspace scenario
```

The HTTP smoke scenario indexes `testdata/http-workspace` and asks `get_http_links mode=callers`
for `catalog-api` `GET /items/{id}` (`catalog-api:main.go:10`). Expected:

- `storefront:shop/catalog_client.py:9` (the `wrapper-chain` case, path is parameter `path` of
  `get_catalog_json`) is in `not_ruled_out` with `path_state: "unresolved"`,
  `path_source: "parameter"`, `path_source_name: "path"`.
- `storefront:shop/billing_client.py:27` (external host) is not listed anywhere.
- A call whose literal segments contradict the route (fixture `contradict` case) is not listed.
- The text form ends with the "This answer is not closed" line.

## 2. Fixture: the host map narrows (Story 4)

The scenario repeats with `testdata/http-workspace/index-hostmap.yaml` declaring
`services.billing.base_url` for `billing-api`. Expected: the billing calls built on that key are
absent from `catalog-api` endpoints' `not_ruled_out`, `host_map_declared` is true, and
`lens status --json` shows `http_links.host_map.entries: 1`.

## 3. Precision on linked callers (Story 3)

With the fixture's stand-in decider, a `matched` caller carries
`measured: {precision: 0.84, n: 19, low: 0.62, high: 0.94, ...}`; a `possible` caller from the
stand-in model (no table entry) carries `measured: {status: "not_measured"}`.

```bash
cd bench/eval-http-oss && python3 -m unittest test_cutoff   # table in precision.go matches cutoff.py
```

## 4. Public benchmark: SC-001 and SC-002

```bash
cd bench/eval-http-oss
./run.sh candidates rules       # regenerates shortlists (and the --shortlist-size 0 depth file)
python3 analyze.py              # RESULTS.md gains: depth recall, miss causes, coverage, not-ruled-out sizes
```

Expected in `RESULTS.md`: coverage of labelled link cases with an extracted endpoint is 100%; the
not-ruled-out size per labelled endpoint is reported (median, p90), for `sentry` with and without
the host map.

## 5. Private sets (maintainer only)

Run the same `lens eval-http --json` on the private kit's development and held-out cases and check
`covered` totals equal the scored link cases with an extracted endpoint. Results stay local.

## 6. Performance (SC-004, SC-005)

On the private workspace: time `lens index-all` and `lens index-links` on `main` and on the branch
(at most +10% each); time `get_http_links mode=callers` for the endpoint with the largest
`not_ruled_out_total` (under 200 ms).
