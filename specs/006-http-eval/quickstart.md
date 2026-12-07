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
# an SSH tunnel to your GPU host, or a local Ollama
export PROJECTLENS_OLLAMA_ENDPOINT=http://localhost:11434
PROJECTLENS_EVAL_LIVE=1 go test -tags integration ./internal/httpeval/ -run TestLive
./bin/lens eval-http --cases testdata/http-workspace/cases.yaml --deciders rules,qwen,autotrust
```

Expected: three rows. A model decider whose service does not answer (its route or model is
missing, the connection is refused, the host is unknown) shows `available: false` with one stderr
line, and the run still exits 0. Timeouts, server errors and malformed answers are per-case
`error`s, summarised by reason on stderr after the run.

## 4. Refusals

```bash
./bin/lens eval-http candidates --out testdata/http-workspace/storefront/x.yaml   # exit 1, names storefront
./bin/lens eval-http --cases /tmp/http-cands.yaml                                   # exit 1, names the first unlabelled caller
```
