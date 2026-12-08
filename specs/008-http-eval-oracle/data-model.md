# Data Model: HTTP Evaluation Oracle Shortlist

In-memory only; nothing is stored.

## Placement (per live endpoint case, oracle run)

| Answer's index on retrieval's shortlist | Result | `placed` |
|---|---|---|
| 0–14 | unchanged | no |
| 15–19 | removed, re-inserted at `oracleIndex(caller, 15)` | yes |
| absent, list full (20) | lowest-ranked dropped, inserted at `oracleIndex(caller, 15)` | yes |
| absent, list of n < 20 | inserted at `oracleIndex(caller, min(15, n+1))`, size n+1 | yes |

Other candidates keep their relative order. "Listed" means any candidate with the answer's endpoint id;
an added answer is the first extracted endpoint with that id. `none` and stale cases: no placement.

Validation (oracle run only): two live cases for one caller with different `expect` → exit 1 naming the
caller, before any model request.

## Oracle totals (per report)

| Field | JSON key | Value |
|---|---|---|
| Oracle | `oracle` | true for `--oracle`, else false (always present) |
| OraclePlaced | `oracle_placed` | count of placements with `placed` = yes, one per caller; 0 without `--oracle` (always present) |

`shortlist_recall` keeps its meaning: retrieval's shortlist, before placement.
