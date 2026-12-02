# Feature Specification: Cross-Repository Data Consumers

**Feature Branch**: `004-cross-repo-data-consumers`

**Created**: 2026-12-02

**Status**: Draft

**Input**: User description: "Show which code reads and writes a shared data container when it reaches the container only by calling a helper defined in another member repository of the workspace (or in another project of the same repository), for C# and Python consumers and libraries. Receiver types from declarations, interface dispatch and chains through a second library are later features. (Full text: the feature request; summarized in the sections below.)"

## Context

Spec 003 answers "who reads and writes this container?" for code that **names** the container,
and for callers of a helper inside the same project (up to 3 hops, labelled inferred, naming the
helper). In a workspace of services and shared libraries, most services never name a container:
they call a library helper that does. A service that writes `store = UserStore()` and then
`store.find_user(user_id)`, where `UserStore.find_user` in the library repository queries the
`users` container, is invisible today. The answer for `users` lists the library helper and stops
there, so the services that depend on the container stay hidden. Those services are the ones a
change to the container breaks.

This feature follows a consumer's call across the project boundary into the library helper, and
lists the consumer as a reader or writer of every container that helper reaches. Each line says
how far to trust it and names the helper it goes through. It keeps spec 003's rules: nothing is
attached to a guess, and re-indexing one repository alone keeps every answer correct.

**How a consumer's call reaches a helper in another project**, in the general pattern this
feature recognises (both languages unless noted):

1. **Imported function or static method**: `from lib.users import find_user`, or
   `UserStore.FindUser(...)` with `using Lib.Users;`, a `global using` or a `using static`.
2. **Module or namespace qualifier**: `users_mod.find_user(...)`,
   `Lib.Users.UserStore.FindUser(...)`, including `import ... as` and C# `using` aliases.
3. **Local built with a constructor**: a local assigned a constructor call of a library class in
   the same function or file (`s = UserStore(...)`, `var s = new UserStore(...)`,
   `UserStore s = new(...)`). A local bound to several types (a conditional constructor, a
   reassignment, a union annotation) has one candidate per type.
4. **Re-exported name** (Python): a package `__init__.py` that re-exports a name from a
   submodule (`from .store import UserStore`, `from .store import *`, `__all__`), possibly
   through several packages, resolves to the original definition.
5. **Receiver without a type from the source** (a name imported from another module, a
   module-level name, a field, `self.x` / `this.x`): when exactly one method of that name exists
   among the modules or namespaces the file imports, the consumer's own and the library's
   together, the call reaches it. C# extension methods are found this way. Parameters and
   function-local names without a constructor are not a way in until spec 005 types them.

## Clarifications

### Session 2026-12-02

- Q: Which container answer shows an unresolved call, given the call's target is unknown? → A: A call with several candidate helpers appears in the answer of every container that one of its candidates reaches, in the existing unresolved group (listed with its candidate count, capped like spec 003's unresolved accesses), never as a reader or writer. A call that matches no definition appears only in the workspace overview's unresolved count.
- Q: Where are the speed targets measured, given the fixture is too small for a 10% change to mean anything? → A: On a generated workspace of 5 repositories with 500 functions each (one library, four consumers), built by the benchmark rather than committed. The fixture proves correctness; the generated workspace proves speed.
- Q: Does the answer for a library helper itself list the consumers in other repositories that call it? → A: No. The container answer lists them, and the helper's symbol answer keeps its spec 003 content. Cross-repository callers of any symbol belong to the cross-service dependency work.
- Q: Which receivers does way 5 accept? → A: Only a name imported from another project or module, a module-level name, and a field or `self.x` / `this.x` attribute. Parameters and function-local names without a constructor are neither linked nor counted as unresolved; spec 005 types them. This limit was added after a run on a real workspace found wrong links from untyped locals: a third-party method that is not indexed made a same-named library method look unique.

## User Scenarios & Testing *(mandatory)*

### User Story 1 - Which services depend on this container through a library? (Priority: P1)

An agent is about to change a shared container. It asks who reads and writes the container, and
the answer now includes the services that reach it only through a shared library's helper. Each
of these lines gives the consumer's repository, symbol, file and the line of the call, the
direction, the trust label `inferred`, the helper that touches the container, the library
function the consumer calls (when it is a different function), the repository that defines the
helper, and the hop count.

**Why this priority**: This is the gap the feature closes. Without it, the container answer
misses the services a change to the container breaks.

**Independent Test**: Index a synthetic workspace: a Python library, a C# library, and C# and
Python services that call their helpers in each of the five ways. Ask about each container. Check
that every seeded consumer appears exactly once, with the right direction, helper and hops, and
that nothing else appears.

**Acceptance Scenarios**:

1. **Given** a library helper that reads the `users` container, and a service in another
   repository that imports the helper's function and calls it, **When** the agent asks about
   `users`, **Then** the service function is listed as a reader, inferred, with the helper named,
   the library repository given, and 1 hop.
2. **Given** a service that builds the library's class with a constructor in a local and calls a
   helper method on it, **When** the agent asks about the container that the helper writes,
   **Then** the service function is listed as a writer, inferred, naming the helper.
3. **Given** a service that imports a class through the library package's re-export (not from
   the submodule that defines it), **When** the agent asks about the container that the class's
   helper reads, **Then** the service is listed exactly as if it had imported the submodule.
4. **Given** a library function that calls a helper of its own, which reads a container,
   **When** a service calls the library function, **Then** the service is listed with `via`
   naming the helper that reads the container, the library function it calls named separately,
   and 2 hops.
5. **Given** a service function that calls a library helper, and a route handler in the same
   service that calls that function, **When** the agent asks about the container, **Then** both
   are listed: the function at 1 hop and the handler at 2.
6. **Given** a service that calls a method by name on a `self.x` attribute with no declared type,
   where two imported library classes both define a method of that name, **When** the agent asks
   about either container, **Then** the service is not listed, and the call is counted as
   unresolved.

---

### User Story 2 - What data does this service touch? (Priority: P2)

An agent working on a service function asks which containers it reads and writes, and gets the
containers it reaches through library helpers, beside the ones it names itself.

**Why this priority**: The same facts as story 1, seen from the code. It is useful once story 1
works.

**Independent Test**: Ask about a service function that calls one library helper reading one
container and another helper writing another. Both containers are listed, inferred, each naming
its helper.

**Acceptance Scenarios**:

1. **Given** a service function that reaches two containers through two library helpers,
   **When** the agent asks what data the function touches, **Then** both containers are listed
   with direction, trust and the helper each one goes through.
2. **Given** a service function that names a container directly and also reaches it through a
   library helper, **When** the agent asks, **Then** the container is listed once, as the direct
   (extracted) access.

---

### User Story 3 - The workspace overview includes library consumers (Priority: P3)

The workspace's container overview counts the consumers that reach each container through a
library among its readers and writers, and lists their repositories among the repositories
involved.

**Why this priority**: It completes the overview. The per-container answer (story 1) already
carries the detail.

**Independent Test**: In the synthetic workspace, a container reached only through library
helpers shows reader and writer counts that include the service consumers, and lists the
services' repositories.

**Acceptance Scenarios**:

1. **Given** a container that the library reads directly and two services reach through the
   library, **When** the agent lists the workspace's containers, **Then** that container's
   reader count includes the two services and its repositories include them.

---

### Edge Cases

- **A consumer's own method with the same name.** The consumer's own definitions keep their
  current precedence: same file, then same module, then imports. Library definitions join at the
  import step. A name bound by an import of a module that only the library defines resolves only
  against the library.
- **One qualified name defined in two repositories** (a forked library, or a copy that is not
  excluded). The call is unresolved.
- **A vendored or excluded copy of the library inside the consumer.** It contributes no helpers.
  A call made through the copy resolves to the real library's definition of the same qualified
  name, and is counted once.
- **C# overloads.** Same-named methods of one type count as one helper when they all touch the
  same containers in the same direction. Otherwise the call is unresolved.
- **The library helper's own access is ambiguous, or is only a reference.** Nothing passes to the
  consumer, as with spec 003's helper hops.
- **A consumer that calls a declared access method directly.** It keeps spec 003's extracted
  line and gets no second, inferred one.
- **The library repository is not indexed yet, or is re-indexed later.** Its helpers appear in
  consumers' answers as soon as it is indexed, without re-indexing the consumers. Before that,
  the consumer's calls into it are unresolved.
- **A call into a module no project of the workspace defines** (the standard library, a
  third-party package, a repository outside the workspace). It is not counted, as unresolved or
  otherwise.
- **The hop budget runs out inside the library.** A library helper that already sits 3 hops from
  the method touching the container passes nothing on to consumers.
- **Two projects in one repository** (for example a C# solution with a library project and a
  service project). They are linked the same way as two repositories.

## Requirements *(mandatory)*

### Functional Requirements

**Linking a consumer to a helper:**

- **FR-001**: The system MUST link a call in one project to a function or method defined in
  another project of the workspace, in another repository or the same one, through each of the
  five ways in (Context, 1–5), in C# and Python. Way 4 is Python only.
- **FR-002**: A link MUST be made only when exactly one definition matches. When several match,
  or the same qualified name is defined in more than one repository, the call MUST NOT be linked,
  and MUST be counted as unresolved. A receiver bound to more than one type (`x = A() if c else
  B()`, `x = A()` and elsewhere `x = B()`, `x: A | B = A()`, a field or module-level name
  assigned different types) has one candidate per bound type, and MUST NOT be linked even when
  only one of the types defines the method; it is unresolved when any candidate reaches a
  container. A local binding whose type is unknown (a parameter, a factory call) leaves the
  receiver without a type; a parameter annotated with a union (`db: A | B`) holds one of its
  members, and a field assigned it is bound to each of them.
- **FR-003**: The consumer's own definitions MUST keep their current resolution order (same file,
  same module, imports). Definitions in other projects MUST join at the import step only. A call
  on a receiver without a type that matches a library method and also a same-named method of
  the consumer's own project (found only by the project-wide fallback) MUST be counted as
  unresolved, not linked. A call whose module or type is pinned (ways 1–4) never counts the
  consumer's own same-named methods. Way 5 MUST accept only receivers that are a name imported
  from another project or module, a module-level name, or a field or `self.x` / `this.x`
  attribute; a call on a parameter or a function-local name without a constructor MUST be
  neither linked nor counted as unresolved (spec 005 types them). A parameter, loop, with,
  using or catch target is function-local and MUST shadow a module-level name or field of the
  same name. A name imported from a library module that is neither a module nor a type the
  workspace defines (an object the module binds) MUST be matched like a module-level name,
  against the methods of that module's types.
- **FR-004**: A Python name imported through a package re-export MUST resolve to the original
  definition, following re-exports through several packages. A re-export cycle MUST NOT loop.
- **FR-005**: Same-named C# overloads of one type MUST count as one helper when they all reach the
  same containers in the same direction. Otherwise the call MUST be counted as unresolved.
- **FR-006**: Definitions in excluded paths, modules or classes (spec 003's exclusions) MUST NOT
  be link targets.

**What passes across:**

- **FR-007**: A linked consumer MUST receive each extracted or inferred read and write of the
  helper it calls, as an `inferred` access of the same container and direction.
- **FR-008**: Ambiguous accesses and references MUST NOT pass across.
- **FR-009**: Callers inside the consumer's own project MUST receive the access along
  single-candidate calls, as spec 003's helper hops do.
- **FR-010**: The hop count MUST be counted from the method that touches the container. The
  helper's own hops inside the library count, and the call across the boundary counts as one hop.
  No access MUST pass beyond 3 hops in total.
- **FR-011**: When one consumer symbol reaches one container in one direction in several ways,
  the system MUST keep one line, ranked as in spec 003: a direct access first, then the smallest
  line, then the fewest hops.

**What the agent sees:**

- **FR-012**: A container answer MUST list each linked consumer with its repository, symbol, file,
  the line of the call, direction, trust `inferred`, `via` (the helper that touches the container,
  display name and stable id), the library function the consumer calls when it differs from
  `via`, the repository that defines the helper, and the hop count.
- **FR-013**: A symbol answer MUST list the containers its symbol reaches through linked helpers,
  with the same fields.
- **FR-014**: The workspace container overview MUST count linked consumers among a container's
  readers and writers, and list their repositories among those involved.
- **FR-015**: An unresolved call is a call that no single definition of the workspace matches
  although it may land on one: it has several candidates (FR-002, FR-003, FR-005), or it is a
  qualified call that matches none while an indexed project defines the type it names (or, for
  a module-level function, the module). Calls into types, modules or namespaces no project of
  the workspace defines MUST NOT be counted as unresolved, nor a qualified call whose
  namespace a project defines but whose type none does.
  A container answer MUST list, in its unresolved group and never as readers or writers, each
  unresolved call one of whose candidate helpers reaches that container, with its candidate
  count, under the existing unresolved cap. The workspace overview MUST report the total number
  of unresolved calls, including those that match no definition when a project of the workspace
  defines the type (or, for a module-level function, the module) they name; a kind or database
  filter counts only the calls one of whose candidates reaches a container it lists.
- **FR-016**: The existing ordering, line cap (200) and truncation report of a container answer
  MUST apply to the new lines.

**Workspace behaviour:**

- **FR-017**: Re-indexing one repository alone MUST keep every answer correct. After a library
  helper changes which container it reaches, consumers' answers MUST reflect it without
  re-indexing the consumers. After a consumer changes its calls, re-indexing only that consumer
  MUST be enough.
- **FR-018**: Repositories MUST be indexable in any order, with the same final answers.
- **FR-019**: Answers that do not involve a link across projects MUST stay as they are in
  spec 003, with one exception: an in-project `calls` edge whose receiver is bound to two or
  more types reaches each type's method (none when a type lies outside the project or has no
  such method) instead of one picked by name, since that pick would be the guess FR-002 forbids.

### Key Entities

- **Helper**: a function or method in a library project that reads or writes a container,
  directly or through other helpers. Known by its qualified name (module or namespace, type,
  name) and its stable id.
- **Outbound call**: a call in a consumer project whose target the consumer's own project does
  not define, recorded by the qualified name it names (or, for a receiver without a type, by the
  method name and the modules or namespaces the file imports). Carries the calling symbol, the
  line; the consumer's own callers come from its call graph when the question is answered.
- **Re-export**: a Python package's binding of a name to a definition in one of its submodules.
- **Linked access**: an outbound call matched to exactly one helper, giving the consumer an
  inferred access to each container the helper reaches.

## Success Criteria *(mandatory)*

### Measurable Outcomes

- **SC-001**: On the synthetic workspace (a Python library, a C# library, C# and Python services),
  100% of the seeded consumer calls for each way in and language appear with the right container,
  direction, helper and hop count. None of the seeded unresolvable calls appears as an access, and
  each is reflected in the unresolved count.
- **SC-002**: After one helper in the library is changed to reach a different container, and only
  the library is re-indexed, every consumer of that helper reflects the new container.
- **SC-003**: Indexing the same repositories in two different orders gives identical answers.
- **SC-004**: On a generated workspace of 5 repositories with 500 functions each (one library,
  four consumers), indexing a repository takes at most 10% longer than before this feature.
- **SC-005**: On that generated workspace, a container answer returns within 1 second.
- **SC-006**: Every container and symbol answer on the spec 003 fixture that involves no link
  across projects is unchanged.

## Assumptions

- The workspace and its data declaration (spec 003) are in place. This feature adds no new
  declaration keys.
- A Python module path comes from the nearest project marker, as today. Packages under source
  roots without a marker resolve only once declared source roots exist (a separate task).
- The hop limit of 3 from spec 003 applies across the boundary, counted in total. This keeps one
  rule for how far inferred attribution reaches.
- Matching uses qualified names, not file paths, so a consumer and its library agree on a helper
  when the library's module or namespace path equals the one the consumer imports.

### Out of Scope

- Receiver types from declarations: parameter annotations and types, fields and properties,
  `self.x` attributes set in `__init__` (spec 005).
- Interface and abstract-base dispatch, and inherited helpers called through `self` or `this` in
  a subclass of a library class (spec 006). Until then, C# consumers that reach a library through
  an injected interface are linked only when way 5 finds a single method of that name.
- Chains that pass through a second library (consumer → library A helper → library B helper).
- Declared Python source roots inside a monorepo.
- Go consumers, and calls across services over the network (REST, gRPC, queues).
- Passing references (`references_table`) across projects.
- Listing a helper's callers in other repositories in that helper's own symbol answer.
