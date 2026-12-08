# Quickstart: validating spec 007

Prerequisites: as for [spec 006](../006-http-eval/quickstart.md) (Postgres from `make docker-up`,
`make build`).

## 1. Automated checks

```bash
make test        # fit rules, size-rejection retry, num_ctx, prompt-cut check, key-set test, flag validation
make smoke       # TestSmoke_HTTPEval on testdata/http-workspace: questions fit, outcomes unchanged (SC-002)
CGO_ENABLED=0 go build ./cmd/lens-mcp ./cmd/lens-tui
```

What the unit tests prove (httptest servers record every request body):

- A question within the limit is sent byte-identical to spec 006 (SC-002).
- With a small input limit: `fitted` > 0, the kept config values are the related ones in original order, and
  no recorded body exceeds the limit (SC-003).
- A limit below the question without config: error `question too large for the model`, no request sent.
- A server that answers 413 or the token-limit 400 once: exactly one smaller retry, `refitted` = 1.
- Every qwen body carries `options.num_ctx`; a reply with `prompt_eval_count ≥ num_ctx − 1024` is an error.
- Rules and the shortlist see the full config.

## 2. Manual run on the fixture with a tiny limit

```bash
export PROJECTLENS_REGISTRY=testdata/http-workspace/workspaces.yaml
./bin/lens eval-http --cases testdata/http-workspace/cases.yaml --deciders autotrust \
  --autotrust-endpoint http://localhost:11434 --autotrust-model nimble:9b --autotrust-input-limit 600 --json
```

Expected: stderr has the `fitted N of M questions` line; the JSON decider has `fitted` > 0,
`input_limit_tokens` 600, `input_limit_bytes` 65536.

## 3. Flag refusals

```bash
./bin/lens eval-http --cases testdata/http-workspace/cases.yaml --qwen-num-ctx 512          # exit 1, names --qwen-num-ctx
./bin/lens eval-http --cases testdata/http-workspace/cases.yaml --autotrust-input-limit 0   # exit 1, names --autotrust-input-limit
```

## 4. Large workspace (SC-001, opt-in)

Run `nimble:9b` on a workspace with hundreds of config values per member (the public benchmark's Apache
Airflow workspace). Expected: no `status 400` / `status 413` decision errors; `fitted` close to the number of
questions; `too_large` 0.
