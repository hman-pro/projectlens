# Contract: `lens eval-http`

Hidden (experimental) command. Its `--json` keys and exit codes are an agent-facing contract
(constitution VIII); pre-v1 they may change with `docs/operations.md` updated in the same PR.

## Commands

```text
lens eval-http --cases FILE [--deciders rules[,qwen][,autotrust]]
               [--qwen-endpoint URL] [--qwen-model NAME]
               [--autotrust-endpoint URL] [--autotrust-model NAME] [--timeout DURATION] [--json]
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
| `--json` | off | JSON report on stdout instead of the text table |
| `--out` | required | Candidates file; must not resolve inside a member repository |
| `--sample` | 0 (all) | Number of callers to list, drawn at random, spread across repositories |
| `--seed` | random, recorded | Only with `--sample`; written into the file |

## Exit codes

| Code | When |
|---|---|
| 0 | A report (or candidates file) was produced, even if some decisions were errors or a decider was unavailable |
| 1 | The run could not start or finish: registry/workspace error, database unreachable, no member ready, invalid cases file (names the caller with an empty answer), refused output path, unknown decider, interrupted (Ctrl-C or SIGTERM: `eval-http: interrupted`, no report) |

## JSON report (stdout with `--json`)

```json
{
  "workspace": "http-demo",
  "totals": {
    "cases": 9, "stale": 0, "shortlist_recall": 1.0,
    "files_skipped_changed": 0, "files_skipped_missing": 0,
    "config_dropped": 1, "urls_stripped": 1, "excerpt_redactions": 0
  },
  "deciders": [
    {
      "name": "rules", "available": true,
      "counts": {"correct_link": 5, "wrong_link": 0, "missed": 2, "false_link": 0, "correct_none": 2, "error": 0},
      "precision": 1.0, "recall": 0.714,
      "confidence_kind": "none", "calibration": [], "calibration_below": 0,
      "evidence_valid": 0, "evidence_total": 0,
      "latency_p50_ms": 0, "latency_p95_ms": 0,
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
- stderr, not part of the contract's JSON: one line per unavailable decider with its reason, and
  after the run one line per decider with decision errors, each printable reason with its count
  (for example `qwen: 3 decision errors: status 500 (2), no answer within the time limit (1)`), and
  one line when autotrust's shortlist was capped at the model's option limit (`autotrust: shortlist
  capped at 15 candidates for 40 of 40 questions (model limit 16 options)`).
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
