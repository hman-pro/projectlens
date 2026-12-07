# Quickstart: validating spec 006

Prerequisites: Postgres from `make docker-up` (see `docs/operations.md`), `make build`.

## 1. Automated checks

```bash
make test                                   # unit tests, incl. internal/httpeval and the key-set test
go test -tags integration ./internal/storage/ -run TestCallSitesInto
make smoke                                  # includes TestSmoke_HTTPEval on testdata/http-workspace
CGO_ENABLED=0 go build ./cmd/lens-mcp ./cmd/lens-tui
```

`TestSmoke_HTTPEval` covers SC-001 to SC-003: rules-only outcomes per fixture case, 0 stale, no
secret/credential/query token in output or in anything the fake Ollama received, and no model
request without `--deciders`.

## 2. Manual run on the fixture

```bash
export PROJECTLENS_REGISTRY=testdata/http-workspace/workspaces.yaml
./bin/lens workspace sync && ./bin/lens index-all
./bin/lens eval-http candidates --out /tmp/http-cands.yaml
./bin/lens eval-http --cases testdata/http-workspace/cases.yaml
```

Expected: the table in [contracts/cli-eval-http.md](contracts/cli-eval-http.md) shape, one row
(`rules`), outcomes as listed in `testdata/http-workspace/README.md`.

## 3. Live model run (opt-in, SC-004)

```bash
local/gpu-tunnel up                                         # or use the local Ollama
export PROJECTLENS_OLLAMA_ENDPOINT=http://localhost:11435
PROJECTLENS_EVAL_LIVE=1 go test -tags integration ./internal/httpeval/ -run TestLive
./bin/lens eval-http --cases testdata/http-workspace/cases.yaml --deciders rules,qwen,autotrust
```

Expected: three rows; `autotrust` shows `available: false` if the model or route is missing, and
the run still exits 0.

## 4. Refusals

```bash
./bin/lens eval-http candidates --out testdata/http-workspace/storefront/x.yaml   # exit 1, names storefront
./bin/lens eval-http --cases /tmp/http-cands.yaml                                   # exit 1, names the first unlabelled caller
```
