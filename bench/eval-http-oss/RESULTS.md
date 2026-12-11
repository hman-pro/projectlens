# eval-http OSS benchmark results

ProjectLens commit: `af5fec629606f5d8a79cfa3fa7856d320aab6ee4`

| workspace | cases | stale | shortlist recall |
|---|---|---|---|
| eshop | 46 | 1 | 1.00 |
| airflow | 83 | 2 | 0.86 |
| sentry | 31 | 12 | 1.00 |

Note: stale counts differ between runs of eshop (nimble 0, nimble-mac 0, qwen3c30 0, rules 1). The rules runs were regenerated with current extraction, which no longer extracts a commented-out call (eshop e006, an `expect: none` case), so it is stale there and still scored in the earlier model runs; no link changed.

## Scores

The all-workspaces rows and every comparison below include only runs with an available report for every workspace (see Run problems); per-workspace rows use whatever is available.

### All workspaces

| run | n | CL | WL | FL | MS | CN | ER | precision [95%] | recall [95%] |
|---|---|---|---|---|---|---|---|---|---|
| rules | 145 | 6 | 1 | 0 | 79 | 59 | 0 | 0.86 [0.49-0.97] | 0.07 [0.03-0.14] |
| rules (oracle) | 145 | 6 | 1 | 0 | 79 | 59 | 0 | 0.86 [0.49-0.97] | 0.07 [0.03-0.14] |
| qwen3c30 | 146 | 30 | 3 | 1 | 53 | 59 | 0 | 0.88 [0.73-0.95] | 0.35 [0.26-0.45] |
| qwen3c30 (oracle) | 146 | 36 | 3 | 1 | 47 | 59 | 0 | 0.90 [0.77-0.96] | 0.42 [0.32-0.52] |
| nimble | 146 | 60 | 10 | 6 | 16 | 54 | 0 | 0.79 [0.69-0.87] | 0.70 [0.59-0.78] |
| nimble (oracle) | 146 | 77 | 6 | 6 | 3 | 54 | 0 | 0.87 [0.78-0.92] | 0.90 [0.81-0.94] |
| nimble-mac | 146 | 61 | 10 | 5 | 15 | 55 | 0 | 0.80 [0.70-0.88] | 0.71 [0.61-0.79] |
| nimble-mac (oracle) | 146 | 78 | 6 | 5 | 2 | 55 | 0 | 0.88 [0.79-0.93] | 0.91 [0.83-0.95] |

### eshop

| run | n | CL | WL | FL | MS | CN | ER | precision [95%] | recall [95%] |
|---|---|---|---|---|---|---|---|---|---|
| rules | 45 | 2 | 0 | 0 | 27 | 16 | 0 | 1.00 [0.34-1.00] | 0.07 [0.02-0.22] |
| rules (oracle) | 45 | 2 | 0 | 0 | 27 | 16 | 0 | 1.00 [0.34-1.00] | 0.07 [0.02-0.22] |
| qwen3c30 | 46 | 9 | 0 | 0 | 20 | 17 | 0 | 1.00 [0.70-1.00] | 0.31 [0.17-0.49] |
| qwen3c30 (oracle) | 46 | 8 | 0 | 0 | 21 | 17 | 0 | 1.00 [0.68-1.00] | 0.28 [0.15-0.46] |
| nimble | 46 | 23 | 1 | 1 | 5 | 16 | 0 | 0.92 [0.75-0.98] | 0.79 [0.62-0.90] |
| nimble (oracle) | 46 | 26 | 1 | 1 | 2 | 16 | 0 | 0.93 [0.77-0.98] | 0.90 [0.74-0.96] |
| nimble-mac | 46 | 24 | 1 | 0 | 4 | 17 | 0 | 0.96 [0.80-0.99] | 0.83 [0.65-0.92] |
| nimble-mac (oracle) | 46 | 27 | 1 | 0 | 1 | 17 | 0 | 0.96 [0.82-0.99] | 0.93 [0.78-0.98] |

### airflow

| run | n | CL | WL | FL | MS | CN | ER | precision [95%] | recall [95%] |
|---|---|---|---|---|---|---|---|---|---|
| rules | 81 | 4 | 1 | 0 | 51 | 25 | 0 | 0.80 [0.38-0.96] | 0.07 [0.03-0.17] |
| rules (oracle) | 81 | 4 | 1 | 0 | 51 | 25 | 0 | 0.80 [0.38-0.96] | 0.07 [0.03-0.17] |
| qwen3c30 | 81 | 21 | 3 | 1 | 32 | 24 | 0 | 0.84 [0.65-0.94] | 0.38 [0.26-0.51] |
| qwen3c30 (oracle) | 81 | 28 | 3 | 1 | 25 | 24 | 0 | 0.88 [0.72-0.95] | 0.50 [0.37-0.63] |
| nimble | 81 | 36 | 9 | 4 | 11 | 21 | 0 | 0.73 [0.60-0.84] | 0.64 [0.51-0.76] |
| nimble (oracle) | 81 | 50 | 5 | 4 | 1 | 21 | 0 | 0.85 [0.73-0.92] | 0.89 [0.79-0.95] |
| nimble-mac | 81 | 36 | 9 | 4 | 11 | 21 | 0 | 0.73 [0.60-0.84] | 0.64 [0.51-0.76] |
| nimble-mac (oracle) | 81 | 50 | 5 | 4 | 1 | 21 | 0 | 0.85 [0.73-0.92] | 0.89 [0.79-0.95] |

### sentry

| run | n | CL | WL | FL | MS | CN | ER | precision [95%] | recall [95%] |
|---|---|---|---|---|---|---|---|---|---|
| rules | 19 | 0 | 0 | 0 | 1 | 18 | 0 | - | 0.00 [0.00-0.79] |
| rules (oracle) | 19 | 0 | 0 | 0 | 1 | 18 | 0 | - | 0.00 [0.00-0.79] |
| qwen3c30 | 19 | 0 | 0 | 0 | 1 | 18 | 0 | - | 0.00 [0.00-0.79] |
| qwen3c30 (oracle) | 19 | 0 | 0 | 0 | 1 | 18 | 0 | - | 0.00 [0.00-0.79] |
| nimble | 19 | 1 | 0 | 1 | 0 | 17 | 0 | 0.50 [0.09-0.91] | 1.00 [0.21-1.00] |
| nimble (oracle) | 19 | 1 | 0 | 1 | 0 | 17 | 0 | 0.50 [0.09-0.91] | 1.00 [0.21-1.00] |
| nimble-mac | 19 | 1 | 0 | 1 | 0 | 17 | 0 | 0.50 [0.09-0.91] | 1.00 [0.21-1.00] |
| nimble-mac (oracle) | 19 | 1 | 0 | 1 | 0 | 17 | 0 | 0.50 [0.09-0.91] | 1.00 [0.21-1.00] |

## Retrieval vs decision

Oracle placed = link cases whose expected endpoint was absent from the shortlist or ranked 15-19.

| decider | recall (normal) | recall (oracle) | oracle placed |
|---|---|---|---|
| rules | 0.07 [0.03-0.14] | 0.07 [0.03-0.14] | 12 |
| qwen3c30 | 0.35 [0.26-0.45] | 0.42 [0.32-0.52] | 20 |
| nimble | 0.70 [0.59-0.78] | 0.90 [0.81-0.94] | 20 |
| nimble-mac | 0.71 [0.61-0.79] | 0.91 [0.83-0.95] | 20 |

## Shortlist split

Correct links by the expected endpoint's rank in the shortlist, over the link cases each run scored.

| run | rank 0-14 | rank 15-19 | absent |
|---|---|---|---|
| rules | 6/74 | 0/4 | 0/8 |
| qwen3c30 | 29/74 | 1/4 | 0/8 |
| nimble | 59/74 | 1/4 | 0/8 |
| nimble-mac | 60/74 | 1/4 | 0/8 |

## By tag

Correct (correct_link or correct_none) over cases, normal runs.

| tag (cases) | rules | qwen3c30 | nimble | nimble-mac |
|---|---|---|---|---|
| same-member (85) | 6 | 30 | 59 | 60 |
| cross-member (1) | 0 | 0 | 1 | 1 |
| external (24) | 24 | 24 | 24 | 24 |
| cross-language (7) | 7 | 7 | 7 | 7 |
| not-http (33) | 32 | 32 | 29 | 29 |
| test-client (1) | 1 | 1 | 0 | 0 |
| config (92) | 13 | 37 | 66 | 67 |
| constants (29) | 2 | 11 | 23 | 24 |
| wrapper (48) | 11 | 20 | 28 | 30 |
| prefix (84) | 6 | 30 | 58 | 59 |
| lookalike (52) | 5 | 19 | 35 | 35 |
| param (7) | 4 | 4 | 4 | 6 |
| multi-target (1) | 1 | 0 | 1 | 1 |
| dev-tool (6) | 5 | 5 | 5 | 5 |

## Without dev-tool

All workspaces, cases tagged dev-tool removed.

| run | n | CL | WL | FL | MS | CN | ER | precision [95%] | recall [95%] |
|---|---|---|---|---|---|---|---|---|---|
| rules | 139 | 6 | 1 | 0 | 78 | 54 | 0 | 0.86 [0.49-0.97] | 0.07 [0.03-0.15] |
| rules (oracle) | 139 | 6 | 1 | 0 | 78 | 54 | 0 | 0.86 [0.49-0.97] | 0.07 [0.03-0.15] |
| qwen3c30 | 140 | 30 | 3 | 1 | 52 | 54 | 0 | 0.88 [0.73-0.95] | 0.35 [0.26-0.46] |
| qwen3c30 (oracle) | 140 | 36 | 3 | 1 | 46 | 54 | 0 | 0.90 [0.77-0.96] | 0.42 [0.32-0.53] |
| nimble | 140 | 59 | 10 | 5 | 16 | 50 | 0 | 0.80 [0.69-0.87] | 0.69 [0.59-0.78] |
| nimble (oracle) | 140 | 76 | 6 | 5 | 3 | 50 | 0 | 0.87 [0.79-0.93] | 0.89 [0.81-0.94] |
| nimble-mac | 140 | 60 | 10 | 4 | 15 | 51 | 0 | 0.81 [0.71-0.88] | 0.71 [0.60-0.79] |
| nimble-mac (oracle) | 140 | 77 | 6 | 4 | 2 | 51 | 0 | 0.89 [0.80-0.94] | 0.91 [0.83-0.95] |

## Paired

Exact two-sided sign test on cases where exactly one of the two is correct.

### Between deciders (normal)

| pair | only first | only second | p (sign test) | same outcome |
|---|---|---|---|---|
| rules vs qwen3c30 | 6 | 29 | 0.0001 | 107/145 |
| rules vs nimble | 6 | 54 | 0.0000 | 75/145 |
| rules vs nimble-mac | 5 | 55 | 0.0000 | 75/145 |
| qwen3c30 vs nimble | 5 | 30 | 0.0000 | 104/146 |
| qwen3c30 vs nimble-mac | 4 | 31 | 0.0000 | 104/146 |
| nimble vs nimble-mac | 0 | 2 | 0.5000 | 144/146 |

### Normal vs oracle

| pair | only first | only second | p (sign test) | same outcome |
|---|---|---|---|---|
| rules vs rules (oracle) | 0 | 0 | 1.0000 | 145/145 |
| qwen3c30 vs qwen3c30 (oracle) | 1 | 7 | 0.0703 | 138/146 |
| nimble vs nimble (oracle) | 0 | 17 | 0.0000 | 129/146 |
| nimble-mac vs nimble-mac (oracle) | 0 | 17 | 0.0000 | 129/146 |

## Latency, calibration, errors

### Latency p50/p95 (ms)

| run | eshop | airflow | sentry |
|---|---|---|---|
| rules | 0/0 | 0/0 | 0/0 |
| rules (oracle) | 0/0 | 0/0 | 0/0 |
| qwen3c30 | 942/1789 | 8323/9378 | 1298/2744 |
| qwen3c30 (oracle) | 612/941 | 7444/9689 | 701/1638 |
| nimble | 630/1143 | 1448/1495 | 986/1543 |
| nimble (oracle) | 616/1152 | 1470/2133 | 849/978 |
| nimble-mac | 5090/8000 | 13330/18244 | 3431/3981 |
| nimble-mac (oracle) | 24/5210 | 5880/6066 | 31/82 |

### Calibration (correct/n by confidence bucket, all workspaces)

Buckets are disjoint: [0.5,0.7), [0.7,0.9), [0.9,1.0]. The `<0.5` column is only a count of decisions below 0.5 (the report keeps no correct count for them).

| run | <0.5 (n) | 0.5-0.7 | 0.7-0.9 | 0.9-1.0 |
|---|---|---|---|---|
| rules | 0 | - | - | - |
| rules (oracle) | 0 | - | - | - |
| qwen3c30 | 0 | - | - | 89/146 |
| qwen3c30 (oracle) | 0 | - | - | 95/146 |
| nimble | 2 | 5/8 | 9/16 | 100/120 |
| nimble (oracle) | 2 | 5/7 | 9/12 | 117/125 |
| nimble-mac | 4 | 4/5 | 9/14 | 100/123 |
| nimble-mac (oracle) | 4 | 4/5 | 9/13 | 117/124 |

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

## Spec 010: honest callers

### Coverage of the callers answer (spec 010 SC-001)

A labelled link case is covered when its endpoint is the call's link target, is on the call's candidate list, or the call cannot be ruled out for it. Measured over scored link cases (the endpoint was extracted). Cases the rules decider matched to a wrong endpoint on a fully resolved path are excluded and counted apart (the answer shows that wrong link, FR-003); link cases not scored (the endpoint or caller was not extracted) are listed apart and are not counted as misses. The rules decider is the only decider; coverage does not depend on a model.

| workspace | scored link cases | wrongly matched, resolved (excluded) | measured | covered | not covered | unscored link cases |
|---|---|---|---|---|---|---|
| eshop | 29 | 0 | 29 | 29 | 0 | 0 |
| airflow | 56 | 0 | 56 | 56 | 0 | 2 (a010, a031) |
| sentry | 1 | 0 | 1 | 1 | 0 | 12 (s001, s002, s003, s004, s005, s006, s007, s008, s009, s010, s012, s013) |
| all | 86 | 0 | 86 | 86 | 0 | |

Covered: 86 of 86 measured link cases (100%). Not covered: none. Excluded (wrongly matched on a resolved path): none.

### Cannot be ruled out, size per labelled endpoint (spec 010 SC-002)

For each labelled link case's endpoint, how many calls of the workspace cannot be ruled out as its callers (every call counted with the answer's own rule; rules is the only decider). Median and p90 over the scored link cases (nearest rank).

| workspace | link cases | median | p90 |
|---|---|---|---|
| eshop | 29 | 0 | 0 |
| airflow | 56 | 30 | 191 |
| sentry | 1 | 36 | 36 |
| all | 86 | 18 | 165 |

### Recall by shortlist depth

Link cases scored by the rules run whose endpoint ranks within the first k of every endpoint (the shortlist ranks callers by shared literal segments; the answer's shortlist is k = 20). "absent" counts cases whose endpoint is not among the candidates at all.

| workspace | link cases | k=1 | k=5 | k=10 | k=20 | k=50 | k=100 | any rank | absent |
|---|---|---|---|---|---|---|---|---|---|
| eshop | 29 | 14 | 21 | 25 | 29 | 29 | 29 | 29 | 0 |
| airflow | 56 | 31 | 43 | 44 | 48 | 52 | 52 | 56 | 0 |
| sentry | 1 | 1 | 1 | 1 | 1 | 1 | 1 | 1 | 0 |
| all | 86 | 46 | 65 | 70 | 78 | 82 | 82 | 86 | 0 |

### Miss causes by path state

Scored link cases by the call's path state (and source, for a path not resolved), over all workspaces: how many rules linked correctly, how many have the endpoint within the shortlist (rank 0-19), how many are covered by the callers answer, and how many are not.

| path state / source | link cases | linked by rules | in shortlist | covered | not covered |
|---|---|---|---|---|---|
| partial / call_result | 3 | 0 | 3 | 3 | 0 |
| partial / field | 3 | 3 | 3 | 3 | 0 |
| partial / local | 6 | 0 | 6 | 6 | 0 |
| partial / parameter | 1 | 0 | 1 | 1 | 0 |
| partial / unknown | 2 | 0 | 2 | 2 | 0 |
| resolved | 4 | 3 | 4 | 4 | 0 |
| several / call_result | 21 | 0 | 21 | 21 | 0 |
| several / field | 1 | 0 | 1 | 1 | 0 |
| several / local | 6 | 0 | 6 | 6 | 0 |
| several / parameter | 6 | 0 | 6 | 6 | 0 |
| several / unknown | 5 | 0 | 5 | 5 | 0 |
| unresolved / call_result | 3 | 0 | 0 | 3 | 0 |
| unresolved / local | 12 | 0 | 12 | 12 | 0 |
| unresolved / parameter | 2 | 0 | 2 | 2 | 0 |
| unresolved / unknown | 11 | 0 | 6 | 11 | 0 |

## Spec 011: caller value sets

Stored facts with value sets (`./run.sh rules`), as scored by the rules decider. States count every scored case, link or none. The model deciders' rows above (qwen3c30, nimble, nimble-mac) come from earlier runs and were not repeated for spec 011; the rules rows, the spec 010 tables and this section are from the commit named at the top.

| workspace | value sets | resolved | several | partial | unresolved | closed set | median values per closed set | not_fit link cases | wrong rule match, resolved | wrong rule match, several |
|---|---|---|---|---|---|---|---|---|---|---|
| eshop | yes | 2 | 7 | 5 | 31 | 9/45 | 1 | 0 | 0 | 0 |
| airflow | yes | 4 | 37 | 11 | 29 | 41/81 | 1 | 0 | 0 | 0 |
| sentry | yes | 1 | 2 | 2 | 14 | 3/19 | 1 | 0 | 0 | 0 |
| all | yes | 7 | 46 | 18 | 74 | 53/145 | 1 | 0 | 0 | 0 |

Open reasons (cases whose set is open), by workspace:

| workspace | ambiguous_call | library_call | no_call_site | unknown_binding |
|---|---|---|---|---|
| eshop | 14 | 2 | 0 | 20 |
| airflow | 13 | 8 | 1 | 18 |
| sentry | 1 | 5 | 0 | 10 |
| all | 28 | 15 | 1 | 48 |

### Rules matched, before and after

Before = the text path (`--reextract`, no value sets); after = stored facts with value sets. Rules matched = cases the rules decider linked to an endpoint. Endpoint aliasing already matches between the two paths, so the difference is the value-set effect (research R9: a field resolved by config key name becomes `several` when its set is not own-local, and is no longer matched), plus two rule changes that only the stored path feels: a `several` value relative to an unknown base, or a catch-all route, never decides a match.

| workspace | matched before | matched after | covered before | covered after | median before | median after | p90 before | p90 after | shortlist recall before | shortlist recall after |
|---|---|---|---|---|---|---|---|---|---|---|
| eshop | 2 | 2 | 29/29 | 29/29 | 0 | 0 | 0 | 0 | 0.90 | 1.00 |
| airflow | 16 | 5 | 56/56 | 56/56 | 32 | 30 | 203 | 191 | 0.73 | 0.86 |
| sentry | 0 | 0 | 1/1 | 1/1 | 52 | 36 | 52 | 36 | 1.00 | 1.00 |
| all | 18 | 7 | | | | | | | | |

### Spec 011 success criteria (public set)

| criterion | target | measured | met |
|---|---|---|---|
| SC-001 shortlist recall at 20 | 0.79 (68/86) to at least 0.85 | 78/86 = 0.91 | yes |
| SC-002 Airflow cannot-be-ruled-out median | 35 to at most 17 | 30 | NO |
| SC-002 Airflow p90 | 194 to below 194 | 191 | yes |
| SC-004 coverage | 85/86 does not drop | 86/86 | yes |
| SC-004 wrong rule matches, resolved + several | 0 | 0 + 0 | yes |
| SC-005 reindex time, sentry (largest public member) | at most +10% | 28.9 s to 31.1 s (+7.5%), median of 3 | yes |
| SC-005 callers answer | under 200 ms | worst 15.6 ms of 18 calls on 3 endpoints | yes |
| SC-005 peak memory of that reindex (no target) | | 727 MB to 1988 MB (2.7x), median | |

Performance method: lens reindex --full --repo sentry, Ollama endpoints pointed at a closed port so the embed step fails at once (times are the code stage, HTTP facts included, plus the failed embed start); main (3ede264) built into a scratch worktree and a scratch database; /usr/bin/time -l; get_http_links mode=callers over Streamable HTTP MCP against the airflow member, first call of each endpoint included.
Timing, memory and latency were taken at product commit 46f64b2; the later fixes (b55dc33..af5fec6: ambiguous wrapper edges, rule matching, may-reach) do not touch the indexing hot path and were not re-timed.

