# Data Model: HTTP Evaluation Input Fitting

In-memory only; nothing is stored.

## Input limit (per model decider)

| Field | autotrust | qwen | rules |
|---|---|---|---|
| tokens | `--autotrust-input-limit`, else model table (`nimble` 8192, default 8192) | `num_ctx − 1024` | 0 |
| bytes | 65536 (systemone route) | 0 (none) | 0 |

Validation: `--autotrust-input-limit` > 0 when set; `--qwen-num-ctx` > 1024.

## Fit result (per question and decider)

`none` (sent unchanged) → or `trimmed` (config values dropped, sent) → optionally `refitted` (one size
rejection, resent smaller) → or `too_large` (no fit with zero config, or a second rejection; decision error).

Drop order: relatedness ascending, then original index descending. Kept values keep their original order.

## Fit stats (per decider, counters)

`asked`, `fitted` (trimmed before the first send), `refitted`, `too_large`, plus the existing `capped`.

## Run settings (per decider, in the report)

`model`, `option_limit` (autotrust: model's option limit; qwen and rules: 0), `input_limit_tokens`,
`input_limit_bytes`, `num_ctx` (qwen; else 0), `fitted`, `refitted`, `too_large`, `capped`.
