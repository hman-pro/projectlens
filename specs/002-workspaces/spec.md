# Feature Specification: Workspaces

**Feature Branch**: `002-workspaces`

**Created**: 2026-11-29

**Status**: Draft

**Input**: User description: "Make the workspace, not the single repository, the unit ProjectLens indexes and serves. (Full text: see the brainstorm input; summarized in the sections below.)"

## Context

ProjectLens scopes everything to one repository today. It indexes one directory, and an agent
wired into that repository can see nothing else. In a typical multi-repository codebase, the code
that shapes a change is spread across many small repositories (often a dozen or more, each with a
few hundred C# and Python files). Those repositories provide REST services to one another and
depend heavily on each other, so an agent working in one of them needs context from the others.

A **workspace** groups those repositories so they can be indexed together and queried together.
This spec builds the workspace itself. Dependency edges between repositories (REST endpoints and
their callers first, then gRPC, queues and generated clients) are the next spec, and they build on
this one.

This is a **deliberate breaking release**. There are no existing users to migrate, so the old
single-repository configuration, endpoints and flags are replaced, not kept alongside.

## Clarifications

### Session 2026-11-29

- Q: How are results from several members ordered and capped when a cross-member query has more matches than the requested count? → A: Scored results (semantic, lexical) are merged by score; unscored lookups (exact name) are ordered home member first, then by member name. The overall cap is the requested count, and the response reports per-member match counts and whether results were truncated, so the agent can narrow to one member.
- Q: When is a member's index "stale"? → A: The same rule ProjectLens uses for a single repository today, applied per member: the current commit differs from the indexed commit, or the working tree has uncommitted changes to indexed files.
- Q: What happens to a member that is removed from an explicit repository list (not a root directory)? → A: The same as a missing member: re-discovery reports it as no longer declared, keeps its indexed data, and only an explicit prune removes it.
- Q: How does a single-member question (relationships, history, coupling, table context) behave when the agent gives no member and has no home, or asks for all members? → A: The symbol is looked up across all members. If exactly one member has it, that member answers. Otherwise the response lists the candidate members and asks the agent to name one.
- Q: Is the outcome of a workspace-wide index run recorded? → A: Yes. Each workspace run is recorded with its start and end time and each member's outcome, and index status shows the latest workspace run next to the per-member status.

## User Scenarios & Testing *(mandatory)*

### User Story 1 - Declare and index a workspace (Priority: P1)

A developer declares a workspace once, for example "every git repository under
`~/src/acme`". One command then indexes every member repository. Each repository is indexed
independently: one failing repository does not stop the rest, and the run summary shows each
repository's outcome. The developer can also index a single member repository on its own.

**Why this priority**: Nothing else works without an indexed workspace. It also replaces the
current one-repository setup, which this release removes.

**Independent Test**: Declare a fixture workspace of three repositories under one root directory,
run the workspace index command, and check that all three repositories have complete, separate
indexes and a per-repository outcome in the summary.

**Acceptance Scenarios**:

1. **Given** a root directory containing three git repositories, **When** the developer declares
   a workspace with that root and indexes it, **Then** all three repositories are indexed and the
   summary lists each one as succeeded.
2. **Given** a workspace where one repository cannot be indexed, **When** the workspace is
   indexed, **Then** the other repositories are indexed completely, the summary marks the broken
   one as failed with a reason, and the command reports failure overall.
3. **Given** an indexed workspace, **When** the developer re-indexes one member repository,
   **Then** the other members' indexed data and run history are unchanged.
4. **Given** a workspace declared as an explicit list of repository paths (no root directory),
   **When** it is indexed, **Then** exactly the listed repositories are members.
5. **Given** a single repository declared as a one-member workspace (the ProjectLens demo),
   **When** it is indexed, **Then** its files, symbols, chunks and edges match what indexing that
   repository produced before this change.

---

### User Story 2 - Ask questions across the workspace from a home repository (Priority: P1)

An agent working in repository A is connected to A's workspace, with A as its home. By default it
gets answers from A, as it does today. When it needs another repository, it asks for that
repository by name, or for all members. Every result says which repository it came from.

**Why this priority**: This is the reason for the feature. An agent working in one repository needs
to see the services that repository depends on.

**Independent Test**: With the fixture workspace indexed, connect an agent with A as home. Search
for a name that exists in all three repositories with the default scope, with B named, and with
all members, and check the results and their repository labels.

**Acceptance Scenarios**:

1. **Given** an agent whose home is A, **When** it finds a symbol by name with no repository
   given, **Then** only A's matches are returned, each labelled with A.
2. **Given** the same agent, **When** it asks for all members, **Then** matches from A, B and C
   are returned, each labelled with its repository.
3. **Given** the same agent, **When** it names B, **Then** only B's matches are returned.
4. **Given** a symbol that lives in B, **When** the agent asks for that symbol's callers, callees
   and type relationships, its change history, or its co-change coupling, naming B, **Then** the
   answers are the same as an agent whose home is B would get.
5. **Given** the same agent, **When** it searches code by meaning or by text, or asks for a
   package/namespace/module summary, across all members, **Then** results from every member are
   merged in relevance order and labelled with their repository.
6. **Given** the agent names a repository that is not a member, **When** it asks any question,
   **Then** it gets a clear error that lists the workspace's members.

---

### User Story 3 - Know how fresh each repository's index is (Priority: P2)

Before trusting an answer that spans repositories, an agent or developer checks the index status
of every member: when it was last indexed, from which commit, whether the repository has changed
since, and whether the last run succeeded.

**Why this priority**: A cross-repository answer is only as reliable as the stalest repository
behind it. The feature works without this, but cannot be trusted without it.

**Independent Test**: Index the fixture workspace, add a commit to B, and check that status
reports A and C as fresh and B as stale, with commits and times.

**Acceptance Scenarios**:

1. **Given** an indexed workspace, **When** status is requested for all members, **Then** each
   member is listed with its last indexed time, indexed commit, current commit, a stale flag and
   its last run outcome.
2. **Given** a member that has never been indexed, **When** status is requested, **Then** it is
   listed as not indexed rather than left out.
3. **Given** a member whose last run failed, **When** status is requested, **Then** the failure
   and its reason are shown.

---

### User Story 4 - Share knowledge across repositories (Priority: P2)

Some lessons hold for one repository ("billing rounds in the service layer"), others for every
repository ("all services return errors as RFC 7807 problem details"). An agent saves knowledge
for one repository by default, or for the whole workspace. Its default knowledge search covers its
home repository plus workspace-wide knowledge.

**Why this priority**: Conventions across repositories are common in a group of services that
call each other. Without workspace knowledge they would have to be saved once per repository.

**Independent Test**: Save one workspace-wide entry and one entry for A. Search from sessions
whose homes are A and B, and check what each one finds.

**Acceptance Scenarios**:

1. **Given** a workspace-wide entry, **When** an agent in any member searches knowledge, **Then**
   the entry is found.
2. **Given** an entry saved for A, **When** an agent whose home is B searches with the default
   scope, **Then** the entry is not returned. **When** that agent names A, **Then** it is.
3. **Given** an agent whose home is A, **When** it saves repository-scoped knowledge about a
   symbol in B, naming B, **Then** the entry belongs to B.
4. **Given** knowledge that refers to symbols in more than one repository, **When** it is saved,
   **Then** it must be workspace-wide; saving it as repository-scoped is rejected with a reason.

---

### User Story 5 - Keep membership up to date (Priority: P3)

Repositories are added to and removed from the root directory over time. The developer runs
re-discovery: new repositories become members, and missing ones are reported but their indexed
data is kept until the developer explicitly removes it.

**Why this priority**: Membership changes rarely, and a workaround (editing the declaration)
exists. It still needs to be safe, so that a temporarily moved directory does not wipe an index.

**Independent Test**: Add a fourth repository under the root and remove one, re-discover, and
check the membership report and that the removed repository's data still exists until it is
explicitly pruned.

**Acceptance Scenarios**:

1. **Given** a new git repository under the root, **When** the workspace is re-discovered,
   **Then** it is added as a member and reported as new.
2. **Given** a member whose directory no longer exists, **When** the workspace is re-discovered,
   **Then** it is reported as missing and its indexed data is kept.
3. **Given** a missing member, **When** the developer explicitly prunes it, **Then** its indexed
   data is removed and it is no longer a member.
4. **Given** a newly discovered member, **When** the query service is restarted, **Then** agents
   can query it.

---

### User Story 6 - Connect an agent to its workspace (Priority: P3)

A developer runs the agent setup command inside a member repository. The agent is connected to
that repository's workspace with that repository as home. The agent instructions explain when to
widen a question to another repository or to all members.

**Why this priority**: Setup is a one-time step, but it is how every agent gets the home repository
that the default scope depends on.

**Independent Test**: Run agent setup inside B of the fixture workspace and check that the
connection it writes gives B as home. Run it in a repository that belongs to no workspace and
check the error.

**Acceptance Scenarios**:

1. **Given** a member repository B, **When** agent setup runs inside it, **Then** the agent's
   connection points at B's workspace with B as home.
2. **Given** a repository that belongs to no workspace, **When** agent setup runs inside it,
   **Then** it fails with guidance on how to add the repository to a workspace.
3. **Given** a configuration in the old single-repository format, **When** any command reads it,
   **Then** it fails with a message that names the new format and how to convert.

---

### Edge Cases

- **Name collisions:** two repositories under the root have the same directory name. The
  declaration is rejected until one is given an explicit, unique name.
- **Nested repositories:** a git repository inside another member's working tree (a submodule or
  vendored checkout) is not a separate member. Discovery stops at the first repository it finds
  on each path.
- **Non-repository folders:** a directory under the root that is not a git repository is ignored.
- **Unindexed members:** a cross-member query covers a member that is declared but not yet
  indexed, or whose directory is missing. The answer comes from the other members and notes which
  members were skipped and why.
- **Partial failures:** one member's part of a cross-member query fails. The other members'
  results are returned with a warning naming the failed member.
- **Concurrent indexing:** indexing two different members at the same time is allowed. Indexing
  the same member twice at once is refused, as today.
- **Inconsistent embeddings:** a member's settings choose a different embedding model or size
  than the rest of the workspace. The declaration is rejected, because cross-member semantic search
  needs one shared embedding model.
- **Ambiguous identifiers:** the same identifier (for example a Go symbol id like
  `go . internal/api . Handler`) exists in several members. Each result carries its repository, so
  the pair (repository, identifier) is unique.
- **No home repository:** an agent connected to a workspace without a home repository gets
  all members by default.
- **One repository in two workspaces:** a repository declared in two workspaces is rejected.

## Requirements *(mandatory)*

### Functional Requirements

**Workspace declaration and membership**

- **FR-001**: Users MUST be able to declare named workspaces in one configuration file. Each
  workspace is defined by a root directory, an explicit list of repository paths, or both.
- **FR-002**: With a root directory, the system MUST treat every git repository found under it as
  a member, within a configurable maximum depth and include/exclude patterns. It MUST NOT descend
  into a repository it has found.
- **FR-003**: Each member MUST have a name that is unique within its workspace. It defaults to
  the repository's directory name and can be set explicitly. Duplicate names MUST be rejected with
  a message that says how to fix them.
- **FR-004**: A repository MUST belong to at most one workspace. A repository declared in two
  workspaces MUST be rejected.
- **FR-005**: All members of a workspace MUST share one embedding model and vector size. A
  member-level setting that differs MUST be rejected.
- **FR-006**: Re-discovery MUST add new repositories as members and report them, and MUST report
  members whose directories are gone, or that are no longer declared in an explicit list, as
  missing without deleting their data.
- **FR-007**: Users MUST be able to explicitly prune a missing member. Pruning removes its indexed
  data and its membership.
- **FR-008**: A one-repository workspace MUST behave exactly like indexing that repository alone.

**Indexing**

- **FR-009**: One command MUST index every member of a workspace, and another MUST index one named
  member. All existing index stages (code, history, data stores, embeddings, summaries) MUST be
  available per workspace and per member.
- **FR-010**: Each member's indexed data MUST be stored separately from every other member's.
  Indexing, re-indexing or failing on one member MUST NOT change another member's data or run
  history.
- **FR-011**: A workspace index run MUST continue past a member that fails, report each member's
  outcome (succeeded, failed with reason, skipped with reason), and report failure overall when
  any member failed.
- **FR-012**: Indexing behaviour inside a member (languages, symbols, edges, history, freshness
  checks) MUST be unchanged by this feature.
- **FR-013**: Indexers MUST only read member repositories, MUST work only from local clones, and
  MUST NOT send data off the machine.

**Querying from a home repository**

- **FR-014**: An agent session MUST be connected to one workspace and MAY have one home member.
- **FR-015**: Every agent query that reads indexed data MUST accept an optional repository scope
  with three forms: omitted (home member, or all members when there is no home), a member name
  (that member only), or "all members".
- **FR-016**: Finding symbols by name, searching code by meaning and by text, package/namespace/
  module summaries, knowledge search, and index status MUST work across all members when asked.
  Scored results from several members MUST be merged by score. Unscored lookups MUST be ordered
  home member first, then by member name. Results MUST be capped at the requested count, and the
  response MUST report per-member match counts and whether it was truncated.
- **FR-017**: A symbol's relationships (callers, callees, base and derived types, implementors),
  its change history, co-change coupling, and table context MUST work for any named member, with
  results the same as a session whose home is that member. When no member is given and there is
  no home, or "all members" is asked, the symbol MUST be looked up across members: if exactly one
  member has it, that member answers, otherwise the response MUST list the candidate members.
- **FR-018**: Every result an agent receives MUST name the member it came from. The pair
  (member, existing identifier) MUST identify a symbol or file uniquely across the workspace.
- **FR-019**: A query that names an unknown member MUST fail with an error listing the members.
- **FR-020**: When a cross-member query skips or fails on some members (unindexed, missing,
  error), the response MUST still contain the other members' results and MUST name the skipped
  members and the reason.
- **FR-021**: Members added by re-discovery MUST become queryable once the query service is
  restarted. Until then, a query naming them MUST return a message saying a restart is needed.

**Index status**

- **FR-022**: Index status MUST report, for each member: last indexed time, indexed commit,
  current commit, whether the index is stale, and the last run's outcome and reason. Staleness
  MUST use the same rule as for a single repository today (commit moved, or uncommitted changes
  to indexed files). Members never indexed MUST be listed as not indexed.
- **FR-022a**: Each workspace-wide index run MUST be recorded with its start and end time and
  each member's outcome, and index status MUST show the latest workspace run.

**Knowledge**

- **FR-023**: Users and agents MUST be able to save knowledge for one member (the default) or for
  the whole workspace.
- **FR-024**: Repository-scoped knowledge MUST be saved to the named member (default: home), and
  every symbol it refers to MUST belong to that member. Knowledge referring to symbols in more
  than one member MUST be workspace-wide.
- **FR-025**: Knowledge search by default MUST cover the home member plus workspace-wide
  knowledge. Naming a member covers that member plus workspace-wide knowledge. "All members"
  covers everything.

**Agent setup and the breaking change**

- **FR-026**: Agent setup run inside a member repository MUST connect the agent to that member's
  workspace with that member as home. Run inside a repository that belongs to no workspace, it
  MUST fail with guidance.
- **FR-027**: The old single-repository configuration, connection endpoints, command-line flags
  and the no-configuration fallback MUST be removed. A configuration in the old format MUST be
  rejected with a message describing the new format.
- **FR-028**: The code-search tool MUST be renamed so its name no longer says "Go". All
  agent-facing changes (tools, parameters, payloads, endpoints, command-line flags and JSON
  output, agent skills and hooks, setup commands) MUST ship together with updated operations
  docs, agent setup docs and agent skill.
- **FR-029**: ProjectLens MUST ship a one-repository example workspace for ProjectLens itself as
  the demo target.
- **FR-030**: ProjectLens MUST run on the host machine, with containers used only for the
  database. The container setup that ran the indexer and query service against a single mounted
  repository MUST be removed.

### Key Entities

- **Workspace**: a named group of local repositories, declared by the user. Attributes: name, root
  directory (optional), discovery rules, explicit members (optional), shared indexing settings.
- **Member repository**: one local git repository in exactly one workspace. Attributes: name
  (unique in the workspace), path, status (active or missing), its own isolated index.
- **Catalog**: per-workspace shared storage for what spans members: the observed member list and
  status, run outcomes and freshness, and workspace-wide knowledge. The next spec adds dependency
  edges between members here.
- **Home member**: the member an agent session is anchored to; the default query scope.
- **Workspace-qualified identifier**: the pair (member name, identifier within that member) that
  names a symbol or file across the workspace.
- **Workspace knowledge entry**: knowledge that applies to the whole workspace. It may refer to
  symbols in any member by their workspace-qualified identifiers.
- **Member index status**: per member: last indexed time, indexed commit, current commit, stale
  flag, last run outcome and reason.
- **Workspace run**: one workspace-wide index run: start and end time, and each member's outcome
  (succeeded, failed with reason, skipped with reason).

## Success Criteria *(mandatory)*

### Measurable Outcomes

- **SC-001**: A fixture workspace of three repositories, discovered from one root directory, is
  indexed with a single command. Status lists all three with commit and freshness, and each
  member's data matches what indexing it alone produces.
- **SC-002**: Re-indexing one member leaves the other members' data and run history byte-for-byte
  unchanged. A deliberately broken member fails alone while the other two index fully.
- **SC-003**: For an agent whose home is A, 100% of default-scope results come from A. An
  "all members" query returns matches from A, B and C, each correctly labelled. Naming B returns
  only B's matches.
- **SC-004**: Symbol relationships, change history and coupling for a symbol in a non-home member
  are identical to the answers a session homed in that member gets.
- **SC-005**: Workspace-wide knowledge is found from every member's session. Knowledge saved for
  A never appears in B's default search.
- **SC-006**: After adding a fourth repository and removing one under the root, re-discovery
  reports one new and one missing member, and the missing member's data is still present until
  pruned.
- **SC-007**: Indexing ProjectLens as a one-repository workspace gives the same files, symbols,
  chunks and edges as indexing it before this change.
- **SC-008**: On a workspace of 20 repositories of up to 500 files each, a query across all
  members answers in under 2 seconds for name lookups and under 5 seconds for semantic search on
  a developer laptop. That is headroom over the primary user's 15 repositories of 100–500 files.
- **SC-009**: The end-to-end smoke test covers SC-001 to SC-007.

## Assumptions

- Every member is a git repository cloned locally on the machine running ProjectLens. No
  repository is fetched from a remote host.
- One user runs ProjectLens on their own machine; there is no access control between users.
- The query service reads each member's working tree for freshness and change history, so every
  member path is readable by the user who runs it.
- Discovery defaults to a maximum depth of 3 directories below the root. Hidden directories are
  not searched.
- Membership changes take effect in the query service after a restart; live reloading is not
  required.
- When an agent has no home member, its default scope is all members.
- Results across members are merged by relevance alone. Boosting the home member's results is out
  of scope.
- The planned document and people context graph stays per member in this spec.
- Out of scope, for later specs:
  - dependency edges between members of any kind (REST endpoints and callers, gRPC/.proto,
    message queues, generated clients, package-manifest dependencies)
  - change history or coupling across members
  - a repository in more than one workspace
  - remote fetching
  - access control.
