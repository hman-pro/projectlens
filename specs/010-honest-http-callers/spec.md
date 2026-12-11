# Feature Specification: Honest Callers for an HTTP Endpoint

**Feature Branch**: `010-honest-http-callers`

**Created**: 2026-12-10

**Status**: Draft

**Input**: User description: "Honest callers for an HTTP endpoint. Today `get_http_links mode=callers`
answers 'who calls this endpoint' with the calls linked to it plus the unresolved calls whose
stored 20-candidate shortlist contains it. A call whose shortlist does not contain the endpoint
never appears, and nothing in the answer says a caller may be missing, so an agent doing impact
analysis reads the list as complete and stops looking. This is a silent wrong answer in an
agent-facing contract." (Full text: the `docs/tasks.md` Active row and the spec input this
section summarises.)

## Context

Spec 009 links each HTTP client call in a workspace to the endpoint it reaches, and answers "who
calls this endpoint" from those links plus the unresolved calls whose candidate list holds the
endpoint. A call whose candidate list misses the endpoint is invisible from that endpoint.

Measured on `main` (`e2c5418`) with the public benchmark (`bench/eval-http-oss`, 90 labelled link
cases): the true endpoint is on the 20-candidate list for 0.76 of calls; a deeper list does not fix
it (0.87 at 100, 0.96 only when every endpoint is listed). 18 of the 22 misses, and almost all
misses on a private labelled set, are calls whose URL path is never resolved: the path is a local
built in the function, a parameter its callers pass, built inside a method of an API client, or
held in a field. Such calls are ranked by the few literal segments they have, often none, and then
in identifier order. The other 4 misses are endpoints the extractor never finds. Calls without a
resolved path are 72-99% of all calls in the public workspaces. A ranking key built from function
names and literal arguments raised the public benchmark to 0.92 but did not hold on a held-out
private set, so better ranking is not the fix.

This feature makes the answer honest: it lists the calls that cannot be ruled out, says how each
call's path was resolved, and shows how far each label can be trusted. Resolving more caller paths
is the next spec (`docs/tasks.md`, "Resolve more caller paths").

## Clarifications

### Session 2026-12-10

- Q: Split the honest answer and path resolution into two specs? → A: Yes. This spec is the honest
  answer; path resolution follows with its own recall bars and a fresh held-out set.
- Q: How is the "cannot be ruled out" set narrowed without guessing which member a call reaches?
  → A: An optional declared host map in the workspace config; nothing is inferred without it.
- Q: Are wrappers defined in another member followed? → A: No; a separate Planned row.
- Q: Does a call in another language than the endpoint count? → A: Yes; spec 009 links across
  languages, so such a call can reach the endpoint.
- Q: Is a call linked `possible` or `model_linked` to another endpoint listed? → A: Yes, when its
  path is not fully resolved: a model link on an unresolved path is exactly how a lookalike hides
  the true endpoint.
- Q: Which precision numbers may ship? → A: Only public-benchmark numbers; private numbers stay
  with the maintainer (`bench/eval-http-oss/CUTOFF.md`).
- Q: How is a call's path state decided? → A: `resolved` when the extractor joins the call's full
  path; `partial` when it does not but the path has at least one literal segment; `unresolved`
  otherwise.
- Q: Does the text form of the callers answer show the new part? → A: Yes: counts per member, the
  capped list, and a line saying the answer is not closed while the part is non-empty.
- Q: Do status and the link run summary report calls by path state? → A: Yes, per member counts of
  `resolved`, `partial` and `unresolved` calls, so an operator sees how much of a workspace is
  unresolved.
- Q: What is the smallest sample that may show a precision number? → A: 10 measured links. The
  public benchmark has 19 rule-matched links (precision 0.84, interval 0.62-0.94); a bar of 20
  would hide the most trusted label. The interval, always shown, carries the small-sample
  uncertainty. Adding labelled cases is the fallback if 10 proves too loose.

## User Scenarios & Testing *(mandatory)*

### User Story 1 - An endpoint's callers answer says what it cannot rule out (Priority: P1)

An agent is about to change an endpoint and asks who calls it. Besides the linked callers and the
shortlisted unresolved callers, it gets the calls in the workspace that cannot be ruled out: calls
whose path ProjectLens could not resolve, whose method fits, and nothing else excludes. It sees how
many there are per member, a capped list, and for each where its path comes from, so it knows the
answer is not closed and where to look.

**Why this priority**: This removes the silent wrong answer. Without it an agent treats a partial
list as complete, and a change breaks a caller nobody listed.

**Independent Test**: Index the bundled multi-member HTTP fixture, which has a caller whose path is
a parameter its callers pass and whose candidate list does not hold the target endpoint. Ask for
that endpoint's callers: the call is in the cannot-be-ruled-out part, with its member, symbol,
file, line and path source; a call whose literal path contradicts the route is not.

**Acceptance Scenarios**:

1. **Given** a call whose path is not resolved, whose method is compatible, and whose candidate
   list does not hold the endpoint, **When** an agent asks for the endpoint's callers, **Then** the
   call is in the cannot-be-ruled-out part.
2. **Given** a call whose path is not fully resolved and that the model linked as `possible` to
   another endpoint, **When** asked, **Then** it is still in this endpoint's cannot-be-ruled-out
   part, with its current link shown.
3. **Given** a call whose literal path segments contradict the endpoint's route (for example
   `/orders/...` against `/xcoms/{id}`), **When** asked, **Then** it is not listed.
4. **Given** a call whose fully resolved path matched another endpoint by rules, **When** asked,
   **Then** it is not listed.
5. **Given** a call with an incompatible method (a `POST` against a `GET`-only route), **When**
   asked, **Then** it is not listed.
6. **Given** more cannot-be-ruled-out calls than the cap, **When** asked, **Then** the answer gives
   the total and the count per member, lists up to the cap, and says how to ask for one member's
   calls in full.
7. **Given** a call in a different language from the endpoint, **When** asked, **Then** it is
   treated like any other call.

---

### User Story 2 - Each call says how its path was resolved and where it comes from (Priority: P1)

An agent reading any caller (linked, shortlisted, or cannot be ruled out) or a calling function's
HTTP calls in its symbol context sees whether the call's path is fully resolved, partly resolved
or not resolved, and for a path that is not fully resolved, what it comes from: a parameter of the
enclosing function (named), a local variable (named), a field (named), the return value of a call,
or unknown. It can follow the source in the code instead of trusting a rank.

**Why this priority**: The cannot-be-ruled-out list is only actionable if the agent can check each
call quickly; the path source tells it where to look.

**Independent Test**: In the fixture, a call whose path is parameter `url` of its function, one
whose path is a local `api`, one whose path is a field, and one with a literal path; each answer
shows the matching path state and source.

**Acceptance Scenarios**:

1. **Given** a call whose path is a literal or resolves fully from constants or config, **When**
   shown, **Then** its path state is fully resolved and no source is given.
2. **Given** a call whose path joins a literal segment with an unresolved name, **When** shown,
   **Then** its path state is partly resolved and its source names the unresolved part.
3. **Given** a call whose path is a parameter of the enclosing function, **When** shown, **Then**
   its source says parameter and gives the parameter's name.
4. **Given** a calling function's symbol context, **When** shown, **Then** each of its HTTP calls
   carries the same path state and source.

---

### User Story 3 - Linked callers show how far their label can be trusted (Priority: P2)

An agent reading a linked caller sees, beside its label and score, the precision that label has
been measured to have for the decider that made it (the rules, or the configured model and
digest): the value, the sample size, a 95% interval, and where it was measured; or "not measured"
when too few links were measured. It does not mistake a rule match's confidence 1.0 or a model's
self-reported score for a probability.

**Why this priority**: It refines how an agent weighs links; the silent miss (Story 1) matters
more.

**Independent Test**: With the shipped precision table, a `matched` caller shows the public
benchmark's measured precision, sample size and interval; a `possible` caller from a model and
digest with fewer than 10 measured links shows "not measured".

**Acceptance Scenarios**:

1. **Given** a caller matched by rules, **When** shown, **Then** it carries the rules' measured
   precision for `matched`, its sample size, its 95% interval and the measurement's source.
2. **Given** a caller linked by a model and digest that has no entry, or fewer than 10 measured
   links for that label, **When** shown, **Then** it says "not measured".
3. **Given** any linked caller, **When** shown, **Then** its existing numeric confidence is
   unchanged.

---

### User Story 4 - An operator declares which hosts belong to which member (Priority: P2)

An operator (or the coding agent on the operator's behalf) declares in the workspace config which
base URLs, hosts or config keys name which member. Calls whose resolved base names another member
are then ruled out for an endpoint, so the cannot-be-ruled-out part shrinks without any guess.
Without a declaration nothing changes and nothing is inferred.

**Why this priority**: The cannot-be-ruled-out part is large in a multi-member workspace; the
declaration is the only narrowing that does not guess. It is optional, so Story 1 works without it.

**Independent Test**: In the fixture, declare that the `services.orders.base_url` config key names member
`orders`; a call built from that key with an unresolved tail is in `orders` endpoints'
cannot-be-ruled-out part and in no other member's.

**Acceptance Scenarios**:

1. **Given** a declaration mapping a host or config key to a member, **When** a call's base resolves
   to that host or key, **Then** the call is ruled out for endpoints of every other member.
2. **Given** no declaration, **When** asked, **Then** the answer is as Story 1 gives it and says no
   host map is declared.
3. **Given** a declaration naming a member that is not in the workspace, **When** the workspace
   config is loaded, **Then** loading fails with an error naming the entry.
4. **Given** a declaration, **When** the link step runs, **Then** it uses the same map, and status
   and the link run summary say a map is declared and how many entries it has.

---

### Edge Cases

- A workspace with one member: the host map cannot narrow anything; every unresolved call with a
  compatible method stays listed.
- A call whose base resolves to an external host (outcome `external`): never listed for a workspace
  endpoint.
- A call whose path is fully resolved but whose candidates the link step left unresolved: it is a
  shortlisted or unlisted unresolved call as today, not a cannot-be-ruled-out call. A path counts as
  fully resolved only when it starts at `/` or names its host; a path relative to a base the code
  adds at run time is partly resolved, because its base prefix is unknown.
- A call with an unknown method (`?`): compatible with every method.
- A route whose template is all parameters (`/{path}`): no literal segment can contradict it, so
  every compatible unresolved call is listed.
- A member indexed before this feature (no path state stored): its calls are listed as not
  resolved with source unknown, and the answer names the member as "re-index for path sources".
- A member without HTTP facts: named as in spec 009; its silence is not read as "no callers".
- A declared key matching several members' config values: the entry names one member; a call
  whose base matches entries for two different members is not ruled out by either.

## Requirements *(mandatory)*

### Functional Requirements

**Cannot be ruled out**

- **FR-001**: An endpoint's callers answer MUST include a separate part listing every call in the
  workspace that cannot be ruled out for that endpoint: its path is not fully resolved; its method
  is compatible with the endpoint's methods (an unknown method is compatible); its literal path
  segments do not contradict the endpoint's route; its outcome is not `external`; and the declared
  host map does not place its base in another member.
- **FR-002**: A call MUST be listed under FR-001 whatever its current outcome (unresolved, or linked
  `possible`/`model_linked` to another endpoint), with that outcome and, for a link, its target
  shown. A call linked `possible` or `model_linked` to another endpoint that lists this endpoint
  among its candidates MUST also be listed, whatever its path state: the model's pick is uncertain
  and the endpoint was a real option. A call already linked to this endpoint, or `unresolved` with
  this endpoint among its candidates (the existing unresolved part), MUST appear only in its
  existing part, not twice.
- **FR-003**: Calls MUST count regardless of language.
- **FR-004**: "Contradict" MUST use the same segment matching the link step uses for a resolved
  path: a partly resolved path whose literal segments, in order, cannot fit the route's template is
  ruled out; anything else is not.
- **FR-005**: The part MUST give the total, the count per member, a list capped like spec 009's
  unresolved part (50), and a way to ask for one member's calls in full. The list MUST be ordered
  so that partly resolved calls with literal segments shared with the route come first, then by
  member, file and line.
- **FR-006**: The answer MUST say whether a host map is declared, and name members whose calls
  have no stored path state. The text form MUST show the counts per member, the capped list, and a
  line saying the answer is not closed while the part is non-empty.

**Path state and source**

- **FR-007**: Every HTTP call in a callers answer, a member's dependencies or dependents answer, and
  a symbol context's HTTP block MUST carry a path state: `resolved` (the extractor joins the call's
  full path), `partial` (it does not, but the path has at least one literal segment) or
  `unresolved` (neither).
- **FR-008**: A call whose path state is not `resolved` MUST carry a path source: `parameter`,
  `local`, `field`, `call_result` or `unknown`, with the name where there is one, as far as the
  extractor can tell from the call's enclosing function. The source is a hint for the agent and
  MUST NOT change which endpoint a call links to.
- **FR-009**: Path state and source MUST be computed when a member's HTTP facts are extracted and
  stored with the call, so they are derived from stored facts (constitution III).

**Measured precision**

- **FR-010**: Every linked caller MUST carry the measured precision of its label for its decider
  (the rules, or the model and digest), with sample size, 95% interval and source, or "not
  measured" when the table has no entry or the entry has fewer than 10 measured links. The 95%
  interval MUST always be shown with the value, since it carries how small the sample is.
- **FR-011**: The precision table MUST ship with the code beside the model cutoff table, be produced
  from the public benchmark's committed results, and hold only public numbers. The existing numeric
  `confidence`, `provenance` and `confidence_class` MUST NOT change.

**Declared host map**

- **FR-012**: The workspace config MUST accept an optional HTTP host map: entries naming a member
  and one or more base URLs, hosts or config keys. Loading MUST fail on an entry naming a member
  not in the workspace or an empty entry.
- **FR-013**: A call MUST be placed in a member by the map only when its resolved base (a host, or
  a config key the extractor already tracks) matches an entry exactly (hosts case-insensitive); a
  call matching entries of two members is placed in neither. Nothing MUST be inferred without a
  match.
- **FR-014**: The link step MUST use the same map: a call placed in a member MUST NOT be linked,
  shortlisted or ruled in for another member's endpoints.
- **FR-015**: Status and the link run summary MUST say whether a map is declared and how many
  entries it holds, and give per member the counts of `resolved`, `partial` and `unresolved` calls.

**Contracts and documentation**

- **FR-016**: The changes to `get_http_links`, `get_symbol_context`'s HTTP block, `index_status` and
  `lens` `--json` output are deliberate contract changes: `docs/operations.md` and
  `agent/skills/use-projectlens/SKILL.md` MUST change in the same PR, and a key-set test MUST pin
  the new payload shape. The skill MUST tell agents that the cannot-be-ruled-out part means the
  answer is not closed and how to use path sources.
- **FR-017**: The public benchmark's analysis MUST report, from committed results, shortlist
  recall at several depths, the miss causes, and the size of the cannot-be-ruled-out part per
  labelled endpoint (median and p90), so the numbers in this spec regenerate.
- **FR-018**: No new model call or egress: this feature sends nothing anywhere.

### Key Entities

- **Path state**: per stored HTTP call, `resolved`, `partial` or `unresolved`.
- **Path source**: per call whose path is not resolved, the kind of expression the path comes
  from and its name.
- **Cannot-be-ruled-out call**: a call listed for an endpoint under FR-001, with its member,
  symbol, file, line, method, URL expression, path state and source, and current outcome.
- **Precision entry**: decider (rules, or model and digest), label, measured precision, sample
  size, 95% interval, source.
- **Host map entry**: a member and the base URLs, hosts or config keys that name it.

## Success Criteria *(mandatory)*

### Measurable Outcomes

- **SC-001**: On the public benchmark and on both private labelled sets, 100% of labelled callers
  whose endpoint is extracted appear in that endpoint's callers answer: linked, shortlisted, or
  cannot be ruled out. Callers wrongly matched by rules on a fully resolved path are excluded and
  counted separately.
- **SC-002**: The size of the cannot-be-ruled-out part per labelled endpoint (median and p90) is
  reported for the public benchmark and the private sets, with and without a declared host map, as
  the baseline the path-resolution spec must reduce.
- **SC-003**: No linked caller changes label or target compared with `main` on the public benchmark
  workspaces when no host map is declared.
- **SC-004**: An agent asking for an endpoint's callers on a workspace of about 1000 endpoints and
  500 calls gets the answer in under 200 ms.
- **SC-005**: Indexing a member and running the link step each take at most 10% longer than on
  `main` on the same workspace.
- **SC-006**: Every linked caller on the public benchmark shows a measured precision or "not
  measured", and the shipped numbers match the committed benchmark results.

## Assumptions

- The workspace config (the file `config_path` names, beside `datastore.data`) is where the host
  map lives; a member's own config does not carry it.
- Path state and source come from the existing text-pattern extraction (spec 006 R3); the source
  is a best-effort hint, never a guess about the endpoint.
- Members re-index once to store path state; until then their calls show as unresolved with an
  unknown source.
- The cap of 50 and the per-member follow-up keep spec 009's parameter and meaning.
- Precision numbers come from the public benchmark only; the maintainer's private numbers stay
  private.
- Storing a coding agent's verdict on a call is a later spec; this one stores nothing an agent says.
- The private held-out set (round 3) is no longer blind: its missed calls were printed and sorted by
  path shape while this spec was scoped (2026-12-10). Here it is used only for SC-001 and SC-002,
  which check completeness and size, not a tuned rule; for the path-resolution spec its results
  count as development numbers, and a fresh blind held-out set is labelled before that spec is
  scored.
