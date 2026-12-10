# Quickstart: validate cross-service HTTP links

Prerequisites: Postgres up (`make docker-up`), `make build`. The fixture workspace is
`testdata/http-workspace` (Go `catalog-api`, C# `billing-api`, Python `storefront`).

## 1. Automated checks

```bash
make test                     # httpeval prepared resolution, httplink outcomes, cache keys, breaker
make test-int                 # facts step, link step, catalog reads, MCP payloads
make smoke                    # TestSmoke_HTTPLinks: fixture end to end with the stand-in model
```

`TestSmoke_HTTPLinks` covers SC-001 (every expected outcome and label, from
`testdata/http-workspace/links-expect.yaml`), SC-004 (re-index of one member sends 0 decisions
for other members' calls; the stand-in counts requests), SC-005 (stand-in stopped: `index-all`
exits 0 and `--json` names the model unavailable) and SC-006 (secret config value, URL
credentials and query token never in a request body, a stored row or any output).

## 2. By hand on the fixture

Members must be git repositories, so work on a copy (the smoke test does the same):

```bash
W=$(mktemp -d) && cp -R testdata/http-workspace/. "$W"/
for m in catalog-api billing-api storefront; do
  (cd "$W/$m" && git init -q && git add -A && git -c user.name=x -c user.email=x@x commit -qm init)
done
export PROJECTLENS_REGISTRY=$W/workspaces.yaml
./bin/lens bootstrap                       # indexes members, then runs the link step
./bin/lens index-links --json | jq .counts # summary (contracts/cli.md)
./bin/lens status --json | jq .http_links
```

Then over MCP (`./bin/lens-mcp`), `get_http_links`:

- `{"mode":"callers","repo":"billing-api","method":"GET","route":"/api/invoices/42"}` → the
  two storefront callers as `matched`, each naming the endpoint.
- `{"mode":"map"}` → storefront → billing-api and storefront → catalog-api edges, external host
  entry, self-calls apart.

With no model service on the configured endpoint, the same commands succeed and report
`model.available: false`; unsettled calls are `unresolved` with `model_note:
"model_unavailable"`.

## 3. Precision (SC-002, maintainer)

Run `lens eval-http --deciders autotrust --autotrust-model nimble:9b --json` on the public bench
(`bench/eval-http-oss/run.sh`) and on the private set's halves; apply research R7 and record the
cutoff in `internal/httplink/cutoff.go` and the public numbers in
`bench/eval-http-oss/RESULTS.md`.
