# Contract: `lens eval-http` (spec 006, extended by specs 007 and 008)

Spec 007 adds two flags, per-decider run-settings and fit keys, and one stderr line. Spec 008 adds
`--oracle`, two totals keys and one text-report line. Everything else is unchanged from
[spec 006](../../006-http-eval/contracts/cli-eval-http.md).

Hidden (experimental) command. Its `--json` keys and exit codes are an agent-facing contract
(constitution VIII); pre-v1 they may change with `docs/operations.md` updated in the same PR.

## Commands

```text
lens eval-http --cases FILE [--deciders rules[,qwen][,autotrust]]
               [--qwen-endpoint URL] [--qwen-model NAME]
               [--autotrust-endpoint URL] [--autotrust-model NAME] [--timeout DURATION] [--json]
               [--qwen-num-ctx N] [--autotrust-input-limit TOKENS] [--oracle]
lens eval-http candidates --out FILE [--sample N] [--seed S]
```

Global flags `--workspace`, `--registry`, `--db` apply as for other commands.

| Flag | Default | Rule |
|---|---|---|
| `--cases` | required | Path must not resolve inside a member repository |
| `--deciders` | `rules` | Comma list of `rules`, `qwen`, `autotrust`; unknown name → error listing valid names. Without `qwen`/`autotrust` no model request is made |
| `--qwen-endpoint` | embeddings endpoint after `PROJECTLENS_OLLAMA_ENDPOINT` | Ollama host for `qwen` |
| `--autotrust-endpoint` | embeddings endpoint after `PROJECTLENS_OLLAMA_ENDPOINT` | Ollama host for `autotrust`; separate because `autotrust-jev` needs Apple's MLX runtime, so it may run on a different host than `qwen` |
| `--qwen-model` | `qwen3-coder:30b` | |
| `--autotrust-model` | `autotrust-jev:9b` | |
| `--timeout` | `120s` | Per decision |
| `--qwen-num-ctx` | `32768` | Context size sent with every `qwen` request (`options.num_ctx`); must be above the 1024-token reply reserve, else exit 1 naming the flag (spec 007) |
| `--autotrust-input-limit` | model table (`nimble` 8192; others 8192) | Token limit `autotrust` fits each question to; when given it must be > 0, else exit 1 naming the flag (spec 007) |
| `--oracle` | off | Oracle shortlist (spec 008): each live endpoint case's expected endpoint is among the first 15 candidates every decider sees; left in place when already there, else moved or added at an index derived from the caller id. Not accepted by `candidates` |
| `--json` | off | JSON report on stdout instead of the text table |
| `--out` | required | Candidates file; must not resolve inside a member repository |
| `--sample` | 0 (all) | Number of callers to list, drawn at random, spread across repositories |
| `--seed` | random, recorded | Only with `--sample`; written into the file |

## Exit codes

| Code | When |
|---|---|
| 0 | A report (or candidates file) was produced, even if some decisions were errors or a decider was unavailable |
| 1 | The run could not start or finish: registry/workspace error, database unreachable, no member ready, invalid cases file (names the caller with an empty answer), refused output path, unknown decider, invalid `--qwen-num-ctx` or `--autotrust-input-limit`, with `--oracle` a caller named by two live cases with different expected answers (names the caller; before any model request), interrupted (Ctrl-C or SIGTERM: `eval-http: interrupted`, no report) |

## JSON report (stdout with `--json`)

```json
{
  "workspace": "http-demo",
  "totals": {
    "cases": 9, "stale": 0, "shortlist_recall": 1.0,
    "files_skipped_changed": 0, "files_skipped_missing": 0,
    "config_dropped": 1, "urls_stripped": 1, "excerpt_redactions": 0,
    "oracle": false, "oracle_placed": 0
  },
  "deciders": [
    {
      "name": "rules", "available": true,
      "counts": {"correct_link": 5, "wrong_link": 0, "missed": 2, "false_link": 0, "correct_none": 2, "error": 0},
      "precision": 1.0, "recall": 0.714,
      "confidence_kind": "none", "calibration": [], "calibration_below": 0,
      "evidence_valid": 0, "evidence_total": 0,
      "latency_p50_ms": 0, "latency_p95_ms": 0,
      "model": "", "option_limit": 0, "input_limit_tokens": 0, "input_limit_bytes": 0, "num_ctx": 0,
      "fitted": 0, "refitted": 0, "too_large": 0, "capped": 0,
      "by_tag": {"lookalike": {"correct_link": 1}}
    }
  ]
}
```

- Every key above is always present; `calibration` is `[]` when `confidence_kind` is `none`,
  otherwise three objects `{"lo","hi","n","correct"}`. `calibration_below` counts answers whose
  chosen-option probability is under 0.5 (0 when `confidence_kind` is `none`).
- `confidence_kind`: `probability` (autotrust), `self_reported` (qwen), `none` (rules).
- An unavailable decider appears with `"available": false` and zero counts.
- Run settings and fit counts (spec 007), per decider:
  - `model`: the model name (`""` for rules).
  - `option_limit`: most options the model accepts, `none` included (autotrust; 0 for qwen and rules).
  - `input_limit_tokens`: the token limit a question is fitted to (autotrust: flag or model table; qwen:
    `num_ctx − 1024`; rules 0). `input_limit_bytes`: request-body limit (autotrust 65536; else 0).
  - `num_ctx`: context size sent (qwen; else 0).
  - `fitted`: questions sent with configuration values left out; `refitted`: questions resent once
    smaller after a size rejection; `too_large`: questions that could not fit (also `error` outcomes,
    reason `question too large for the model`); `capped`: questions shortened by the option limit.
- stderr, not part of the contract's JSON: one line per unavailable decider with its reason, and
  after the run one line per decider with decision errors, each printable reason with its count
  (for example `qwen: 3 decision errors: status 500 (2), no answer within the time limit (1)`), and
  one line when autotrust's shortlist was capped at the model's option limit (`autotrust: shortlist
  capped at 15 candidates for 40 of 40 questions (model limit 16 options)`), and one line when any fit
  count is non-zero (`autotrust: fitted 83 of 83 questions to the input limit (8192 tokens, 65536 bytes);
  refitted 2; too large 0`).
- Two printable decision-error reasons are new (spec 007): `question too large for the model` and
  `prompt may have been cut` (qwen's reply reported a prompt of at least `num_ctx − 1024` tokens).
- Oracle totals (spec 008): `oracle` is true for an `--oracle` run; `oracle_placed` counts live endpoint
  cases whose expected endpoint was moved into or added to the first 15 candidates (0 without `--oracle`).
  `shortlist_recall` is always retrieval's own, measured before placement. The text report adds
  `Oracle shortlist: N answers placed in the first 15 candidates (shortlist recall is retrieval's own)`
  after the `Cases:` line, only in an oracle run.
- A key-set test pins this shape.

## Cases file (YAML, input)

```yaml
workspace: http-demo
seed: 42            # present only when sampled
cases:
  - caller: storefront:shop/billing_client.py:18
    expect: billing-api:Controllers/InvoicesController.cs:22   # or: none
    tags: [wrapper]
```

## Candidates file (YAML, output)

The same format with `expect:` empty, each case preceded by a comment line with the caller's
method (`?` when unknown) and redacted URL expression, then one comment line per shortlist
endpoint: its id, method (`ANY` when any) and redacted route template as written, and handler:

```yaml
cases:
  # call: GET f"{BILLING_BASE_URL}/invoices/{invoice_id}"
  # billing-api:Controllers/InvoicesController.cs:22  GET    api/Invoices/{id}  Get
  # catalog-api:main.go:31                            GET    /items/{id}  getItem
  - caller: storefront:shop/billing_client.py:18
    expect:
    tags: []
```

Both files hold private paths and URLs: `docs/operations.md` says to keep them outside the
repositories and treat them as private.
