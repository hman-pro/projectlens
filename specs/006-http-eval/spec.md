# Feature Specification: HTTP Cross-Service Evaluation

**Feature Branch**: `006-http-eval`

**Created**: 2026-12-07

**Status**: Draft

**Input**: User description: "HTTP cross-service evaluation: an experimental `lens eval-http` command that measures how well three deciders (a method-and-route rule matcher, `qwen3-coder:30b`, and `autotrust-jev:9b`) answer 'which HTTP endpoint in this workspace does this client call reach, or none?', on hand-labelled cases from an indexed workspace, so the future cross-service HTTP resolver spec picks its decider (or 'no model') from evidence gathered on real code. (Full text: the feature request; summarized in the sections below.)"

## Context

The next large feature in `docs/tasks.md` is cross-service dependency edges: showing agents which
service calls which endpoint of another service in the same workspace, HTTP first. Matching a
client call to a route is easy when the URL is a literal in the call. It is hard when the URL is
built from a base address in configuration, passes through a wrapper function, could match two
lookalike routes, or depends on a configuration value that is missing.

A local model might settle the hard cases by choosing among the routes the code actually
registers. Nothing is known about how well models do this on code. One candidate, a decision
model, publishes only self-reported scores on its own data; the other, a general code model, has
never been measured here. Deciding by intuition would bake an unmeasured guess into the resolver.

This feature builds the measurement into ProjectLens itself rather than as a separate study: it
finds candidate callers and endpoints in an indexed workspace, asks each decider the same
question about each caller, and scores the answers against cases a person has labelled. The
deciders, the question material and the scoring are the parts the resolver will keep. The way
candidates are found here is deliberately simple; the resolver spec will replace it.

## Clarifications

### Session 2026-12-07 (brainstorm, before specification)

- Q: Build the comparison into the codebase, run it as private scripts, or build the indexer
  extraction first? → A: Into the codebase as an experimental command. Private scripts leave
  nothing behind for the resolver; indexer extraction is the resolver itself and needs its own
  spec.
- Q: A call inside a wrapper (`get_json(path)` calling the HTTP client with `base + path`) has its
  real path at the wrapper's call sites. How is it evaluated? → A: One hop up: each call site of
  the wrapper is a caller, and the decider sees both the call site and the wrapper. Longer chains
  and wrappers in another repository are expected misses.
- Q: Who labels the real-workspace cases? → A: After this feature merges, Claude drafts the
  labels by reading the code and the maintainer verifies every case. The decision run is not part
  of this feature.
- Q: Which configuration files may be read? → A: Only files tracked by version control in a member
  repository. Untracked local overrides commonly hold real credentials.
- Q: What does a bare run send to a model? → A: Nothing. Without naming model deciders, only the
  rule matcher runs.
- Q: Is the decision model required for merge? → A: No. If it cannot be obtained or does not
  answer, the feature ships with the other two deciders and reports it unavailable.

### Session 2026-12-07 (clarify, answered by Claude under the maintainer's standing rule)

- Q: Are deciders asked about every caller found, or only about the callers in the cases file? →
  A: Only the callers in the cases file. Unlabelled callers cannot be scored, and on a real
  workspace asking models about thousands of them would take hours for nothing.
- Q: How long may one model decision take before it counts as an error? → A: 120 seconds by
  default, overridable per run. A 30B model on a shared GPU can take tens of seconds on a long
  prompt; two minutes separates slow from stuck.
- Q: What exit status does a run give? → A: Non-zero when the run cannot start or cannot finish
  (no index, database unreachable, invalid cases file, refused output path); zero once a report is
  produced, even when some decisions were errors or a decider was unavailable. Decider errors are
  results, not failures of the run.
- Q: On a large workspace, how does the maintainer get a fair 50–100 cases out of thousands of
  callers? → A: The candidates file can be limited to a sample of N callers drawn at random with a
  fixed, recorded seed and spread across repositories, so the labelled set is not hand-picked
  toward easy cases and can be reproduced.
- Q: Is each decider asked once per case, or several times to measure how much its answer varies?
  → A: Once, with deterministic settings where the decider supports them. Variance is a later
  question if the first results are close.

## User Scenarios & Testing *(mandatory)*

### User Story 1 - Score the rule matcher on labelled cases (Priority: P1)

The maintainer has a workspace indexed and a file of labelled cases (each case: one client call
and the endpoint it really reaches, or "none"). They run the evaluation with no model and get a
table: how many cases the rule matcher got right, linked wrongly, missed, or linked when nothing
should be linked, broken down by the kind of case (literal URL, base address from configuration,
wrapper, lookalike routes, missing configuration, external host). Nothing leaves the machine.

**Why this priority**: The rule matcher is the baseline every model must beat, and the whole
pipeline (finding candidates, asking, scoring) is exercised by it. Without it there is nothing to
compare against.

**Independent Test**: Index the bundled synthetic workspace, run the evaluation on its labelled
cases without naming a model, and compare the table with the expected outcome of each case.

**Acceptance Scenarios**:

1. **Given** the bundled fixture is indexed, **When** the maintainer runs the evaluation with its
   cases file and no model named, **Then** the literal-URL, configuration-base, one-hop wrapper
   and top-level-route cases are counted correct, the external-host case is counted a correct
   "none", and the wrapper-chain and route-prefix cases are counted missed.
2. **Given** the same run, **When** output is requested as JSON, **Then** it carries the same
   counts, per-tag breakdown and run totals as the text table.
3. **Given** a labelled case names a caller or endpoint that is no longer found (code moved since
   labelling), **When** the evaluation runs, **Then** the case is reported stale and counted in no
   decider's results.

---

### User Story 2 - Score model deciders on the same cases (Priority: P1)

The maintainer names one or both model deciders. Each one receives, for every labelled caller, the same
material: the call site, the wrapper when there is one, the caller repository's URL-like
configuration values, and a short list of candidate endpoints plus "none". Each answers with one
choice; a decider that gives probabilities or cites source lines has those scored too. The table
gains a row per model, with calibration (do answers given at high confidence hold up?), whether
cited lines are real, errors, and time per decision.

**Why this priority**: This is the evidence the resolver decision needs. It shares the P1 rank
with Story 1 because a comparison needs both sides.

**Independent Test**: Against a stand-in model service that replays recorded answers, run the
evaluation naming both models and check every count, the calibration buckets and the error
handling. Separately, an opt-in live run against a real model service on the fixture produces a
complete table.

**Acceptance Scenarios**:

1. **Given** a model answers with a candidate from the list, **When** scored, **Then** it counts
   as correct or wrong link by the label, and its stated probability lands in a calibration bucket.
2. **Given** a model answers with something not on the list, malformed output, or nothing within
   the time limit, **When** scored, **Then** it counts as an error, never as "none".
3. **Given** the decision model's service is not available, **When** the evaluation runs naming it,
   **Then** it is reported unavailable once and the other deciders' results are complete.
4. **Given** the candidate list for a caller does not contain the labelled endpoint, **When**
   scored, **Then** the miss is reported as a candidate-list miss, separately from the deciders.

---

### User Story 3 - Label cases by choosing, not typing (Priority: P2)

To label a new workspace, the maintainer asks for a candidates file. It lists every caller found,
each followed by its candidate endpoints as readable lines (method, route, file, handler), with an
empty answer field. Labelling a case is choosing one listed endpoint or "none". The filled-in file
is the cases file Stories 1 and 2 read.

**Why this priority**: Labelling 50–100 real cases is the slowest human step of the decision.
The evaluation works without it (cases can be written by hand), so it ranks below the scoring.

**Independent Test**: Write the candidates file for the fixture, fill in the answers from the
fixture's known truth, and confirm the evaluation reads it and reports no stale cases.

**Acceptance Scenarios**:

1. **Given** an indexed workspace, **When** the candidates file is written, **Then** it lists every
   caller the evaluation would score, each with its candidate endpoints and an empty answer.
2. **Given** a candidates file with an answer left empty, **When** used as a cases file, **Then**
   the evaluation refuses it and names the caller that has no answer.
3. **Given** a sample size of 50 and a workspace with hundreds of callers, **When** the candidates
   file is written twice with the recorded seed, **Then** both files list the same 50 callers,
   drawn from every repository that has callers.

---

### User Story 4 - Private code and secrets stay where they belong (Priority: P1)

The maintainer will run this on a private workspace and possibly point models at a borrowed GPU
host. They need to know exactly what leaves the machine: source goes only to the model service
they configured, only when they name a model decider, and never carries credentials from
configuration or URLs. Files the evaluation writes hold private paths and URLs, so they never land
inside the repositories being evaluated.

**Why this priority**: This feature crosses the project's privacy boundary; a leak is not
recoverable once sent.

**Independent Test**: On the fixture, which contains a secret-looking configuration value and a URL
with credentials and a token in its query, run all deciders against a stand-in model service and
confirm neither the output nor anything the service received contains them.

**Acceptance Scenarios**:

1. **Given** a run that names no model, **When** it completes, **Then** no network request was made
   to any model service.
2. **Given** configuration with a secret-looking key and a URL containing user credentials and a
   query token, **When** any decider runs, **Then** neither the secret value, the credentials nor
   the query appear in any output or in anything sent to a model; the run reports how many values
   were dropped or stripped.
3. **Given** an untracked configuration file in a member repository, **When** the evaluation runs,
   **Then** it is not read.
4. **Given** an output or cases path inside a member repository, **When** the evaluation is asked to
   write there, **Then** it refuses with an error naming the repository.

---

### Edge Cases

- A route registration or client call split across several lines is still found.
- A URL built by interpolation or concatenation has its variable parts treated as route
  parameters before matching (`/orders/{id}` matches `/orders/` + a variable).
- Two lookalike routes (`/orders/{id}` and `/orders/{id}/items`): the matcher must not pick the
  shorter one for a call to the longer one.
- A route registered in top-level code (outside any function or class) is found and attributed to
  its file.
- A wrapper with no callers in the index is scored as a single caller at the wrapper's own call.
- A file whose content in the checkout differs from what was indexed is skipped and counted, so
  line positions never drift from the index.
- A file listed in the index but missing from the checkout is skipped and counted, not fatal.
- A workspace member with no HTTP code contributes no candidates and causes no error.
- A caller with more than the list limit of possible endpoints: the list keeps the most likely
  ones, and a miss caused by the cut is reported as a candidate-list miss.
- A model service that is slow: each decision has a time limit; exceeding it is an error for that
  case only.

## Requirements *(mandatory)*

### Functional Requirements

**Finding candidates**

- **FR-001**: The evaluation MUST find endpoint candidates (route registrations, with method when
  stated and route template) in Go, C# and Python members of an indexed workspace, including
  routes registered in top-level code and route attributes combined with a class-level route.
- **FR-002**: The evaluation MUST find caller candidates (HTTP client calls, with method when
  known and the URL expression as written) in the same languages.
- **FR-003**: Which files are considered MUST come from the index (test and generated files
  excluded); their text MUST be read from each member's checkout, read-only. A file whose content
  differs from what was indexed, or which is missing, MUST be skipped and counted in the run
  totals.
- **FR-004**: When a client call's URL comes from a parameter of its enclosing function, each
  call site of that function within the same repository (from the index's call relationships,
  whatever their trust label) MUST become a caller, with the argument passed for that parameter;
  the original call MUST stay a single caller when the function has no known call sites.
- **FR-005**: Route templates and resolved call paths MUST be compared in a normalised form in
  which every route-parameter syntax of the three languages is equivalent and scheme, host, query
  string and trailing slash are ignored.
- **FR-006**: Each candidate MUST have a stable identifier made of repository, file and line, used
  in labels, candidates files and output.

**Configuration values**

- **FR-007**: The evaluation MUST read URL-like configuration values from configuration files
  tracked by version control in each member, and MUST NOT read untracked files or environment
  files. A value is URL-like when the last segment of its key path names a URL, URI, host,
  endpoint, address, server or base, whole or as a suffix (`base_url`, `OrdersUrl`, `api_base`,
  `ApiBase`); a key merely containing one of these words elsewhere (`database`) is not.
- **FR-008**: Configuration keys that look like secrets (secret, password, token, key,
  credential) MUST be dropped before any use.
- **FR-009**: Every URL MUST be stripped of user credentials and query string, and token-like
  strings in excerpts (private keys, bearer and JWT-shaped tokens, long random literals) MUST be
  masked, before anything reaches a model or any output; the run MUST report how many values were
  dropped, stripped and masked.

**Asking the deciders**

- **FR-010**: For each caller named in the cases file, the evaluation MUST build a list of at most 20 endpoint candidates
  from all members (including the caller's own), plus "none", ranked so that method agreement and
  shared literal route segments come first.
- **FR-011**: Three deciders MUST be available behind one common question and answer: a rule
  matcher (no model), `qwen3-coder:30b`, and `autotrust-jev:9b`. Model names MUST be overridable.
- **FR-012**: The rule matcher MUST link a caller only when exactly one candidate matches its
  method and resolved path; otherwise it MUST answer "none". It sends nothing over the network.
- **FR-013**: Both model deciders MUST receive the same material for a caller: the call-site
  excerpt, the wrapper excerpt when there is one, the caller repository's configuration values
  after FR-008 and FR-009, and the candidate list. A model only chooses among listed candidates
  or "none". (Amended by spec 007 FR-010.)
- **FR-014**: An answer that names something outside the list, is malformed, or misses the
  per-decision time limit (120 seconds by default, overridable per run) MUST be recorded as an
  error for that case, never as "none". Each decider is asked once per case, with deterministic
  settings where it supports them. After the run, each decider's errors MUST be summarised once on
  the error output, by reason and count, without prompt or reply text. (Amended by spec 007 FR-010.)
- **FR-015**: If a model decider's service does not answer (it lacks the needed route, or, before
  it has answered once, the model or any connection to it), the decider MUST be reported
  unavailable once, be asked nothing more, and the run MUST continue with the others. A timeout,
  a server error, or a model or connection lost after the service answered is an error for that
  case (FR-014), not unavailability, and the answers already given are kept.
- **FR-016**: A run MUST use only the rule matcher unless model deciders are named explicitly; a
  named model decider MUST send requests only to the configured model service endpoint (by
  default the same one used for embeddings), and MUST NOT follow a redirect elsewhere.

**Labels and scoring**

- **FR-017**: A cases file MUST hold, per case, a caller identifier, the expected endpoint
  identifier or "none", and free-form tags. A case with no expected answer MUST be rejected with
  the caller named.
- **FR-018**: The evaluation MUST write a candidates file listing every caller with its candidate
  list in readable form and an empty answer, which becomes a cases file once filled in. It MUST
  accept a sample size N: then it lists N callers drawn at random with a fixed seed, spread across
  repositories, and records the seed in the file so the sample can be reproduced.
- **FR-019**: For each decider the evaluation MUST report: correct links, wrong links, missed
  links, false links, correct "none", errors; precision (correct links over all links made) and
  recall (correct links over cases expecting a link); calibration in the bands 0.5–0.7, 0.7–0.9
  and 0.9–1.0 when the decider gives probabilities, marking self-reported confidence as such;
  the share of cited source ranges that fall inside the caller or the chosen endpoint; median and
  95th-percentile time per decision; and, per tag, the outcome counts.
- **FR-020**: The evaluation MUST report run totals: cases, stale cases (excluded from every
  decider), candidate-list recall (labelled endpoint present in the list), files skipped, and
  configuration values dropped or stripped.
- **FR-021**: Results MUST be available as a text table and as JSON with the same content. The
  JSON keys are an agent-facing output and change only as allowed for `lens --json` output.
- **FR-021a**: A run MUST exit non-zero when it cannot start or finish (no index, database
  unreachable, invalid cases file, refused output path, interrupted) and zero once a report is
  produced, even when decisions were errors or a decider was unavailable. An interrupted run
  prints no report.

**Boundaries**

- **FR-022**: The evaluation MUST NOT write to ProjectLens storage or to any member repository; it
  MUST refuse output and cases paths inside a member repository.
- **FR-023**: The command MUST be hidden from the general help as experimental and documented in
  the operations guide, including that its files hold private paths and URLs.
- **FR-024**: A synthetic multi-language fixture workspace with labelled cases MUST ship with the
  feature, covering: a literal URL, a one-hop wrapper, a two-level wrapper chain, a base address
  from configuration, a missing configuration value, lookalike routes, a top-level route
  registration, an external host, a route under a prefix, a secret-looking configuration value,
  and a URL with credentials and a query token.

### Key Entities

- **Endpoint candidate**: a route registration — repository, file, line, method (or any), route
  template and its normalised form, handler (or top-level).
- **Caller candidate**: an HTTP client call or a wrapper call site — repository, file, line,
  method (or unknown), URL expression, enclosing function, excerpt; for a wrapper call site, the
  wrapper's location, parameter and excerpt.
- **Configuration value**: repository, file, line, key path, value (after dropping and stripping).
- **Case**: caller identifier, expected endpoint identifier or "none", tags.
- **Answer**: decider, choice, probabilities (optional), cited source ranges (optional), time,
  error.
- **Report**: run totals and, per decider, outcome counts, precision, recall, calibration,
  evidence validity, timing, and per-tag counts.

## Success Criteria *(mandatory)*

### Measurable Outcomes

- **SC-001**: On the bundled fixture, a run without models reports 0 stale cases and every
  fixture case lands in its expected outcome (correct link, correct none, or expected miss).
- **SC-002**: On the bundled fixture, the secret value, the URL credentials and the query token
  appear 0 times in any output and 0 times in anything a stand-in model service receives.
- **SC-003**: A run without models makes 0 requests to any model service.
- **SC-004**: Both model deciders are scored end to end against recorded or stand-in answers in
  the automated tests, and a live run on the fixture completes for every available decider when
  explicitly enabled.
- **SC-005**: The maintainer can label a 50-case workspace from the candidates file without
  typing a single identifier.
- **SC-006**: Builds of the binaries that must stay free of native code are unaffected.

## Assumptions

- The workspace is indexed before evaluation; the evaluation never triggers indexing.
- Call relationships in the index record the first call site's line; when absent, the call site
  is found by searching the calling function's text.
- The decision model is served by the same local model service as embeddings, through its
  dedicated decision interface; if that interface or the model is missing, the feature still
  ships (see Clarifications).
- Source sent to a named model decider travels the same path as embeddings already do; no new
  destination is introduced.
- Pre-v1, the JSON output may change, with the operations guide updated in the same change.

### Out of Scope

- Storing suggested links, new edge trust labels, or any agent query tool.
- gRPC, message queues, generated clients.
- Route prefixes composed across files, wrappers more than one hop away, and wrappers in another
  repository of the workspace (scored as expected misses).
- The decision run itself: labelling a private workspace and running the models happens after
  merge, outside the repository, with results reported privately.
