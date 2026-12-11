# Feature Specification: Caller Value Sets for HTTP Callers

**Feature Branch**: `011-caller-value-sets`

**Created**: 2026-12-11

**Status**: Draft

**Input**: User description: "Resolve more HTTP caller paths, so that `get_http_links mode=callers`
puts the true caller on the shortlist and its 'cannot be ruled out' part becomes small enough to
read." (Full text: the `docs/tasks.md` Active row "Resolve more caller paths (spec B of the callers
split): caller value sets" and the spec input this section summarises.)

## Context

Spec 009 links each HTTP client call in a workspace to the endpoint it reaches. Spec 010 made the
callers answer honest: it lists every call whose path is not fully resolved and whose path pattern
may reach the endpoint, and says how each call's path was resolved (path state) and where it comes
from (path source: parameter, local, field, call result, unknown). Two problems remain, both
because most caller paths are not resolved (72-99% of calls per public workspace):

- The true endpoint is on a call's 20-candidate shortlist for 68 of 86 public benchmark link cases
  (0.79).
- The cannot-be-ruled-out part is large: on the public Airflow workspace its median is 35 calls
  and its p90 194; on the maintainer's private workspace it holds close to every unresolved call for
  every endpoint.

The unresolved paths come from a few forms, and their mix differs by codebase: on the public
benchmark the first opaque part of a path is mostly a local variable, a call result or unknown; on
the private set it is mostly a field. Today the extractor follows literals, member-wide path
constants with a single value, config base URLs, a parameter one hop up to its call sites inside the
member (one caller per calling symbol), a local with a single assignment (for shortlist scoring only),
and literal router prefixes. It reads source by text pattern, so it cannot tell whether it has seen
every value a name can take.

This feature computes, for each C# and Python HTTP call, the set of path values the member's code
shows for its URL, from the syntax trees the indexer already parses, and uses that set for linking,
shortlisting and the cannot-be-ruled-out rule. Endpoint-side gaps (router prefixes not composed,
Django `re_path`, lookalike matches) are a separate `docs/tasks.md` row.

## Clarifications

### Session 2026-12-11

- Q: What does a closed value set mean, given that syntax cannot prove every value is seen (a field
  written by config binding, deserialization or another member; a function called through DI, a
  callback or `cls(...)`)? → A: "Every value the member's code shows". A call whose visible values
  cannot reach an endpoint is not dropped from that endpoint's answer: it moves to a per-member count,
  listed on request (option C of the brainstorm; strict proof and silent dropping were rejected).
- Q: Split the endpoint-side gaps from this spec? → A: Yes; their own Planned row.
- Q: Which success bars? → A: Shortlist recall and a usable cannot-be-ruled-out list, both
  (option b of the brainstorm), measured on the public benchmark and a fresh blind private held-out
  set.
- Q: How is the counted part shown and listed? → A: The main answer gives only the total and the count
  per member (no calls listed); a per-member follow-up lists that member's counted calls in full, like
  spec 010's per-member follow-up.
- Q: What does a closed call's shortlist hold? → A: The endpoints some value may reach first (ranked by
  best score over the values), then the rest as today, so the 20 candidates still hold an endpoint a
  value outside the member's code would reach when room is left.
- Q: Can a call be in the counted part and another part of one endpoint's answer? → A: No; a call is
  in at most one part, and the counted part is checked last (linked, unresolved-listed and
  cannot-be-ruled-out take precedence).

## User Scenarios & Testing *(mandatory)*

### User Story 1 - The callers answer names fewer calls that cannot be ruled out, and hides none (Priority: P1)

An agent about to change an endpoint asks who calls it. The cannot-be-ruled-out part no longer
lists calls whose visible path values cannot reach the endpoint. Those calls are counted per
member, with a line saying they could still reach the endpoint through a value set outside the
member's code, and the agent can ask for them.

**Why this priority**: A list close to every unresolved call in the workspace is honest but
unreadable; an agent cannot check hundreds of calls. Shrinking it without hiding anything is the
point of the feature.

**Independent Test**: Index the bundled multi-member HTTP fixture extended with: a local assigned
two literal paths in an if/else; a field assigned in the constructor; a constructor parameter passed
by two call sites; a client method returning an f-string; a parameter passed through two hops. Ask
for the callers of each target endpoint: each call is listed only under the endpoints its values may
reach, and counted (and listed on request) under every other endpoint it is not otherwise ruled out
of.

**Acceptance Scenarios**:

1. **Given** a call whose local is assigned `"/api/orders"` in one branch and `"/api/invoices"` in
   the other, **When** an agent asks for the callers of `GET /api/users`, **Then** the call is not
   in the cannot-be-ruled-out list, and it is counted under its member as "visible values do not
   fit".
2. **Given** the same call, **When** the agent asks for the callers of `GET /api/orders`, **Then**
   the call appears (linked, shortlisted or cannot be ruled out, as its state allows).
3. **Given** a call whose path is a field set in the constructor and in one method, **When** asked
   for an endpoint that only the method's value may reach, **Then** the call is listed for that
   endpoint.
4. **Given** a call whose set is open (some value unknown), **When** asked, **Then** it behaves
   exactly as under spec 010.
5. **Given** an endpoint with calls counted as "visible values do not fit", **When** the agent asks
   for that count's calls for one member, **Then** it gets all of them.
6. **Given** such a count, **When** the answer is shown as text, **Then** the count per member and
   the line about values set outside the member's code are shown.

---

### User Story 2 - The true endpoint lands on the shortlist (Priority: P1)

A call whose path is built from a local, a field, a parameter or a client method gets its
shortlist ranked from its values, not from identifier order, so the true endpoint is among the 20
candidates a model or an agent sees.

**Why this priority**: The shortlist is what the model decider and the unresolved part of the
callers answer read; a missing true endpoint there is a miss everywhere downstream.

**Independent Test**: On the fixture, each call in US1 has its true endpoint on its shortlist, ranked
from its values.

**Acceptance Scenarios**:

1. **Given** a call with several values, **When** its shortlist is built, **Then** each endpoint is
   ranked by its best score over the values.
2. **Given** a call whose single visible value is a field set in the constructor, **When** its
   shortlist is built, **Then** the endpoint that value reaches ranks first, and the call is not
   linked `matched` by rules.
3. **Given** a call whose only binding is a local of its own function holding one literal path,
   **When** linked, **Then** rules may match it, as for any resolved path today.

---

### User Story 3 - The agent sees the values (Priority: P2)

Each caller (linked, shortlisted, cannot be ruled out, or counted) and each HTTP call in a symbol's
context shows its path state, including the new `several`, its value count, and its patterns when
the set is closed, so the agent can check a call without opening the code.

**Why this priority**: The agent decides which calls to read; the patterns tell it which ones
matter.

**Independent Test**: On the fixture, the field call shows state `several`, source field, the field
name, its value count and both patterns; an open call shows its open reason.

**Acceptance Scenarios**:

1. **Given** a call with a closed set of two values, **When** shown, **Then** its state is
   `several`, its source names the first form followed, and both patterns are given.
2. **Given** a call whose set is open, **When** shown, **Then** it carries the reason it is open.
3. **Given** a pattern built from source text, **When** stored or shown, **Then** it has passed the
   same redaction as caller excerpts.

---

### User Story 4 - An operator sees how much resolved (Priority: P2)

Status and the link run summary count calls per member by path state, including `several`, and
count open sets by the reason they are open, so an operator sees where value resolution stops.

**Why this priority**: Without counts nobody can tell whether a workspace benefits or which form to
extend next.

**Independent Test**: On the fixture, status and the link run summary show per-member counts for
each path state and each open reason, summing to the member's call count.

**Acceptance Scenarios**:

1. **Given** an indexed workspace, **When** the operator runs status (text or `--json`), **Then**
   each member shows its calls by path state, including `several`, and its open calls by reason.
2. **Given** a member indexed before this feature, **When** status runs, **Then** it is named as
   lacking value sets, and its calls count as under spec 010.

---

### Edge Cases

- A name reassigned after the HTTP call: the assignment counts (order is ignored), so the set may
  be larger than needed, never smaller.
- `url += "/x"` or `self.x += ...`: the set is open.
- A recursive call chain: the hop limit stops it; open.
- A field set in a base class in another member: open.
- A field declared without a value (dataclass or pydantic field, auto-property, `self.x: str`) and
  never assigned in the member: open (an empty set is open).
- Two HTTP calls on one line: each gets its own set, or both are open when they cannot be told
  apart.
- A value built by a loop: open.
- An empty-string value: a pattern of its own, distinct from `*`.
- A conditional expression `a if c else b` / `c ? a : b`: both values.
- A parameter left to its default at some call site: the default is one of the values.
- `*args`, `**kwargs`, C# `params`, or a base-constructor argument feeding the path: open.
- A call result from a method with overrides, or an ambiguous name: the union over every candidate,
  or open when any candidate is open. A Python function that can end without `return` adds no path.
- More than 16 values: open.
- Values on different hosts: the call is matched or placed only when every value has the same host.
- A member indexed before this feature: its calls behave as under spec 010 until it re-indexes.

## Requirements *(mandatory)*

### Functional Requirements

**Value sets**

- **FR-001**: For each C# and Python HTTP call, the indexer MUST compute a value set for its URL:
  **closed** (every value the member's code shows for it, each as a path pattern with `*` for any
  part still opaque) or **open** (some value is unknown). Several values stay several; none is
  picked.
- **FR-002**: A **local** of the enclosing function MUST take every assignment to it in that
  function (branches included, order ignored). A name the function also binds without a recorded
  value (a loop or `with` target, an `out` argument, a tuple target) MUST make the set open.
- **FR-003**: A **field** (`self.x`, `this.x`, a bare C# field) MUST take every assignment to it in
  its type, its bases and its subtypes within the member: initializer, constructor, any method. A
  field assigned through another object or outside the member MUST make the set open.
- **FR-004**: A **parameter** MUST take the arguments at every call site in the member, followed up
  to 3 hops; a default value counts when a call site omits the argument. A function with no call site
  in the member, or a call site whose argument is open, MUST make the set open. Hop 1 MUST keep
  today's one-caller-per-call-site fan-out, and a call site that cannot be bound MUST make that
  caller open instead of being dropped. (Correction, final review: today's fan-out is one caller per
  calling symbol, not per call site; hop 1 keeps it unchanged, and per-call-site fan-out is a
  `docs/tasks.md` follow-up.)
- **FR-005**: A **call result** MUST take the union of every `return` of every candidate method
  (overrides and ambiguous names included) of a project type the receiver is typed to, or of a
  function of the member, with the method's parameters bound to the call's arguments. A call into a
  library as the whole value MUST make the set open.
- **FR-006**: **Building blocks** MUST be: string literals, path constants and config base URLs (as
  today), f-strings, interpolated strings, concatenation with a string literal operand, and
  `string.Format`/`.format`, whose parts are each one of these. Any other part (a function of a
  value, a lookup, a library call, a computed segment) MUST become `*`, not open.
- **FR-007**: The set MUST be open on: augmented assignment to the name, a declaration without a
  value and no assignment, an empty set, `*args`/`**kwargs`/`params`, a base-constructor argument,
  more than 16 values, or an HTTP call the syntax side cannot tell apart from another.
- **FR-008**: Go calls MUST keep today's text rules.

**Path state and linking**

- **FR-009**: A call MUST be `resolved` only when its closed set has exactly one fully literal path
  and every binding is a literal, constant, config value or local of its own function.
- **FR-010**: Any other closed set MUST get the new path state `several` (also with one value) and
  keep every pattern. Rules MUST link it `matched` only when every value is a local of its own
  function, every value resolves, and all reach the same endpoint.
- **FR-011**: An open set MUST keep spec 010's state (`partial` or `unresolved`) and pattern.
- **FR-012**: A call's shortlist MUST rank each endpoint by its best score over the call's values.
  For a closed set, endpoints some value may reach MUST come first, then the rest as today.
- **FR-013**: A `several` call with values on different hosts MUST be matched, or placed by the host
  map, only when every value has the same host.
- **FR-014**: The model decider's prompt MUST not change in this feature.

**Callers answer**

- **FR-015**: For an endpoint, a call with a closed set none of whose patterns may reach the
  endpoint's route MUST NOT be in the cannot-be-ruled-out list. It MUST be counted per member in a
  separate part of the answer that says these calls could still reach the endpoint through a value
  set outside the member's code. Every other rule of spec 010 (method, host map, external, linked)
  still applies first. A call MUST be in at most one part of an endpoint's answer; the counted part
  is checked last.
- **FR-016**: The counted part MUST give the total and the count per member, and the callers answer
  MUST accept a follow-up parameter that lists one member's counted calls in full, like spec 010's
  per-member follow-up. The text form MUST show the counts and the line.
- **FR-017**: Every HTTP call shown (callers answer, dependencies/dependents, symbol context) MUST
  carry its path state including `several`, its value count and patterns when closed, and its open
  reason when open.

**Operators and contracts**

- **FR-018**: Status and the link run summary (text and `--json`) MUST count calls per member by
  path state including `several`, and open calls by reason (unknown binding, library call, no call
  site, too many values, ambiguous call, Go), and name members whose facts predate value sets.
- **FR-019**: Patterns MUST pass the same redaction as caller excerpts before they are stored,
  served or prompted.
- **FR-020**: Members re-index once to get value sets; until then their calls MUST behave as under
  spec 010.
- **FR-021**: The new path state, pattern list, value count, open reason, counted part and follow-up
  parameter are agent-facing contract changes: the operations doc, the storage-model doc and the
  use-projectlens skill MUST change in the same PR, with key-set tests for the new keys.
- **FR-022**: The HTTP evaluation command MUST score from the stored value sets and report counts by
  path state and open reason, so every success criterion reads off one run.

### Key Entities

- **Value set**: per HTTP call (per caller after call-site fan-out): closed or open; when closed,
  1-16 path patterns and the first form followed; when open, the reason.
- **Path state**: `resolved`, `several` (new), `partial`, `unresolved`.
- **Open reason**: unknown binding, library call, no call site, too many values, ambiguous call, Go.
- **Counted calls**: for an endpoint, per member, the calls whose visible values cannot reach it.

## Success Criteria *(mandatory)*

Bars are fixed before the held-out set is scored.

### Measurable Outcomes

- **SC-001**: Public benchmark shortlist recall at 20 rises from 0.79 (68/86 link cases, current
  `bench/eval-http-oss/RESULTS.md`; the tasks row's earlier 0.76 was 90 cases at `e2c5418`) to at
  least 0.85.
- **SC-002**: The public Airflow cannot-be-ruled-out median falls from 35 to at most 17, and its p90
  falls below 194.
- **SC-003**: On a fresh blind private held-out set, labelled before the rules are written, the
  cannot-be-ruled-out median is at most half its pre-feature value and shortlist recall at 20 does
  not drop. Private numbers stay with the maintainer.
- **SC-004**: Coverage (labelled link cases whose call is linked to, shortlisted for, or cannot be
  ruled out of the true endpoint) does not drop on any set (public 85/86 today, private sets 100%),
  and wrong rule matches stay 0, counting `several` calls that match.
- **SC-005**: A full reindex of the largest benchmark member takes at most 10% longer, and the
  callers answer stays under 200 ms.
- **SC-006**: Every labelled link case whose call moved to the counted part for its true endpoint is
  visible there: the count names its member and the follow-up lists it.

## Assumptions

- The fresh blind held-out set is labelled in the maintainer's private kit the same way as round 3
  (two blind labellers per group, adjudicated after the rules are in); the current private held-out
  set counts as a development set.
- Call-site arguments are collected in every index run, not only for workspaces with a data
  declaration; spec 003's "no cost without a declaration" promise gives way to SC-005's 10% bound.
- Out of scope: endpoint-side gaps (own row), wrappers defined in another member, Go caller value
  sets, runtime config not declared in the member, any model in value resolution.
- Values reached only through receiver types the spec 005 follow-on rows still lack (function return
  types, attribute chains) stay open.
