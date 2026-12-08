# eval-http OSS benchmark results

ProjectLens commit: `76b37a6391264e5b4838c3b99ab65766257370bd`

| workspace | cases | stale | shortlist recall |
|---|---|---|---|
| eshop | 46 | 1 | 0.86 |
| airflow | 83 | 6 | 0.62 |
| sentry | 31 | 12 | 0.00 |

## Scores

The all-workspaces rows and every comparison below include only runs with an available report for every workspace (see Run problems); per-workspace rows use whatever is available.

### All workspaces

| run | n | CL | WL | FL | MS | CN | ER | precision [95%] | recall [95%] |
|---|---|---|---|---|---|---|---|---|---|
| rules | 141 | 4 | 8 | 0 | 69 | 60 | 0 | 0.33 [0.14-0.61] | 0.05 [0.02-0.12] |
| rules (oracle) | 141 | 4 | 8 | 0 | 69 | 60 | 0 | 0.33 [0.14-0.61] | 0.05 [0.02-0.12] |
| qwen3c30 | 141 | 28 | 4 | 1 | 49 | 59 | 0 | 0.85 [0.69-0.93] | 0.35 [0.25-0.45] |
| qwen3c30 (oracle) | 141 | 37 | 4 | 1 | 40 | 59 | 0 | 0.88 [0.75-0.95] | 0.46 [0.35-0.56] |
| nimble | 141 | 47 | 11 | 6 | 23 | 54 | 0 | 0.73 [0.62-0.83] | 0.58 [0.47-0.68] |
| nimble (oracle) | 141 | 69 | 7 | 6 | 5 | 54 | 0 | 0.84 [0.75-0.90] | 0.85 [0.76-0.91] |
| nimble-mac | 141 | 49 | 10 | 6 | 22 | 54 | 0 | 0.75 [0.64-0.84] | 0.60 [0.50-0.70] |
| nimble-mac (oracle) | 141 | 71 | 6 | 6 | 4 | 54 | 0 | 0.86 [0.76-0.92] | 0.88 [0.79-0.93] |

### eshop

| run | n | CL | WL | FL | MS | CN | ER | precision [95%] | recall [95%] |
|---|---|---|---|---|---|---|---|---|---|
| rules | 45 | 0 | 0 | 0 | 28 | 17 | 0 | - | 0.00 [0.00-0.12] |
| rules (oracle) | 45 | 0 | 0 | 0 | 28 | 17 | 0 | - | 0.00 [0.00-0.12] |
| qwen3c30 | 45 | 11 | 0 | 0 | 17 | 17 | 0 | 1.00 [0.74-1.00] | 0.39 [0.24-0.58] |
| qwen3c30 (oracle) | 45 | 11 | 0 | 0 | 17 | 17 | 0 | 1.00 [0.74-1.00] | 0.39 [0.24-0.58] |
| nimble | 45 | 21 | 1 | 2 | 6 | 15 | 0 | 0.88 [0.69-0.96] | 0.75 [0.57-0.87] |
| nimble (oracle) | 45 | 24 | 1 | 2 | 3 | 15 | 0 | 0.89 [0.72-0.96] | 0.86 [0.69-0.94] |
| nimble-mac | 45 | 22 | 1 | 2 | 5 | 15 | 0 | 0.88 [0.70-0.96] | 0.79 [0.60-0.90] |
| nimble-mac (oracle) | 45 | 25 | 1 | 2 | 2 | 15 | 0 | 0.89 [0.73-0.96] | 0.89 [0.73-0.96] |

### airflow

| run | n | CL | WL | FL | MS | CN | ER | precision [95%] | recall [95%] |
|---|---|---|---|---|---|---|---|---|---|
| rules | 77 | 4 | 8 | 0 | 40 | 25 | 0 | 0.33 [0.14-0.61] | 0.08 [0.03-0.18] |
| rules (oracle) | 77 | 4 | 8 | 0 | 40 | 25 | 0 | 0.33 [0.14-0.61] | 0.08 [0.03-0.18] |
| qwen3c30 | 77 | 17 | 4 | 1 | 31 | 24 | 0 | 0.77 [0.57-0.90] | 0.33 [0.22-0.46] |
| qwen3c30 (oracle) | 77 | 26 | 4 | 1 | 22 | 24 | 0 | 0.84 [0.67-0.93] | 0.50 [0.37-0.63] |
| nimble | 77 | 26 | 10 | 3 | 16 | 22 | 0 | 0.67 [0.51-0.79] | 0.50 [0.37-0.63] |
| nimble (oracle) | 77 | 44 | 6 | 3 | 2 | 22 | 0 | 0.83 [0.71-0.91] | 0.85 [0.72-0.92] |
| nimble-mac | 77 | 27 | 9 | 3 | 16 | 22 | 0 | 0.69 [0.54-0.81] | 0.52 [0.39-0.65] |
| nimble-mac (oracle) | 77 | 45 | 5 | 3 | 2 | 22 | 0 | 0.85 [0.73-0.92] | 0.87 [0.75-0.93] |

### sentry

| run | n | CL | WL | FL | MS | CN | ER | precision [95%] | recall [95%] |
|---|---|---|---|---|---|---|---|---|---|
| rules | 19 | 0 | 0 | 0 | 1 | 18 | 0 | - | 0.00 [0.00-0.79] |
| rules (oracle) | 19 | 0 | 0 | 0 | 1 | 18 | 0 | - | 0.00 [0.00-0.79] |
| qwen3c30 | 19 | 0 | 0 | 0 | 1 | 18 | 0 | - | 0.00 [0.00-0.79] |
| qwen3c30 (oracle) | 19 | 0 | 0 | 0 | 1 | 18 | 0 | - | 0.00 [0.00-0.79] |
| nimble | 19 | 0 | 0 | 1 | 1 | 17 | 0 | 0.00 [0.00-0.79] | 0.00 [0.00-0.79] |
| nimble (oracle) | 19 | 1 | 0 | 1 | 0 | 17 | 0 | 0.50 [0.09-0.91] | 1.00 [0.21-1.00] |
| nimble-mac | 19 | 0 | 0 | 1 | 1 | 17 | 0 | 0.00 [0.00-0.79] | 0.00 [0.00-0.79] |
| nimble-mac (oracle) | 19 | 1 | 0 | 1 | 0 | 17 | 0 | 0.50 [0.09-0.91] | 1.00 [0.21-1.00] |

## Retrieval vs decision

Oracle placed = link cases whose expected endpoint was absent from the shortlist or ranked 15-19.

| decider | recall (normal) | recall (oracle) | oracle placed |
|---|---|---|---|
| rules | 0.05 [0.02-0.12] | 0.05 [0.02-0.12] | 31 |
| qwen3c30 | 0.35 [0.25-0.45] | 0.46 [0.35-0.56] | 31 |
| nimble | 0.58 [0.47-0.68] | 0.85 [0.76-0.91] | 31 |
| nimble-mac | 0.60 [0.50-0.70] | 0.88 [0.79-0.93] | 31 |

## Shortlist split

Correct links by the expected endpoint's rank in the shortlist, over the link cases each run scored.

| run | rank 0-14 | rank 15-19 | absent |
|---|---|---|---|
| rules | 4/50 | 0/6 | 0/25 |
| qwen3c30 | 25/50 | 3/6 | 0/25 |
| nimble | 42/50 | 5/6 | 0/25 |
| nimble-mac | 44/50 | 5/6 | 0/25 |

## By tag

Correct (correct_link or correct_none) over cases, normal runs.

| tag (cases) | rules | qwen3c30 | nimble | nimble-mac |
|---|---|---|---|---|
| same-member (80) | 4 | 28 | 47 | 49 |
| cross-member (1) | 0 | 0 | 0 | 0 |
| external (24) | 24 | 24 | 24 | 24 |
| cross-language (7) | 7 | 7 | 7 | 7 |
| not-http (33) | 33 | 32 | 29 | 29 |
| test-client (1) | 1 | 1 | 1 | 1 |
| config (88) | 11 | 35 | 54 | 56 |
| constants (29) | 2 | 13 | 22 | 23 |
| wrapper (46) | 8 | 21 | 23 | 26 |
| prefix (80) | 4 | 28 | 47 | 49 |
| lookalike (52) | 4 | 17 | 30 | 32 |
| param (6) | 4 | 4 | 2 | 2 |
| multi-target (1) | 0 | 0 | 1 | 0 |
| dev-tool (6) | 5 | 5 | 5 | 5 |

## Without dev-tool

All workspaces, cases tagged dev-tool removed.

| run | n | CL | WL | FL | MS | CN | ER | precision [95%] | recall [95%] |
|---|---|---|---|---|---|---|---|---|---|
| rules | 135 | 4 | 8 | 0 | 68 | 55 | 0 | 0.33 [0.14-0.61] | 0.05 [0.02-0.12] |
| rules (oracle) | 135 | 4 | 8 | 0 | 68 | 55 | 0 | 0.33 [0.14-0.61] | 0.05 [0.02-0.12] |
| qwen3c30 | 135 | 28 | 4 | 1 | 48 | 54 | 0 | 0.85 [0.69-0.93] | 0.35 [0.25-0.46] |
| qwen3c30 (oracle) | 135 | 37 | 4 | 1 | 39 | 54 | 0 | 0.88 [0.75-0.95] | 0.46 [0.36-0.57] |
| nimble | 135 | 47 | 11 | 6 | 22 | 49 | 0 | 0.73 [0.62-0.83] | 0.59 [0.48-0.69] |
| nimble (oracle) | 135 | 68 | 7 | 6 | 5 | 49 | 0 | 0.84 [0.74-0.90] | 0.85 [0.76-0.91] |
| nimble-mac | 135 | 49 | 10 | 6 | 21 | 49 | 0 | 0.75 [0.64-0.84] | 0.61 [0.50-0.71] |
| nimble-mac (oracle) | 135 | 70 | 6 | 6 | 4 | 49 | 0 | 0.85 [0.76-0.91] | 0.88 [0.78-0.93] |

## Paired

Exact two-sided sign test on cases where exactly one of the two is correct.

### Between deciders (normal)

| pair | only first | only second | p (sign test) | same outcome |
|---|---|---|---|---|
| rules vs qwen3c30 | 4 | 27 | 0.0000 | 101/141 |
| rules vs nimble | 6 | 43 | 0.0000 | 81/141 |
| rules vs nimble-mac | 6 | 45 | 0.0000 | 80/141 |
| qwen3c30 vs nimble | 5 | 19 | 0.0066 | 109/141 |
| qwen3c30 vs nimble-mac | 5 | 21 | 0.0025 | 107/141 |
| nimble vs nimble-mac | 2 | 4 | 0.6875 | 134/141 |

### Normal vs oracle

| pair | only first | only second | p (sign test) | same outcome |
|---|---|---|---|---|
| rules vs rules (oracle) | 0 | 0 | 1.0000 | 141/141 |
| qwen3c30 vs qwen3c30 (oracle) | 2 | 11 | 0.0225 | 126/141 |
| nimble vs nimble (oracle) | 0 | 22 | 0.0000 | 119/141 |
| nimble-mac vs nimble-mac (oracle) | 0 | 22 | 0.0000 | 119/141 |

## Latency, calibration, errors

### Latency p50/p95 (ms)

| run | eshop | airflow | sentry |
|---|---|---|---|
| rules | 0/0 | 0/0 | 0/0 |
| rules (oracle) | 0/0 | 0/0 | 0/0 |
| qwen3c30 | 1049/1684 | 6941/8305 | 1265/1979 |
| qwen3c30 (oracle) | 772/1174 | 7004/8268 | 621/1180 |
| nimble | 568/660 | 1456/1991 | 852/974 |
| nimble (oracle) | 572/666 | 1433/1929 | 947/1395 |
| nimble-mac | 2290/2565 | 5941/6098 | 3494/3998 |
| nimble-mac (oracle) | 2258/2562 | 5967/6211 | 32/3861 |

### Calibration (correct/n by confidence bucket, all workspaces)

Buckets are disjoint: [0.5,0.7), [0.7,0.9), [0.9,1.0]. The `<0.5` column is only a count of decisions below 0.5 (the report keeps no correct count for them).

| run | <0.5 (n) | 0.5-0.7 | 0.7-0.9 | 0.9-1.0 |
|---|---|---|---|---|
| rules | 0 | - | - | - |
| rules (oracle) | 0 | - | - | - |
| qwen3c30 | 0 | - | - | 87/141 |
| qwen3c30 (oracle) | 0 | - | - | 96/141 |
| nimble | 9 | 4/7 | 4/7 | 90/118 |
| nimble (oracle) | 8 | 6/8 | 5/9 | 109/116 |
| nimble-mac | 9 | 3/5 | 8/12 | 88/115 |
| nimble-mac (oracle) | 7 | 4/6 | 10/14 | 107/114 |

### Decision errors

| run | errors |
|---|---|
| rules | 0 |
| rules (oracle) | 0 |
| qwen3c30 | 0 |
| qwen3c30 (oracle) | 0 |
| nimble | 0 |
| nimble (oracle) | 0 |
| nimble-mac | 0 |
| nimble-mac (oracle) | 0 |

### Run problems

None: every run has an available report for every workspace.
