# Quickstart: validating caller value sets

Prerequisites: `make build`, Postgres (`make docker-up`), `PROJECTLENS_DATABASE_URL` exported. No
model is needed.

## 1. Fixture (Stories 1-3)

```bash
make smoke            # the http-workspace scenario, extended by this spec
```

`testdata/http-workspace` gains the five shapes of the spec's US1 independent test (local with two
branch values, field set in the constructor and one method, constructor parameter with two call
sites, client method returning an f-string, parameter through two hops). Expected:

- Each call is in `callers`, `unresolved` or `not_ruled_out` only for endpoints one of its patterns
  may reach, and in `not_fit` (counted; listed with `not_fit_repo`) for the others it is not
  otherwise ruled out of.
- The field call shows `path_state: "several"`, `path_source: "field"`, `path_values: 2` and both
  patterns; an open call shows `path_open_reason`.
- The text form shows the `Visible values do not fit` block with per-member counts.

## 2. Status (Story 4)

`lens status --json` shows, per fixture member, `path_states.several`, `open_reasons` summing with
the other states to the member's call count, and `value_sets: true`.

## 3. Public benchmark (SC-001, SC-002, SC-004)

```bash
cd bench/eval-http-oss
# re-index each benchmark workspace first (facts version 3; see the bench README), then:
./run.sh candidates rules         # scores from stored facts
python3 analyze.py
```

Expected in `RESULTS.md`: recall@20 ≥ 0.85 (from 68/86); Airflow `not_ruled_out` median ≤ 17 and
p90 < 194; coverage ≥ 85/86; wrong rule matches 0 (`several` included).

## 4. Private sets (maintainer only, SC-003, SC-006)

In `~/source/projectlens-private/acceptance-shortlist/`: the fresh blind held-out set is labelled
before rules are written. Run `lens eval-http --json` on the development and held-out sets; check
the median halves, recall does not drop, coverage stays 100%, and every case moved to `not_fit`
for its true endpoint is listed by `not_fit_repo`. Results stay local.

## 5. Performance (SC-005)

Time `lens index` of the largest public benchmark member on `main` and on the branch (≤ +10%), and
`get_http_links mode=callers` for the endpoint with the largest `not_ruled_out_total` (< 200 ms).
