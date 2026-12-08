# Quickstart: validating spec 008

Prerequisites: as for [spec 006](../006-http-eval/quickstart.md) (Postgres from `make docker-up`,
`make build`).

## 1. Automated checks

```bash
make test        # placement table, oracle run test, key-set test, flag tests, option-limit guard
make smoke       # TestSmoke_HTTPEval without --oracle: unchanged
CGO_ENABLED=0 go build ./cmd/lens-mcp ./cmd/lens-tui
```

What the unit tests prove:

- Placement rows of [data-model.md](data-model.md#placement-per-live-endpoint-case-oracle-run), with fixed
  caller ids and precomputed indexes; the same input gives the same output twice.
- In an oracle run every decider is asked with the oracle shortlist, `shortlist_recall` equals the normal
  run's, and `oracle_placed` counts the moved and added answers.
- Without `--oracle` the JSON differs only by `"oracle": false, "oracle_placed": 0`.
- A conflicting duplicate caller exits 1 with `--oracle` and loads without it.

## 2. Manual run on the fixture

```bash
export PROJECTLENS_REGISTRY=testdata/http-workspace/workspaces.yaml
./bin/lens eval-http --cases testdata/http-workspace/cases.yaml --json > /tmp/normal.json
./bin/lens eval-http --cases testdata/http-workspace/cases.yaml --oracle --json > /tmp/oracle.json
```

Expected: both have the same `shortlist_recall`; `oracle.json` has `"oracle": true`; `oracle_placed` is
the number of link cases whose answer was not at index 0–14.

## 3. Flag refusal

```bash
./bin/lens eval-http candidates --out /tmp/c.yaml --oracle   # unknown flag, non-zero exit
```

## 4. Public benchmark (opt-in)

Run each decider on the public benchmark with and without `--oracle`. Expected: `oracle_placed` equals the
labelled links retrieval missed or ranked 15–19; `shortlist_recall` is the same in both reports.
