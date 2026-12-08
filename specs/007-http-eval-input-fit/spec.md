# Feature Specification: HTTP Evaluation Input Fitting

**Feature Branch**: `007-http-eval-input-fit`

**Created**: 2026-12-08

**Status**: Draft

**Input**: User description: "eval-http decider input fitting and a pinned chat context size: make `lens eval-http` (spec 006) measure model deciders fairly and reproducibly on large workspaces. Fit each question to the decider's input limit only when needed (trim config values, least related first; never send a truncated prompt), pin the chat model's context size, and record the run settings in the report. Amends spec 006 FR-013 and FR-014. (Full text: the feature request; summarized in the sections below.)"

## Context

Spec 006 built `lens eval-http`, which scores deciders that answer "which endpoint in this workspace
does this HTTP client call reach, or none?". Two benchmark runs on real code (a private workspace and a
public one: eShop, Apache Airflow, Sentry with Snuba) showed that the question sent to a model can be
larger than the model accepts:

- The `autotrust` decider's service route rejects a request body over 64 KiB, whatever the model, and the
  `nimble` model rejects more than 8192 input tokens; it never truncates. On Apache Airflow, whose services
  hold hundreds of configuration values each, every `nimble` question was rejected.
- The `qwen` decider's chat service picks its context size from the host's free GPU memory when the
  request sets none, and cuts a longer prompt without saying so. The same run can then give different
  answers on different machines.

The benchmark numbers were produced with a local patch that capped every question at 20 configuration
values. This feature makes the fix part of the product, in a form that changes a question only when it
would not fit, so the published benchmark can be reproduced from the main branch. A separate feature
(spec 008) adds an oracle shortlist; the published benchmark package depends on both.

## Clarifications

### Session 2026-12-08

- Q: When does a `qwen` reply count as a possibly cut prompt? → A: When its reported prompt size is at least the context size minus the reply reserve (the most a fitted question may use).
- Q: What token limit does an unknown `autotrust` model get? → A: 8192, the only measured limit.
- Q: How does a too-large question appear in the outcome counts? → A: As an `error` outcome, also counted in `too_large`.
- Q: What does the rules decider report for the new settings? → A: Empty model, zero limits and zero counts.

## User Scenarios & Testing *(mandatory)*

### User Story 1 - A large workspace gets answers, not rejections (Priority: P1)

A maintainer runs `lens eval-http` with a model decider on a workspace whose services carry many
configuration values. Questions that fit the model are sent exactly as today. Questions that would not
fit have their least related configuration values left out until they fit, so the model answers them
instead of rejecting them. The report says how many questions were trimmed.

**Why this priority**: without it, one of the two leading deciders cannot be measured at all on a large
monorepo, which is exactly where cross-service linking matters.

**Independent Test**: run the fixture workspace with a small autotrust input limit against a test server
that records request sizes; every question is answered or reported too large, no request exceeds the
limit, and the trimmed count is above zero.

**Acceptance Scenarios**:

1. **Given** a question within the decider's limit, **When** the run asks it, **Then** the request is
   byte-identical to the one spec 006 sends (qwen adds only `options.num_ctx`, FR-011), with the full configuration list.
2. **Given** a question over the limit, **When** the run asks it, **Then** configuration values are left
   out, least related to the call first, the kept values keep their original order, and the request is
   within the limit.
3. **Given** a question over the limit even with no configuration values, **When** the run reaches it,
   **Then** no request is sent and the case is a decision error with the reason "question too large for
   the model".
4. **Given** a service that still rejects a request for its size, **When** the decider gets the rejection,
   **Then** it retries once with fewer configuration values, and the case counts as refitted.
5. **Given** any run, **When** the report is produced, **Then** each model decider shows how many questions
   were fitted, refitted, too large, and capped by the option limit, in the JSON report, the text report
   and the error output.

---

### User Story 2 - The same run gives the same answers on any machine (Priority: P2)

A maintainer, or a reader reproducing a published benchmark, runs the `qwen` decider on a different host.
Every request states the context size, so the model reads the same prompt everywhere, and the report
records the settings used.

**Why this priority**: a benchmark is only worth publishing if someone else can reproduce it.

**Independent Test**: run the `qwen` decider against a test server; every request carries the context
size from the flag (32768 by default), and a reply reporting a prompt size at the limit becomes an error.

**Acceptance Scenarios**:

1. **Given** no context-size flag, **When** `qwen` asks a question, **Then** the request sets a context
   size of 32768.
2. **Given** `--qwen-num-ctx 0` or a value not above the reply reserve, **When** the run starts, **Then** it
   exits 1 with a message naming the flag.
3. **Given** a reply that reports a prompt size of at least the context size minus the reply reserve,
   **When** the decider reads it, **Then** the case is a decision error ("prompt may have been cut").
4. **Given** any run, **When** the JSON report is produced, **Then** each decider lists its model, option
   limit, input limit and (for `qwen`) context size.

---

### Edge Cases

- A question with no configuration values that still does not fit: error, no request (FR-006).
- Two configuration values with the same relatedness: the later one is dropped first (FR-005).
- A configuration key that shares only common segments (url, base, host, api, http, a method name):
  it counts as unrelated.
- The option cap and fitting both apply: the cap is applied first, then fitting (FR-003).
- A size rejection after the single retry: a decision error, counted as too large; no third request.
- A host too small for the pinned context size: the model's load failure is a decision error (spec 006
  FR-014/FR-015 rules unchanged), not a silent smaller context.
- An unknown autotrust model: 8192 tokens by default, overridable by flag (FR-002).
- The rules decider and the shortlist: never fitted; they always use the full configuration (FR-009).

## Requirements *(mandatory)*

### Functional Requirements

**Input limits**

- **FR-001**: Each model decider MUST have an input limit. For `autotrust`: a token limit per model and the
  service route's 64 KiB request-body limit. For `qwen`: its context size (FR-011) minus a fixed reserve
  for the reply.
- **FR-002**: The `autotrust` token limit MUST come from a per-model table (`nimble`: 8192) and a
  default of 8192 tokens for unknown models (the only measured limit), and MUST be overridable per run with `--autotrust-input-limit`
  (a positive token count; anything else exits 1).
- **FR-003**: Whether a question fits MUST be decided before sending, from a size estimate that uses one
  fixed bytes-per-token ratio, so the same question is trimmed the same way on every machine. The estimate
  MUST cover everything the model reads: for `qwen` the instructions, the question text and the reply
  format; for `autotrust` the whole request body (question text, instructions and option list), checked
  against both its limits. The option cap (spec 006) is applied before fitting.

**Fitting**

- **FR-004**: A question that fits MUST be sent unchanged, with the full configuration list.
- **FR-005**: A question that does not fit MUST have configuration values left out, and nothing else
  (never the caller, wrapper, or candidates), until it fits. Values are ranked by relatedness: the number
  of distinct name segments the value's key shares with the call's URL expression, enclosing symbol,
  excerpt, and wrapper (URL expression, parameter, symbol, excerpt). Segments come from camelCase, snake,
  kebab and dot splits, case-folded, at least 3 characters long, excluding a fixed list of segments too
  common to tell values apart (documented in the operations guide). The value with the fewest shared
  segments is dropped first; ties drop the later value first. Kept values stay in their original order.
- **FR-006**: A question that does not fit with no configuration values MUST NOT be sent; it is a decision
  error with the reason "question too large for the model", counted as an `error` outcome and in the too-large
  count.
- **FR-007**: If the service still rejects a request for its size (the token-limit rejection or a
  request-too-large status), the decider MUST retry once with fewer configuration values, the reduction
  scaled by the ratio of the limit to the measured size. The case's latency covers both requests. A second
  size rejection is a decision error counted as too large.
- **FR-008**: After each `qwen` reply, if the reply reports a prompt size of at least the context size
  minus the reply reserve (the most a fitted question may use), the answer MUST be a decision error with the reason "prompt may have been cut".
- **FR-009**: Fitting MUST apply only to what a model decider is sent. The shortlist and the rules decider
  MUST use the full configuration.
- **FR-010**: This amends spec 006. FR-013: both model deciders receive the same material for a caller,
  except configuration values left out to fit that decider's input limit. FR-014: each decider is asked
  once per case, except the single retry after a size rejection (FR-007).

**Context size**

- **FR-011**: Every `qwen` request MUST set the model's context size explicitly, from `--qwen-num-ctx`
  (default 32768). A value that is not a whole number above the reply reserve MUST exit 1 with a message
  naming the flag.

**Reporting**

- **FR-012**: The report MUST show, per model decider: the questions fitted, refitted after a rejection,
  too large, and capped by the option limit, plus the model, option limit, input limit (tokens, and bytes
  where it applies) and, for `qwen`, the context size. The counts appear in the JSON report, the text
  report and, when non-zero, as one line on the error output (as the option-cap line does today). The
  rules decider reports an empty model, zero limits and zero counts.
- **FR-013**: All new JSON keys MUST be additive; every existing key keeps its name and meaning, and the
  key-set test pins the extended shape (constitution VIII). The operations guide and the eval-http contract
  MUST be updated in the same change.
- **FR-014**: Fitting MUST NOT change what is redacted: every configuration value sent was redacted by spec
  006's rules, and fitting only removes values.

### Key Entities

- **Input limit**: per model decider; a token limit and, for `autotrust`, a request-body byte limit.
- **Fit outcome** (per question and decider): sent unchanged, fitted, refitted, or too large.
- **Run settings** (per decider, in the report): model, option limit, input limit, context size.

## Success Criteria *(mandatory)*

### Measurable Outcomes

- **SC-001**: On the public benchmark's Apache Airflow workspace, the `nimble` decider's decision errors
  from size rejections fall from every case to zero.
- **SC-002**: On a workspace whose questions all fit, every request is byte-identical to spec 006's (qwen adds only `options.num_ctx`, FR-011) and
  every decider's outcome counts are unchanged.
- **SC-003**: No request sent in the test suite exceeds the decider's input limit, and a question too large
  without configuration sends no request.
- **SC-004**: Two runs of the same cases with the same flags send identical questions, on any host.
- **SC-005**: A reader can rebuild a run's decider settings from its JSON report alone.

## Assumptions

- The size estimate is conservative by design. A question it trims might have fit, which costs some
  configuration context. The retry (FR-007) covers the opposite error.
- The 32768 default is the context size the published benchmark's host chose on its own (confirmed in its
  server log), so the published `qwen` numbers stay comparable.
- Prompt wording does not change (a prompt hint tried locally made `qwen` worse); the oracle shortlist is
  spec 008; extractor improvements are separate work.
- The bytes-per-token ratio and the reply reserve are set from measurements during planning and recorded there.
