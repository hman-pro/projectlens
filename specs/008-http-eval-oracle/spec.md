# Feature Specification: HTTP Evaluation Oracle Shortlist

**Feature Branch**: `008-http-eval-oracle`

**Created**: 2026-12-08

**Status**: Draft

**Input**: User description: "eval-http oracle shortlist mode `--oracle`, so a decider is measured apart from retrieval: the labelled endpoint is guaranteed to be among the first 15 candidates of each live endpoint case, left in place when retrieval already put it there, otherwise placed at a caller-derived position; the report keeps retrieval's real shortlist recall and says the run was an oracle run. (Full text: the feature request; summarized in the sections below.)"

## Context

Spec 006 built `lens eval-http`, which scores deciders that answer "which endpoint in this workspace does
this HTTP client call reach, or none?". A decider chooses from the caller's shortlist: the 20 candidates
retrieval ranks best. It cannot pick an endpoint that is not on that list. On the public benchmark (eShop,
Apache Airflow, Sentry with Snuba) only 56 of 91 labelled links are on their shortlist, so a decider's
recall mixes two things: whether retrieval listed the right endpoint, and whether the decider then picked
it.

A maintainer comparing decision models, or choosing whether to improve retrieval or the decision step,
needs the two measured apart. Today that takes a local patch, and the patch both moved every answer
(even ones retrieval already listed) and reported its own recall in place of retrieval's. This feature
adds an oracle mode to the product: retrieval's mistakes are removed, and nothing else changes, so the
difference between a normal run and an oracle run is exactly the cost of retrieval. Spec 007 (input
fitting) is already in place; the public benchmark package depends on both.

## Clarifications

### Session 2026-12-08

- Q: When is a cases file with a conflicting caller refused? → A: When the run loads it, before any model request.
- Q: Is a caller named twice with the same expected answer a conflict? → A: No; only different expected answers conflict, and the answer is placed once.
- Q: Is the placed count split into moved and added? → A: No, one count; the split can be read from a candidates file.

## User Scenarios & Testing *(mandatory)*

### User Story 1 - Measure a decider with retrieval held out (Priority: P1)

A maintainer runs `lens eval-http` twice on the same cases: once normally and once with `--oracle`. In
the oracle run, every case that expects an endpoint has that endpoint among the first 15 candidates, so
each decider is scored on its decision alone. Cases retrieval already got right ask the exact same
question in both runs, so the gap between the two reports is caused only by the cases retrieval missed.

**Why this priority**: it is the whole feature; without it the published "retrieval vs decision" numbers
cannot be reproduced from the main branch.

**Independent Test**: run the fixture workspace with and without `--oracle` against test servers that
record every request; listed cases send identical requests, every live endpoint case's answer is within
the first 15 candidates in the oracle run, and the shortlist recall is the same in both reports.

**Acceptance Scenarios**:

1. **Given** no `--oracle`, **When** the run completes, **Then** the text report and every request sent
   to a model are byte-identical to today's, and the JSON report differs only by the two new totals keys
   (oracle off, zero placed).
2. **Given** `--oracle` and a case whose answer is already at index 0–14 of the shortlist, **When** the
   run asks it, **Then** the shortlist and the question are identical to a normal run's.
3. **Given** `--oracle` and a case whose answer is at index 15–19, **When** the run asks it, **Then** the
   answer is moved to the index in 0–14 derived from the caller id, the other candidates keep their
   relative order, and the shortlist size is unchanged.
4. **Given** `--oracle` and a case whose answer is not on a full shortlist, **When** the run asks it,
   **Then** the answer is placed at the index in 0–14 derived from the caller id, the lowest-ranked
   candidate is dropped, and the shortlist still has 20 candidates.
5. **Given** `--oracle` and a case expecting "none" or a stale case, **When** the run reaches it, **Then**
   its shortlist is unchanged.

---

### User Story 2 - Read an oracle report without confusing it with a normal one (Priority: P2)

A reader of a report (a maintainer, or someone reproducing the published benchmark) can tell from the
report alone whether it came from an oracle run, how many answers the oracle placed, and what retrieval's
own shortlist recall was.

**Why this priority**: an oracle report mistaken for a normal one overstates the whole system's accuracy.

**Independent Test**: produce JSON and text reports with and without `--oracle` and check the oracle flag,
the placed count and the shortlist recall.

**Acceptance Scenarios**:

1. **Given** an oracle run, **When** the JSON report is produced, **Then** its totals say the run was an
   oracle run and give the number of answers placed (moved or added), and the shortlist recall equals the
   normal run's.
2. **Given** an oracle run, **When** the text report is produced, **Then** it has one line stating that
   the shortlist was an oracle shortlist and how many answers were placed.
3. **Given** a normal run, **When** the JSON report is produced, **Then** the oracle flag is false and the
   placed count is 0.

---

### Edge Cases

- A shortlist shorter than 15 that lacks the answer: the answer is added at the caller-derived index
  within 0 to the list's length, and the list grows by one. (Retrieval fills every shortlist to 20 when the
  workspace has 20 endpoints, so this mostly arises in small workspaces and tests.)
- Two endpoints sharing an id (two routes declared on one line): the answer counts as listed if any
  candidate has its id; when it is added, the first extracted endpoint with that id is used (FR-005).
- One caller named by two live cases with different expected answers: with `--oracle` the cases file is
  invalid (exit 1, naming the caller); without it, the file loads as today (FR-008).
- A decider whose option limit cuts the list (spec 006): every known model accepts at least 16 options, one
  of them "none", so an answer within the first 15 is never cut (FR-003, FR-012).
- Input fitting (spec 007) removes configuration values only, never candidates, so it cannot remove a
  placed answer.
- `lens eval-http candidates`, which writes labelling files, has no `--oracle` flag: a labeller must never
  see the expected answers (FR-001).

## Requirements *(mandatory)*

### Functional Requirements

**Mode**

- **FR-001**: `lens eval-http` MUST accept a `--oracle` flag, off by default. `lens eval-http candidates`
  MUST NOT accept it (an unknown flag, non-zero exit).
- **FR-002**: Without `--oracle`, every shortlist, question, model request and text report MUST be
  unchanged; the JSON report gains only the two keys of FR-010.

**Placement**

- **FR-003**: With `--oracle`, for every live case whose expected answer is an endpoint (not "none", not
  stale), the expected endpoint MUST be on that caller's shortlist at an index in 0–14 (indexes count from
  0). The bound of 15 is fixed for every decider: it is the fewest options any known decision model
  accepts (16) minus the "none" option, so every decider gets the same shortlist and none cuts the answer.
- **FR-004**: Placement MUST follow these rules:
  - Answer at index 0–14: left in place; the shortlist is unchanged.
  - Answer at index 15–19: removed and re-inserted at the caller-derived index in 0–14; size unchanged.
  - Answer not on the shortlist: inserted at the caller-derived index (in 0–14, or in 0 to the list's
    length when the list has fewer than 15 candidates); when the list already has 20 candidates, the
    lowest-ranked one is dropped first, so the size stays 20.
  - The other candidates keep their relative order.
- **FR-005**: The answer counts as listed if any candidate has its endpoint id. When the answer is added,
  the first extracted endpoint with that id is used.
- **FR-006**: The caller-derived index MUST depend only on the caller id, through a fixed hash, so the same
  caller gets the same index on every run and every machine, and the indexes are spread over the
  available slots rather than always 0.
- **FR-007**: Cases expecting "none", stale cases, and callers not named by a live case MUST keep their
  shortlist unchanged.
- **FR-008**: With `--oracle`, a cases file naming one caller in more than one live case with different
  expected answers MUST be refused when the run loads it, before any model request (exit 1, the message
  naming the caller), since one shortlist cannot hold two placements. The same caller named twice with the
  same expected answer is not a conflict; its answer is placed once. Without `--oracle`, cases load as today.
- **FR-009**: Every decider (rules and both model deciders) MUST be asked with the same oracle shortlist.
  Input fitting (spec 007) and the option cap (spec 006) are unchanged and apply to the oracle shortlist.

**Reporting**

- **FR-010**: The JSON report totals MUST always carry two new keys: `oracle` (true for an oracle run,
  otherwise false) and `oracle_placed` (the number of answers moved or added, one per caller: callers named by
  several live cases share one shortlist and, by FR-008, one answer;
  answers left in place, "none" cases and stale cases count 0; always 0 without `--oracle`). The keys are
  additive; every existing key keeps its name and meaning, and the key-set test pins the extended shape
  (constitution VIII).
- **FR-011**: The shortlist recall in every report MUST be retrieval's own, measured on the shortlists
  before placement. The text report MUST show one line naming the oracle shortlist and the placed count,
  only in an oracle run. The operations guide and the eval-http contract MUST be updated in the same change.

**Guard**

- **FR-012**: A test MUST fail if any known model's option limit, or the default option limit, is below 16,
  so a future smaller limit cannot silently break FR-003.

### Key Entities

- **Oracle shortlist** (per caller, oracle run only): the caller's shortlist after placement; what every
  decider is asked with.
- **Placement** (per live endpoint case): left in place, moved, or added, with the caller-derived index.
- **Oracle totals** (per report): whether the run was an oracle run, and how many answers were placed.

## Success Criteria *(mandatory)*

### Measurable Outcomes

- **SC-001**: In an oracle run, every live case that expects an endpoint has that endpoint among the first
  15 candidates every decider is shown (100%).
- **SC-002**: For every case whose answer retrieval already ranked in the first 15, the oracle run sends
  the same request to every model as the normal run (100% identical).
- **SC-003**: The shortlist recall reported by an oracle run equals the normal run's on the same cases.
- **SC-004**: Two oracle runs of the same cases place every answer at the same index, on any machine.
- **SC-005**: On the public benchmark, the oracle run's placed count equals the number of labelled links
  retrieval missed or ranked at 15–19, and a reader can tell from either report alone which kind of run it
  was.

## Assumptions

- A maintainer runs the two modes as two runs; one run never produces both, so a run's model cost is
  unchanged.
- No per-case output is added: the benchmark's analysis uses unique case tags and the existing per-tag
  table.
- The article's oracle numbers come from a local experiment that differed (it moved every answer and
  reported oracle recall); they are re-measured with this mode, from the main branch, before publishing.
- Retrieval, the shortlist size, prompts, deciders and redaction are unchanged.
