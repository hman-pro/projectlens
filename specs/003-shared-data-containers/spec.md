# Feature Specification: Shared Data Containers

**Feature Branch**: `003-shared-data-containers`

**Created**: 2026-11-30

**Status**: Draft

**Input**: User description: "Show which code reads and writes each shared data container, across every repository of a workspace, starting with document-database containers (Azure Cosmos DB) used from Python and C#. This first part covers code that names the container it uses; tracing callers that reach a container only through a shared library's helpers in another repository is a separate, later feature. (Full text: the feature request; summarized in the sections below.)"

## Context

Services in one product often share data without calling each other. One service reads a
container that another service owns, and a back-office tool writes records that a backend relies
on. These hidden dependencies break when a service changes its data or takes ownership of it.
Today people find them by searching each repository of the product by hand.

A workspace (spec 002) already groups those repositories so they can be indexed and queried
together. This feature adds **data containers** to the workspace's graph, together with the code
that reads and writes them. An agent working on a change to shared data can then ask, in one call,
what reads or writes a container anywhere in the workspace, and how far to trust each answer.

Any store whose containers a team declares is recognised the same way, from Python and C#. The
first store with built-in defaults is the document-database container (Azure Cosmos DB); another
store works by declaring its SDK methods. Existing SQL table reads and writes are answered by the
same question. The feature covers code
that **names** the container it uses, directly or through a helper in the same library. Code
that reaches a container only by calling a shared library's helper defined in *another* repository
is the next feature.

**How code reaches a container**, in the general pattern this feature recognises:

1. **Catalogs.** Container names are defined in a *catalog*: a string enumeration, or a class of
   string constants. A container's identity is the value stored in the database, not the
   identifier used in code.
2. **Access classes.** Data-access classes wrap the database. Each instance uses one database,
   and one class can hold another that uses a different database.
3. **Ways in.** Code reaches a container in one of three ways:
   - passes a catalog member to an access method (a "query", "upsert" or "merge" method of the
     access class);
   - obtains a *container object* for a catalog member and calls a read or write method of the
     database SDK on it;
   - names the container with a literal in a direct SDK call.

## Clarifications

### Session 2026-11-30

- Q: How many helper-to-helper hops does inferred attribution follow inside one library? → A: At most 3 hops from the method that touches the container.
- Q: How is a container answer ordered and capped when it has many readers and writers? → A: Lines are grouped by repository, then ordered by file and line. At most 200 lines are returned. The response always gives per-repository reader, writer and reference counts and says whether it was truncated, so the agent can narrow to one repository.
- Q: Where do references with unknown direction appear? → A: In a separate "references" group of the container answer. They are counted separately in the workspace overview and never as readers or writers.
- Q: How many candidate databases does an ambiguous literal list? → A: Up to 5, the same cap spec 001 uses for ambiguous edges. With more candidates, the access is recorded once under an "unknown database".
- Q: What happens when the data declaration itself is malformed (bad syntax, unknown keys, a missing required field)? → A: The index command stops before indexing, with an error naming the problem. A well-formed declaration whose names match nothing only warns (FR-019).

## User Scenarios & Testing *(mandatory)*

### User Story 1 - Who reads and writes this container? (Priority: P1)

An agent is about to change, or take ownership of, a data container. It asks who reads and who
writes that container across the workspace, and gets every symbol that does so, in every member
repository. Each answer gives the repository, symbol, file and line, the direction (read, write
or both), and a trust label.

**Why this priority**: This is the question the feature exists to answer. Without it, the hidden
dependencies stay hidden.

**Independent Test**: Index a synthetic workspace of three repositories that reach one container
in each of the recognised ways. Ask about the container and check that every seeded access
appears exactly once, with the right direction and trust, and that nothing else appears.

**Acceptance Scenarios**:

1. **Given** a workspace whose shared library defines a catalog and an access class, and whose
   Python and C# services use the container directly, **When** the agent asks who reads and
   writes the `users` container of its database, **Then** the answer lists the library's helper
   methods, the Python service's direct reader and the C# service's reader and writer. Each line
   has repository, symbol, file:line, direction and trust.
2. **Given** two databases that each have a container named `groups`, **When** the agent asks
   about `groups` without naming a database, **Then** the answer says the name is ambiguous and
   lists both containers with their databases. **When** it names the database, **Then** it gets
   only that container's readers and writers.
3. **Given** an access method declared as both reading and writing (a merge), **When** code
   passes a catalog member to it, **Then** that code is listed as both a reader and a writer.
4. **Given** a SQL table indexed from migrations, with Go code that reads and writes it, **When**
   the agent asks the same question about the table, **Then** it gets the same readers and
   writers it gets today.

---

### User Story 2 - Declare the catalogs and access methods once (Priority: P1)

A maintainer of the workspace writes a short declaration once:
- where the catalogs are;
- which access classes exist and which database each instance uses;
- which access methods take a container, and whether each reads, writes, does both, or accesses
  nothing;
- which SDK methods read or write when called on a container object;
- which classes must not count.

Indexing uses the declaration and infers nothing by guessing.

**Why this priority**: Recognition depends on it. Without a declaration no container is found,
and a wrong declaration produces wrong answers.

**Independent Test**: Index the fixture with no declaration and check that no container appears.
Then add the declaration, re-index and check that the containers and their access appear. Then
declare a non-existent class and check that index status reports the problem.

**Acceptance Scenarios**:

1. **Given** a workspace with no data-container declaration, **When** it is indexed, **Then** no
   container appears, and indexing behaves and takes as long as before.
2. **Given** a declaration that names a catalog, an access class bound to a database, and its
   access methods, **When** the workspace is indexed, **Then** every catalog value that code
   accesses through that class becomes a container of that database. A catalog value nothing
   accesses is not listed.
3. **Given** a declared local class that reuses the catalog's values as table names and is
   marked excluded, **When** the workspace is indexed, **Then** nothing in that class contributes
   a read, write or reference.
4. **Given** a declaration that names a catalog or class that no member defines, **When** the
   workspace is indexed, **Then** index status reports the unmatched declaration. The rest still
   indexes.

---

### User Story 3 - What data does this code touch? (Priority: P2)

An agent looks at a symbol and wants to know which containers it reads and writes. That includes
containers reached through other methods of the same class or library that the symbol calls
directly (a helper that calls another helper that queries the container).

**Why this priority**: It answers the reverse question, which matters when reviewing a change to
a service. It builds on the same recognition as Story 1.

**Independent Test**: Ask about a library helper that reaches a container only through another
helper of its class. The container is listed, labelled inferred.

**Acceptance Scenarios**:

1. **Given** a library helper that passes a catalog member to an access method, **When** the
   agent asks about that helper, **Then** the container is listed with direction and trust
   extracted.
2. **Given** a library helper that only calls another helper of the same class, which queries a
   container, **When** the agent asks about the first helper, **Then** the container is listed as
   a read, labelled inferred, naming the helper it goes through.
3. **Given** a function that obtains a container object for a catalog member, keeps it in a local
   variable and later calls an SDK write method on it, **When** the agent asks about that
   function, **Then** the container is listed as a write.

---

### User Story 4 - What containers does this workspace have? (Priority: P3)

An agent or architect asks for an overview of the containers the workspace knows. The answer is
grouped by database, with how many readers and writers each container has and which repositories
they are in.

**Why this priority**: Useful for orientation and for spotting containers with many writers. It
reuses the data from Stories 1 to 3.

**Independent Test**: List the fixture's containers and check the per-database grouping and the
reader, writer and repository counts against the seeded access.

**Acceptance Scenarios**:

1. **Given** the indexed fixture, **When** the agent asks for the workspace's containers, **Then**
   each container appears once under its database. The response gives reader and writer counts
   and the repositories involved.

### Edge Cases

- **A literal with no known database.** A direct SDK call names a container with a literal, and
  no declared access class tells which database it is in. The access is labelled ambiguous, with
  one line per database declared for that store kind, up to 5. With more than 5, or with none,
  the container is recorded once under an "unknown database" and labelled ambiguous. (Source
  alone cannot tell which database holds which name, so every declared database of the kind is
  a candidate.)
- **A reference that is not an access.** A catalog member is used without reaching an access
  method or a container object, for example stored in a list, or passed to a method that is not
  declared. It is shown as a reference with unknown direction. Uses inside the catalog's own
  definitions (its own dictionaries of partition keys or indexes) are not shown.
- **A method that touches no data.** An access method is declared as accessing nothing (for
  example, one that computes a partition key). Passing a container to it produces nothing.
- **A container passed in as a parameter.** A function receives the container as a parameter
  and is not itself a declared access method. Its access is not attributed to any specific
  container in this feature, and nothing is guessed.
- **Code outside any symbol.** A container is used in module-level code. The access is attributed
  to the file.
- **A catalog in another repository.** The catalog lives in one repository and a consumer in
  another names its member directly. The consumer's access resolves to the catalog's value. If
  the catalog's repository is not indexed, or is not in the workspace, the access is reported as
  unresolved, naming the catalog member. It is never dropped silently.
- **A catalog value changes.** The catalog's repository is re-indexed alone after a value
  changes. Consumers in other repositories reflect the new value without being re-indexed.
- **One function, several containers.** Each access is listed.
- **A synced or vendored copy of the library inside a consumer repository.** It would duplicate
  catalogs and helpers. The workspace configuration can exclude such paths, and they are not
  counted twice.
- **A partial declaration.** Some access methods are declared and others are not. Undeclared
  methods produce references with unknown direction, never guessed reads or writes.

## Requirements *(mandatory)*

### Functional Requirements

**Recognition:**

- **FR-001**: The system MUST identify a data container by store kind, database and stored name
  (the catalog value), so that same-named containers in different databases are distinct.
- **FR-002**: The system MUST let a workspace declare, in its own configuration:
  - catalogs (a string enumeration or a class of string constants), with their language and
    store kind;
  - access classes, with the database each instance uses and any inner instances bound to
    another class;
  - access methods, with which argument is the container and whether the method reads, writes,
    does both, or accesses nothing;
  - SDK methods on a container object, with their direction;
  - ways to obtain a container object;
  - excluded classes, modules and paths.
- **FR-003**: The system MUST ship default SDK method directions for Azure Cosmos DB's Python and
  .NET SDKs, overridable by the declaration. Store kind is a declared value, not a fixed list: a
  store without built-in defaults is recognised from its declared SDK methods and ways to obtain
  a container object.
- **FR-004**: The system MUST recognise an access when a catalog member reaches a declared access
  method directly as the declared container argument.
- **FR-005**: The system MUST recognise an access when code obtains a container object for a
  catalog member and calls an SDK read or write method on it. This includes calls through a local
  variable within the same function.
- **FR-006**: The system MUST recognise a direct SDK call that names a container with a literal,
  and MUST label it ambiguous when the database cannot be determined (see Edge Cases).
- **FR-007**: The system MUST record a use of a catalog member that matches none of FR-004 to
  FR-006 as a reference with unknown direction. It MUST NOT record uses inside the catalog's own
  definitions, inside excluded classes, modules or paths, or in calls to methods declared as
  accessing nothing.
- **FR-008**: The system MUST attribute a helper's container access to the methods of the same
  class or library that call it, up to 3 hops from the method that touches the container,
  labelled inferred. It MUST NOT attribute across repositories in this feature.
- **FR-009**: The system MUST attribute an access in module-level code to its file.
- **FR-010**: The system MUST recognise nothing when the workspace declares nothing. Indexing a
  workspace without a declaration MUST behave as before.

**Answers:**

- **FR-011**: Users MUST be able to ask, for one container, every reader and every writer in the
  workspace, across all member repositories. Each line MUST carry repository, symbol (or file),
  file and line, direction (read, write, both, or reference) and trust (extracted, inferred or
  ambiguous). An inferred line MUST name the helper it goes through. Readers and writers MUST be
  listed apart from references with unknown direction, which form their own group. Lines MUST be
  grouped by repository and ordered by file and line, capped at 200. The response MUST always give
  per-repository reader, writer and reference counts and say whether it was truncated.
- **FR-012**: Asking about a container name that exists in more than one database without naming
  the database MUST answer ambiguous and list the candidates with their databases, without
  merging them.
- **FR-013**: Users MUST be able to ask, for one symbol, the containers it reads and writes,
  together with the relationships the symbol context already gives.
- **FR-014**: Users MUST be able to list the workspace's containers grouped by database. Each
  container MUST show its reader, writer and reference counts, with references never counted as
  readers or writers, and the repositories involved.
- **FR-015**: The same container question MUST answer for SQL tables already indexed from
  migrations, with the readers and writers recorded today.

**Workspace behaviour:**

- **FR-016**: A catalog, the access classes and the code that uses them MAY live in different
  member repositories. A consumer's direct use of another repository's catalog member MUST
  resolve to that catalog's value.
- **FR-017**: Re-indexing one member repository MUST NOT require re-indexing the others for
  answers to stay correct, including after a catalog value changes.
- **FR-018**: An access whose catalog member cannot be resolved (its repository is not indexed or
  not in the workspace) MUST be reported as unresolved and MUST NOT be dropped silently.
- **FR-019**: Index status MUST report declarations that match nothing in the workspace, and the
  number of unresolved and ambiguous accesses. A malformed declaration (bad syntax, unknown keys,
  a missing required field) MUST stop the index command before indexing, with an error naming the
  problem.

**Constraints:**

- **FR-020**: The system MUST work from source alone: no database connection, no build, and no
  toolchain on the target. It MUST stay read-only on member repositories and send nothing off
  the machine.
- **FR-021**: The system MUST skip test code, as all indexing does.
- **FR-022**: Declarations MUST live in workspace configuration, not in the tool's shipped
  defaults. Shipped documentation and examples MUST use generic names.
- **FR-023**: Agent-facing changes (tool names, arguments, payload fields, skill text) MUST be
  documented in the same change. Breaking changes are allowed before v1.

### Key Entities

- **Data container**: a named collection of records in a database, for example a document
  container or a SQL table. Identified by store kind, database and stored name.
- **Database**: a named database of one store kind, holding containers.
- **Catalog**: a source definition that names containers, either a string enumeration or a class
  of string constants, with one member per container. The member's value is the container's
  stored name.
- **Access class**: a data-access class bound per instance to one database. It may hold inner
  instances bound to other databases.
- **Access method**: a method of an access class that takes a container, with a declared
  direction (read, write, both, or none).
- **Data access**: a relationship from a symbol (or a file, for module-level code) to a data
  container. It has a direction (read, write, or unknown for a reference), a trust label, and
  for inferred access the helper it goes through.
- **Data declaration**: the workspace's configuration that names catalogs, access classes,
  access methods, SDK method directions and exclusions.

## Success Criteria *(mandatory)*

### Measurable Outcomes

- **SC-001**: On the synthetic fixture workspace, asking about the `users` container returns 100%
  of the seeded accesses and nothing else:
  - the library helpers, both direct and through a helper;
  - the Python direct reader, both through an access method and through a container object;
  - the C# reader and writer;
  - the literal SDK call.

  Each has the expected direction and trust.
- **SC-002**: On the fixture, the excluded local class, the catalog's own definition
  dictionaries and the non-access method contribute zero lines. The second database's
  same-named container is never merged with the first.
- **SC-007**: On the fixture, an access through an SDK method that only the declaration names (no
  built-in default, a second store kind) is listed with its declared direction.
- **SC-003**: An agent gets the full reader and writer list for a container across all members in
  one request.
- **SC-004**: Re-indexing only the repository that defines a catalog, after changing one of its
  values, changes the answers for consumers in other repositories with no other re-indexing.
- **SC-005**: A workspace without a data declaration indexes in the same time as before, within
  normal run-to-run variation. A workspace with a declaration takes at most 15% longer to index
  than without one.
- **SC-006**: The readers and writers of SQL tables that existing workspaces get today are
  unchanged.

## Assumptions

- Built-in SDK defaults cover Azure Cosmos DB through its Python and .NET SDKs. Other stores work
  through declared SDK methods; built-in defaults for them come later.
- Relational databases (for example PostgreSQL) are usually reached through SQL strings or an ORM
  rather than a catalog and wrapper. Recognising those from C# and Python is the follow-up with
  the highest priority after this feature; the data-container model is shared with SQL tables so
  that it plugs in without a new node type.
- Teams are willing to write a short declaration per workspace. Inferring catalogs or access
  methods from naming alone is out of scope, because it would guess.
- Most code that names a container does so through a catalog member or a literal. A container
  passed through parameters, collections or loops is not attributed in this feature.
- Helper-to-helper attribution stays within one class or library (one project of one
  repository), up to 3 hops. That covers helpers that delegate once or twice.
- Workspaces and members behave as defined in spec 002. Exact symbol resolution and the
  `ambiguous` answer follow the exact-symbol-resolution design (2026-11-30).
- Before v1, agent-facing contracts may change incompatibly, with the docs and skill updated in
  the same change.

### Out of Scope

- Callers in one repository that reach a container only by calling a shared library's helper
  defined in another repository (the next feature).
- HTTP/REST, gRPC, queues and generated clients between services.
- TypeScript and JavaScript code.
- SQL and ORM access from C# or Python; blob storage, caches and other stores.
- Reading API contracts from design documents.
- Inferring data access without declarations.
