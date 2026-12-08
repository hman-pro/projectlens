# Research: HTTP Evaluation Oracle Shortlist

## R1. Caller-derived index

- **Decision**: `fnv.New32a()` over the caller id bytes, modulo the number of slots
  (`min(15, len(rest)+1)`, where `rest` is the shortlist without the answer and, when it was full and lacked
  the answer, without its lowest-ranked candidate).
- **Rationale**: standard library, stable across Go versions and hosts (SC-004), spreads ids over the slots,
  and is what the local experiment used, so the hash itself is not a new variable. One formula covers moved
  (rest has at least 15 entries → 15 slots) and added answers.
- **Alternatives**: seeded random (needs a recorded seed, adds a flag); always index 0 (measures
  first-position bias, not the decider); the answer's retrieval rank clamped to 14 (piles moved answers at
  14).

## R2. Why 15

- **Decision**: a fixed `OracleSlots = 15` for every decider.
- **Rationale**: the smallest option limit of any known model is 16 (`autotrust-jev`, and the default for
  unknown models; `autotrust.go` `optionLimit`), one option being "none", so the first 15 candidates survive
  every cap. qwen has no cap; nimble takes 26. A per-decider bound would give deciders different
  shortlists and break SC-002's same-question comparison across deciders. A guard test pins the ≥ 16 floor
  (FR-012).

## R3. Differences from the local experiment

- **Decision**: answers at 0–14 stay in place; recall is computed on retrieval's shortlist; conflicting
  duplicate callers are refused.
- **Rationale**: the experiment (`oracleInsert`) re-positioned every answer, so listed cases asked a
  different question than a normal run, and it overwrote the recorded shortlist, so its reported
  `shortlist_recall` was the oracle's (always 1.0 for live endpoint cases). The user chose keep-in-place on
  2026-12-08 so that normal minus oracle isolates retrieval's misses. The published oracle numbers are
  re-measured with this mode.
