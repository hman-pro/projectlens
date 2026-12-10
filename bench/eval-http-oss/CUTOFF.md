# model_linked cutoff (spec 009)

The cross-service link step labels a model's choice `model_linked` only when its score reaches a
cutoff measured for that model and digest; below it, or with no measured cutoff, the choice is
`possible`. The table lives in [`internal/httplink/cutoff.go`](../../internal/httplink/cutoff.go).

## Result

| model | digest | cutoff | measured |
|---|---|---|---|
| `nimble:9b` | `13ae0a50…9792` | none | 2026-12-10, ProjectLens `3d1de5c`, Ollama on an Apple-silicon laptop |

`nimble:9b` has no cutoff, so its choices are labelled `possible`.

## Method

Research R7 of [spec 009](../../specs/009-cross-service-http-links/research.md), computed by
[`cutoff.py`](cutoff.py) from `lens eval-http --json` reports, whose deciders carry per-case answers
(`cases`):

1. Link choices are answers that name an endpoint, with a score. A choice is correct when it is the
   labelled endpoint.
2. On the development set, the cutoff is the lowest score whose link choices at or above it reach
   precision 0.90 over at least 20 choices.
3. The held-out set must reach precision 0.90 at that score as well; otherwise there is no cutoff.

The development and held-out sets are the maintainer's private labelled cases (two halves, labelled
blind). Their results are reported as aggregates only: the development cutoff was 0.713 (51 link
choices, precision 0.90), and the held-out set reached 0.85 there (80 choices), so no cutoff.

## Public benchmark

All three workspaces, normal (not oracle) runs, 76 scored link choices:

| score >= | n | precision | 95% |
|---|---|---|---|
| 0.5 | 74 | 0.81 | [0.71-0.88] |
| 0.7 | 71 | 0.80 | [0.70-0.88] |
| 0.9 | 66 | 0.82 | [0.71-0.89] |
| 0.95 | 61 | 0.82 | [0.71-0.90] |
| 0.99 | 48 | 0.88 | [0.75-0.94] |
| 0.995 | 40 | 0.95 | [0.83-0.99] |
| 0.999 | 10 | 1.00 | [0.72-1.00] |

Reproduce (after the steps in [README.md](README.md#run-it)):

```bash
for w in eshop airflow sentry; do
  ../../bin/lens eval-http --workspace "$w" --cases "cases/$w.yaml" --timeout 5m --json \
    --deciders autotrust --autotrust-model nimble:9b --autotrust-endpoint http://localhost:11434 \
    > "cutoff-$w.json"
done
python3 cutoff.py --decider autotrust --dev cutoff-eshop.json cutoff-airflow.json cutoff-sentry.json
```

Model output varies across hosts and Ollama versions, and a new digest needs its own measurement.
