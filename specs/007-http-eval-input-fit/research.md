# Research: HTTP Evaluation Input Fitting

## R1. Bytes per token

- **Decision**: estimate tokens as `ceil(bytes / 2.5)` for every model.
- **Measured** (2026-12-08, Ollama 0.40.21; qwen `prompt_eval_count`, nimble's systemone 400 message):

  | Sample (real public code) | Bytes | qwen3-coder:30b b/token | nimble:9b b/token |
  |---|---|---|---|
  | Airflow `config.yml` defaults as `file:line key = value` lines | 28,626 | 3.14 | 2.99 |
  | airflow-ctl `operations.py` with line gutter | 30,000–36,624 | 3.43 | 3.00 |
  | eShop `CatalogApi.cs` with line gutter | 21,801 | 3.54 | 2.90 |

- **Rationale**: the lowest measured ratio is 2.90; 2.5 leaves about 14–30% margin, so an estimate-fitted
  question is rarely rejected, and the single retry (R5) covers the rest. A fixed constant keeps fitting
  identical on every host (SC-004).
- **Alternatives**: a tokenizer per model (no Ollama tokenize route we can rely on; would add a dependency
  per model family); send-then-retry only (one wasted request per over-limit question, and qwen never
  rejects).

## R2. qwen reply reserve and context size

- **Decision**: reserve 1024 tokens for the reply; default `num_ctx` 32768.
- **Rationale**: a qwen reply is a small JSON object (choice, confidence, a few evidence ranges), well
  under 300 tokens in all published runs. 32768 is what Ollama chose on the published 24 GB host (server
  log `n_ctx_slot = 32768`, `truncated = 0`), so pinning it keeps published qwen numbers comparable. With
  it, Airflow questions (≈17K tokens with full config) fit unchanged.
- **Alternatives**: no pin (host-dependent, the problem); 65536 (more VRAM, slower, and not what the
  published runs used).

## R3. Where fitting lives

- **Decision**: in each model decider's `Decide`.
- **Rationale**: the limit and the request shape (qwen: system + user + schema; autotrust: state +
  instructions + criteria, after the option cap) are per decider; `Assemble` keeps one full question for the
  shortlist and rules (FR-009).
- **Alternatives**: in `Assemble` with a per-decider question (duplicates the request shapes outside the
  deciders).

## R4. Relatedness and common segments

- **Decision**: relatedness = distinct segments (from `nameSegments`, len ≥ 3) of the config key that also
  appear in the call's URL expression, symbol, excerpt and wrapper fields. Common segments (not counted):
  `url uri base host endpoint self http https api get post put patch delete path request client async await
  return var new the and for string str json response`.
- **Rationale**: the list is the one the local experiment used on both benchmarks; including the excerpt
  makes more keys look related, which is accepted on purpose (the excerpt is where a base-URL variable
  name appears). Unlike the experiment, values sharing no segment are dropped only when the question does
  not fit, and kept values keep their order (the experiment re-sorted them, changing what the model read).
- **Alternatives**: embedding similarity (non-deterministic across embedding models, adds a model call).

## R5. Detecting a size rejection

- **Decision**: `modelCall.post` turns two replies into a typed `sizeRejected{Measured, Limit}`: HTTP 413
  (systemone: "text and schema must not exceed 64 KiB"; measured = request bytes, limit = 65536) and HTTP 400
  whose body matches `has (\d+) tokens; expected 1[–-](\d+)` (nimble: "prompt 0 has N tokens; expected
  1–8192 (input is never truncated)").
- **Rationale**: both are the real messages seen on the Airflow run (400 ×74, 413 ×3). Any other 400 stays a
  plain `status 400` error.
- **Retry target**: `floor(estimate × Limit / Measured × 0.9)` tokens: scales the estimate by how far over
  the server said it was, with 10% more margin.
  For a 413 the server gives no size, so the byte target is `floor(min(len(body), 65536) × 0.9)`. Either way, a
  refit that is not strictly smaller than the rejected request is too large and is not sent (task 2 review).

## R6. Prompt-cut check for qwen

- **Decision**: after a reply, `prompt_eval_count ≥ num_ctx − 1024` → decision error "prompt may have been
  cut".
- **Rationale**: a fitted question is estimated at most `num_ctx − 1024`; a server count at or above that
  means the estimate was wrong and Ollama may have cut the prompt (it truncates silently). A cached prompt
  prefix lowers the count, which can only hide a cut that did not happen.
