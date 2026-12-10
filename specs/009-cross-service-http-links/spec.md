# Feature Specification: Cross-Service HTTP Links

**Feature Branch**: `009-cross-service-http-links`

**Created**: 2026-12-10

**Status**: Draft

**Input**: User description: "Cross-service HTTP links: during indexing, ProjectLens links each HTTP
client call in a workspace to the HTTP endpoint (route) it reaches in any member of the same
workspace, in Go, C# and Python, and serves those links to coding agents over MCP, so an agent can
judge what a change to an endpoint or a service affects and can describe how the workspace's
services depend on each other."

## Context

Specs 006–008 built `lens eval-http`, which measures how well an HTTP client call can be linked to
the route it reaches, and chose `nimble:9b` as the model decider. Nothing is stored and no agent
can ask about it yet. This feature turns that pipeline into indexed, queryable links.

Agents use the links for impact and dependency analysis. There, a missing link is worse than a
wrong one: a missing link lets an agent say "nothing else calls this endpoint" and a change breaks
another service; a wrong link costs one wasted look. So every client call the indexer finds is
shown somewhere, at the trust level its evidence supports, and nothing is hidden for being
uncertain.

The feature also changes the project's privacy rule. Until now, code was sent to a model only by
the opt-in evaluation command; here, a model step runs during every index by default.

## Clarifications

### Session 2026-12-10 (brainstorm with the maintainer, before specification)

- Q: What do agents use the links for? → A: Understanding dependencies between services and how a
  change to one affects the others. Consequence: a missing link is worse than a wrong one, so
  uncertain links are shown with a label, not dropped.
- Q: Does the model step run by default? → A: Yes. The maintainer's own setup points it at a GPU
  host they control; the shipped configuration keeps the local model service default (public
  repository).
- Q: What may receive code? → A: The privacy rule changes: code may go to an open-weight model on
  any endpoint the operator configures (local or a host they control), or to a coding agent the
  operator already uses on that code. Secrets are stripped first; nothing else receives code. This
  replaces "local-only by default" in the constitution, `AGENTS.md` and the privacy design, in this
  feature. It permits a coding-agent decider; this feature builds none.
- Q: Where do facts and links live? → A: Each member stores its own endpoints and outbound HTTP
  calls at index time; a workspace link step stores the links at workspace level. Rejected: one
  workspace pass over current checkouts (files changed since indexing would drop out silently) and
  joining at question time as spec 004 does (a model decision takes about 0.8 s, too slow per
  question).
- Q: What precision does "model-linked" promise? → A: At least 90%, measured. If no cutoff reaches
  it, the label stays empty and model choices are labelled "possible". Rejected: lowering the bar
  to the measured ~80%.
- Q: The redactor's known residual shapes (`docs/tasks.md`, "Excerpt redaction residuals") would now
  reach the model endpoint on every index. Fix them here? → A: No. Accepted as a known gap; the
  endpoint is one the operator controls. The residuals row stays.
- Q: Calls to hosts outside the workspace? → A: Recorded as external with the host, linked to no
  endpoint.
- Q: When does the link step run? → A: After the commands that change code facts, and as its own
  `lens` command with `--json`. Agents drive ProjectLens through the CLI and read context through
  MCP.
- Q: How do agents read links? → A: A new MCP tool for an endpoint's callers, a service's
  dependencies and the service map, plus links in `get_symbol_context`.
- Q: Model unreachable during indexing? → A: Indexing succeeds, unsettled calls stay unresolved,
  and the run reports it. Nothing is guessed.
- Q: Storage freedom? → A: Pre-v1: storage may be restructured; a change that requires a full
  re-index is acceptable.

### Session 2026-12-10 (cold review of the input, settled by Claude under the maintainer's standing rule)

- Q: When is a call "external"? → A: Only when its URL resolves to an absolute host that no
  member's configuration names. A base URL that cannot be resolved is unresolved, never external.
- Q: Where does a model answer of "none" go? → A: The call stays unresolved with its candidates;
  the "none" is recorded as evidence. A call with no candidates is unresolved with an empty list.
- Q: What evidence does a model link carry? → A: The chosen decider cites no lines, so the
  evidence is the source material sent to it (call site, wrapper, configuration values) plus the
  model's name, digest and score.
- Q: Is the cutoff tied to the model? → A: Yes, to the model name and digest it was measured on.
  Any other model's choices are labelled "possible".
- Q: Test files? → A: Out of scope, as the indexer skips them today.

### Session 2026-12-10 (`/speckit-clarify`, answered by Claude under the maintainer's standing rule)

- Q: What stops a hung or very slow model service from stretching an index run by hours (120 s per
  decision times thousands of calls)? → A: Each decision has the evaluation's 120 s limit; after 3
  consecutive decisions fail by timeout or connection error, the model is treated as unavailable
  for the rest of the run (FR-016 applies), and the run says so.
- Q: How many unresolved callers does one endpoint's answer list? → A: At most 50, in rank order,
  with the total count and a way to ask for the rest by member.
- Q: How does an agent name an endpoint by method and route: template or concrete path? → A:
  Either; the given route is normalised and matched the way calls are matched, so `/orders/42` and
  `/orders/{id}` both find the `/orders/{id}` route.
- Q: Can an agent see whether links are current without running the link step? → A: Yes:
  `index_status` and `lens status` report the last link run (when, outcome counts, model
  availability, and each member's fact commit).
- Q: What happens to a member indexed before this feature, which has no stored HTTP facts? → A: It
  contributes nothing; every answer and the link run summary name it as "no HTTP facts, re-index",
  so an agent never reads its silence as "no callers".

## User Scenarios & Testing *(mandatory)*

### User Story 1 - Who calls this endpoint (Priority: P1)

An agent is about to change an endpoint in one service. It asks ProjectLens who calls that
endpoint, naming the handler symbol or the method and route in a member. It gets every caller in
the workspace, in any member including the endpoint's own, each with its trust label (matched,
model-linked, possible) and evidence, plus the unresolved callers whose candidates include this
endpoint. It can tell the maintainer which services a change would affect and how sure that is.

**Why this priority**: Impact analysis is the reason for the feature, and it is the question where
a missing link does the most harm.

**Independent Test**: Index the bundled multi-member HTTP fixture with a stand-in model service,
ask for the callers of a fixture endpoint, and compare the answer with the fixture's known callers
and labels.

**Acceptance Scenarios**:

1. **Given** a caller in member A whose literal URL path and method match one route in member B,
   **When** an agent asks who calls that route, **Then** the caller is listed as matched, with its
   member, symbol, file and line.
2. **Given** a caller the rules cannot settle and the model picks this endpoint at or above the
   model's measured cutoff, **When** asked, **Then** the caller is listed as model-linked with the
   score, the model name and digest, and the source lines that were sent to the model.
3. **Given** the model picks this endpoint below the cutoff, or the configured model has no
   measured cutoff, **When** asked, **Then** the caller is listed as possible, with the same
   evidence.
4. **Given** a caller left unresolved whose candidates include this endpoint, **When** asked,
   **Then** it appears in a separate unresolved part of the answer, ordered by this endpoint's rank
   among its candidates, capped, with the total count.
5. **Given** the endpoint is named by method and route and two routes in the member match,
   **When** asked, **Then** the answer reports the ambiguity and lists both, rather than picking
   one.
6. **Given** a route handler's symbol, **When** an agent asks for its symbol context, **Then** the
   context lists the handler's callers by trust label, and a calling function's context lists the
   endpoints and external hosts it reaches.

---

### User Story 2 - Links are built and kept current by indexing (Priority: P1)

The maintainer indexes the workspace as usual. Each member's run records that member's endpoints
and outbound HTTP calls; then a workspace link step builds the links, applying rules first and
asking the model only about what the rules cannot settle. Re-indexing one member re-asks only the
decisions whose inputs changed. If the model service is down, indexing still finishes and says so.

**Why this priority**: Without links in storage, Story 1 has nothing to answer from.

**Independent Test**: Index the fixture twice with a stand-in model service that counts requests;
the second run, with one member changed in a way that touches no endpoint, sends no decisions for
other members' calls. Index again with the model service stopped; the run succeeds and reports it.

**Acceptance Scenarios**:

1. **Given** a workspace, **When** `bootstrap`, `reindex` or `index-all` finishes for the
   workspace or for one member, **Then** the link step runs for the workspace and the links reflect
   the members' current stored facts.
2. **Given** a call whose code, candidate list and model are unchanged since the last link step,
   **When** the link step runs, **Then** its previous decision is reused and nothing is sent.
3. **Given** a member changes one of its routes, **When** the link step runs, **Then** calls whose
   candidate lists include the old or new route are decided again.
4. **Given** the model service cannot be reached, **When** the link step runs, **Then** it
   completes, calls the rules did not settle are unresolved, and the run's output names the model
   as unavailable; the indexing command's exit status is the one it would have had without the
   link step.
5. **Given** a member whose index run failed, **When** the link step runs, **Then** that member's
   last stored facts are used, and answers that involve it state the commit those facts come from.
6. **Given** a member is removed from the workspace, **When** the link step runs, **Then** no link
   to or from that member remains.
7. **Given** two link steps are started for the same workspace at once, **When** they run, **Then**
   one waits or is refused, and agents reading links at any moment see either the previous link set
   or the new one, never a mix.

---

### User Story 3 - What a service depends on, and the service map (Priority: P2)

An agent asks what one member calls: the endpoints it reaches in other members and in itself, the
external hosts it calls, and its unresolved calls. It also asks the inverse (which members call
this one) and, for the whole workspace, a map of member-to-member dependency counts by trust
label.

**Why this priority**: Dependency questions build on the same links as Story 1; they are valuable
but not where a missed link hurts most.

**Independent Test**: On the fixture, ask for one member's dependencies, its dependents and the
workspace map, and compare with the fixture's known calls.

**Acceptance Scenarios**:

1. **Given** member A calls routes in B and C and an external host, **When** an agent asks what A
   calls, **Then** the answer lists the B and C endpoints by trust label, the external host, and A's
   unresolved calls with their candidates.
2. **Given** the same workspace, **When** an agent asks which members call B, **Then** A is listed
   with its count of calls by trust label.
3. **Given** the same workspace, **When** an agent asks for the service map, **Then** each pair of
   members with at least one link appears once with counts by trust label, a member's calls to
   itself are shown separately from calls to other members, and external hosts appear as their own
   entries.

---

### User Story 4 - Code goes only where the operator allows, without secrets (Priority: P1)

The operator configures the model endpoint (the local model service by default, or a host they
control). During indexing, call-site source goes only to that endpoint, only for calls the rules
did not settle, with secret-looking values removed. The run says how many decisions were sent and
how many values were stripped.

**Why this priority**: This feature sends code during every index by default; a leak cannot be
undone.

**Independent Test**: Index the fixture, which holds a secret-looking configuration value and a URL
with credentials and a query token, against a stand-in model service; check that none of them
appears in anything the service received or in any output, and that the counts are reported.

**Acceptance Scenarios**:

1. **Given** a configured model endpoint, **When** the link step asks the model, **Then** requests go
   only to that endpoint, and only for calls the rules did not settle.
2. **Given** configuration with a secret-looking key and a URL with user credentials and a query
   token, **When** the link step runs, **Then** none of them appears in anything sent or stored, and
   the run reports how many values were dropped, stripped and masked.
3. **Given** an untracked configuration file in a member, **When** the member is indexed, **Then**
   it is not read.
4. **Given** the model step is turned off in configuration, **When** the workspace is indexed,
   **Then** nothing is sent to any model and every call the rules did not settle is unresolved.

---

### User Story 5 - Run the link step on its own (Priority: P2)

An agent or the maintainer runs the link step directly through `lens`, for example after changing
the model endpoint, and reads a JSON summary: counts by trust label, decisions sent and reused,
model name and digest and whether it was available, values stripped, and time taken.

**Why this priority**: Agents drive ProjectLens through the CLI; indexing already runs the step, so
this is a convenience and a diagnostic.

**Independent Test**: Run the command with `--json` on the indexed fixture and check the keys and
the exit status, with the model service up and down.

**Acceptance Scenarios**:

1. **Given** an indexed workspace, **When** the link step command runs with `--json`, **Then** it
   prints the summary keys and exits 0, also when the model was unavailable.
2. **Given** a workspace that is not indexed or a database that cannot be reached, **When** the
   command runs, **Then** it exits non-zero with the reason.

---

### Edge Cases

- A call whose URL passes through more than one wrapper, or through a wrapper defined in another
  member, is unresolved (the existing evaluation's limit).
- A call whose shortlist is empty is unresolved with an empty candidate list and still appears in
  the calling member's dependencies.
- A client call written inside a comment is not extracted.
- A call to a URL whose host is named in no member's configuration but whose path matches a
  workspace route is external, not linked.
- A route registered under two methods, or a method-less route, is one endpoint that matches each
  of its methods.
- An endpoint whose route is unchanged keeps its identity across a re-index, even when its file
  moves lines, so links and cached decisions survive unrelated edits.
- A full re-index of a member (new internal row ids) leaves links intact, because links refer to
  symbols and endpoints by stable identity.
- The model returns something not on the list, malformed output, or nothing in time: the call is
  unresolved and the error is counted in the run summary, never treated as "none" evidence.
- A member indexed before this feature has no HTTP facts; it is named as such, never read as
  having no callers.
- The model service hangs: after 3 consecutive timeouts the rest of the run treats it as
  unavailable, so the run does not take hours.
- A workspace with one member still gets links (a service calling its own routes).
- A call reaching an endpoint in a member indexed in another language (a Python client calling a C#
  route) is linked like any other.

## Requirements *(mandatory)*

### Functional Requirements

**Facts per member**

- **FR-001**: Each member's index run MUST record the member's HTTP endpoints (method, route
  template, handler symbol, file, line) and outbound HTTP client calls (method, URL expression,
  calling symbol, file, line, wrapper when there is one) in Go, C# and Python, with the extraction
  rules of the existing evaluation (path constants, router prefixes within and across files, one
  wrapper hop, URL-like values from tracked configuration files).
- **FR-002**: Facts MUST come only from files the index covers (test and generated files excluded)
  and from configuration files tracked by version control, read from the member's working tree.
  Untracked and environment files MUST NOT be read.
- **FR-003**: Client calls inside comments MUST NOT be extracted.
- **FR-004**: An endpoint MUST have an identity that stays the same across re-indexes while its
  member, method, normalised route and handler are unchanged.

**Linking**

- **FR-005**: A workspace link step MUST build, for each call, a list of candidate endpoints from
  every member (including the caller's own), ranked as the existing evaluation ranks them, and
  assign exactly one outcome: matched, model-linked, possible, unresolved, or external.
- **FR-006**: A call MUST be matched only when the rules settle it to exactly one candidate (method
  and resolved path agree). An endpoint in test-double code (a path segment with a token such as
  fake, mock, stub, test or fixture) MUST NOT settle a call by rules; it stays a candidate.
- **FR-007**: A call MUST be external only when its URL resolves to an absolute host that no
  member's configuration names; a base that cannot be resolved MUST NOT make a call external.
- **FR-008**: Calls that are neither matched nor external MUST be sent to the configured model
  decider, which chooses one listed candidate or "none" with a score. The choice MUST be labelled
  model-linked when the score is at or above the cutoff recorded for that model name and digest,
  possible below it or when no cutoff is recorded for that model, and unresolved when the answer is
  "none" or an error.
- **FR-009**: The cutoff for the default model MUST be the lowest score at which measured precision
  on labelled cases is at least 0.90 (point estimate); if no score reaches it, no cutoff is
  recorded. The value, the cases it was measured on, and the method MUST be documented.
- **FR-010**: Every model outcome MUST record the model name, model digest, score, and the source
  material sent (call site, wrapper, configuration values, as redacted); a "none" or an error MUST
  be recorded on the unresolved call.
- **FR-011**: A decision MUST be reused without asking the model while the call's sent material,
  its candidate list, the model digest and the extraction and redaction rules are unchanged.
- **FR-012**: Links, unresolved calls and their candidates MUST refer to symbols and endpoints by
  stable identity, never by internal row ids.
- **FR-013**: The link step MUST run after `bootstrap`, `reindex` and `index-all` (workspace-wide or
  for one member) and MUST NOT run after commands that do not change code facts.
- **FR-014**: Only one link step MUST run per workspace at a time, and replacing the link set MUST be
  atomic for readers.
- **FR-015**: A member whose latest index run failed MUST contribute its last stored facts, with
  their commit; a member removed from the workspace MUST contribute nothing.
- **FR-016**: When the model cannot be reached, the link step MUST complete with the rules' outcomes,
  leave the rest unresolved, and report the model as unavailable; it MUST NOT change the indexing
  command's exit status. Each decision has a 120-second limit; after 3 consecutive decisions fail
  by timeout or connection error, the model MUST be treated as unavailable for the rest of the run.
- **FR-016a**: A member with no stored HTTP facts (indexed before this feature) MUST contribute
  nothing and MUST be named in the link run summary and in every answer that covers it as having
  no HTTP facts, with the hint to re-index it.

**Trust in storage**

- **FR-017**: Every link MUST carry a provenance (rule or model) and a confidence class, as every
  edge does, mapped as: matched and model-linked → inferred; possible → ambiguous. The mapping MUST
  be documented with the other edge-trust rules.

**What agents get**

- **FR-018**: A new MCP tool MUST answer: the callers of an endpoint (named by handler symbol, or by
  member, method and route), the dependencies of a member, the dependents of a member, and the
  workspace service map, each with trust labels, evidence, and the commit of each member's facts.
- **FR-019**: An endpoint's callers MUST include the unresolved calls whose candidates contain it,
  in a separate part of the answer, ordered by the endpoint's rank among each call's candidates,
  at most 50, with the total and a way to ask for the rest by member.
- **FR-020**: An endpoint named by method and route that matches more than one route MUST be
  answered as ambiguous with the candidates listed, never by picking one. The route may be given
  as a template or a concrete path; it is normalised and matched as calls are matched.
- **FR-021**: `get_symbol_context` MUST show a route handler's callers by trust label and a calling
  function's reached endpoints and external hosts.
- **FR-022**: A `lens` command MUST run the link step alone and, with `--json`, print counts by
  outcome, decisions sent and reused, model name, digest and availability, values dropped, stripped
  and masked, and duration; it MUST exit 0 when a summary is produced (also with the model
  unavailable) and non-zero when it cannot start or finish.
- **FR-022a**: `index_status` and `lens status` MUST report the last link run: when it ran, counts by
  outcome, model availability, and each member's fact commit.

**Privacy and configuration**

- **FR-023**: Source MUST be sent only to the configured model endpoint, only for calls neither
  matched nor external, and only after the existing redaction (secret-looking configuration keys
  dropped; URL credentials and query strings stripped; token-like strings masked).
- **FR-024**: The model step MUST be on by default, and configurable: endpoint and model separately
  from the embeddings settings, with an environment override of its own, and an off switch.
- **FR-025**: The constitution, `AGENTS.md`, and the privacy design MUST state the new rule: code may
  go to an open-weight model on an endpoint the operator configures, or to a coding agent the
  operator already uses on that code; secrets are stripped first; nothing else receives code.

**Contracts and docs**

- **FR-026**: The new MCP tool, the `get_symbol_context` change, the `index_status` and
  `lens status` additions, and the new `lens` command are
  agent-facing contracts: `docs/operations.md` and the use-projectlens skill MUST be updated, and a
  test MUST pin each new payload's key set.
- **FR-027**: `lens eval-http` MUST keep working and MUST use the same extraction, candidate ranking,
  rules, redaction and decider code as the link step.
- **FR-028**: Binaries that must stay free of native code MUST stay so.

### Key Entities

- **Endpoint**: a route a member serves: member, method(s), route template, normalised route,
  handler symbol, location, stable identity, commit of the facts.
- **Outbound call**: an HTTP client call in a member: member, calling symbol, location, method, URL
  expression, wrapper (when the URL comes through one), the redacted material a model would see.
- **Link**: one call's outcome when it reaches an endpoint: caller, endpoint, trust label,
  provenance, confidence class, score, evidence, model name and digest, decided at.
- **Unresolved call**: a call with no link: its candidate endpoints in rank order, and the model's
  "none" or error when there was one.
- **External call**: a call to a host outside the workspace: caller and host.
- **Decision record**: a cached model answer, keyed by the sent material, the candidate list, the
  model digest and the rules version.
- **Link run**: one link step: when, which members' facts at which commits, counts by outcome,
  decisions sent and reused, model availability, redaction counts.

## Success Criteria *(mandatory)*

### Measurable Outcomes

- **SC-001**: On the bundled multi-member fixture, every expected link, unresolved call and external
  call appears with its expected trust label.
- **SC-002**: Precision of each label is measured and reported separately (point estimate, 95%
  interval and n) on the held-out half of the maintainer's private multi-repository labelled set and
  on the public `bench/eval-http-oss` set; the private half's numbers go to the maintainer, not the
public repository or PR. Model-linked reaches at least 0.90 (point estimate) on the
  held-out half, or the label is empty by FR-009. Matched is reported, not gated. The report states
  that cross-service quality rests on the private set, since the public set has one cross-member
  case.
- **SC-003**: For "who calls this endpoint", 100% of the labelled caller–endpoint pairs that
  `lens eval-http` places on the caller's candidate list at the same commit appear at some trust
  level.
- **SC-004**: Re-indexing one member whose endpoints did not change sends 0 model decisions for
  other members' calls.
- **SC-005**: With the model service stopped, a workspace index exits 0 and its JSON output names the
  model as unavailable.
- **SC-006**: On the fixture, the secret value, URL credentials and query token appear 0 times in
  anything the stand-in model service receives and 0 times in stored links or any output.
- **SC-007**: An agent can answer "what breaks if I change this endpoint" with one tool call.

## Assumptions

- The default model is `nimble:9b`, served by the same kind of local model service as embeddings;
  the maintainer's own configuration points it at a GPU host they control.
- The labelled sets from the HTTP evaluation (public benchmark, private multi-repository round) are
  the measurement base; no new labelling is needed beyond splitting the private set into halves.
- Re-indexing all members after this feature's storage change is acceptable (pre-v1).
- The extraction limits recorded in `docs/tasks.md` ("HTTP extraction precision follow-ups") remain,
  except comment scanning, which this feature removes.

### Out of Scope

- gRPC, message queues, generated clients (later specs).
- Wrappers more than one hop away or in another member.
- Fixing the redactor's known residual shapes (accepted; tracked in `docs/tasks.md`).
- A coding-agent decider (the new privacy rule allows one; this feature builds none).
- Test-code callers.
