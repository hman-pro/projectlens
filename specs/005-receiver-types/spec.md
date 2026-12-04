# Feature Specification: Receiver Types from Declarations

**Feature Branch**: `005-receiver-types`

**Created**: 2026-12-04

**Status**: Draft

**Input**: User description: "Receiver types from declarations (C# and Python). Type the receiver of a C# or Python call from what the source declares, so the call resolves to the declared type's method instead of being matched by name across the project. This improves in-project call edges (spec 001) and spec 004's cross-repository data-consumer links with one mechanism. Interface dispatch, return types and chains through a second library are later features. (Full text: the feature request; summarized in the sections below.)"

## Context

For C# and Python, ProjectLens resolves a call such as `db.save()` from syntax alone. Today it
knows the type of `db` only when `db` is built by a constructor in view (`db = Db()`,
`var db = new Db()`) or carries a union annotation (`db: A | B`), and it uses that type for a
call edge only when `db` may hold two or more types. Every other receiver is matched by name: the
call becomes an edge to whichever `save` methods the project's narrowing steps find (same file,
same module, imports, then the whole project). When a library type or a second project type also
has `save`, the edge is wrong or ambiguous, and agents asking "who calls this method?" get the
wrong callers.

What the source declares is not used at all. A Python parameter or attribute annotated with a
single type (`def f(db: Db)`, `self.db: Db`, a class-body `db: Db`), a C# parameter type, and a
C# field or property declared without an initial value, such as the dependency-injection field
`private readonly Store _store;` set from a constructor parameter, carry no type. Code written
with annotations and dependency injection, the common style in services, therefore resolves
worst.

Spec 004 links a consumer's call to a helper in another repository of the workspace. It already
uses a constructor-built receiver of a single type ("way 3"), but excludes parameters and
function-local names without a constructor, because untyped receivers produced links on a guess
in a run on a real workspace. Spec 004 names this feature as the one that types them.

This feature gives a receiver the type its declaration states, uses that type for one bound type
as for several, and feeds the same types to spec 004's links. It keeps spec 001's rule: an edge
is inferred or ambiguous, never guessed. Where typing would lose an answer that is right today
(a receiver declared as an interface, whose method has no body until spec 006 adds dispatch to
the implementation), today's answer is kept.

## Clarifications

### Session 2026-12-04 (brainstorm, before specification)

- Q: How is the feature built: one shared typing of receivers for edges and links, a separate
  per-function type table, or edges only? → A: One shared typing, extending the receiver bindings
  spec 004 introduced. Edges and links never disagree about a receiver's type.
- Q: Does a receiver built by a single constructor (`x = Foo(); x.save()`) also get a typed
  in-project edge, or only declared receivers? → A: Both. Spec 004 already types such receivers
  for links and left in-project typing to this feature.
- Q: What happens to a receiver whose declared type is outside the project? → A: No in-project
  edge, unless a project type names that outside type in its base list: it may then be an
  interface or abstract base implemented in this project, and the call keeps today's answer
  until spec 006. (The resolver works per project and cannot see an outside type's kind.)
- Q: What does "today's answer" mean for links on an interface-typed receiver? → A: Exactly
  today's row: way 5 for a field, a module-level name or an imported name; nothing for a
  parameter or a function-local name (spec 004 FR-003 is unchanged for them).
- Q: Are builtin and collection types (`string`, `str`, `List<User>`, `list[User]`) types? → A:
  Yes, outside the project: a call on such a receiver gives no in-project edge. Elements of a
  collection stay untyped.
- Q: Are Python module-level annotated names (`db: Db = make_db()`) in scope? → A: Yes. For
  spec 004 they become a typed way in instead of way 5.

### Session 2026-12-04 (clarify)

- Q: When a name has both a declared type and constructor values (`IStore s = new SqlStore();`,
  `db: Base = Derived()`), which type does a call on it use? → A: The constructor types, when
  every value the name may hold is a constructor (or literal) of a known type: they are more
  precise, and it is what spec 004 already uses, so no link changes. The declared type is used
  when the name has no value, or any value of unknown type.
- Q: Does typing follow a chain of attributes (`self.repo.session.query()`), typing `session`
  from the declaration in `repo`'s type? → A: No. The receiver must be a name, `self.x` /
  `this.x`, or a C# field by its bare name, as in spec 004; a longer chain stays untyped, as
  today. Chains are a follow-on.
- Q: How does a maintainer see what typing changed on a real workspace, without a new
  agent-facing field? → A: Indexing logs, per project, how many calls resolved through a type,
  how many typed calls had no edge because the type is outside the project, and how many kept
  today's answer under FR-008. The log is diagnostic, not a contract.
- Q: Should the diagnostic log also size what typing leaves unresolved? (asked after the owner's
  review of LLM-assisted resolution) → A: Yes. It also counts calls still resolved by name because
  the receiver is untyped, and calls left with no edge; that residue decides whether a later
  model-assisted stage is worth building.

## User Scenarios & Testing *(mandatory)*

### User Story 1 - Callers that receive an object as a parameter or field are found (Priority: P1)

An agent asks who calls `UserStore.save` before changing it. In the project, services receive a
`UserStore` as a constructor or method parameter, keep it in a declared field, and call
`self.store.save(...)` or `_store.Save(...)`. The answer lists those services as callers of
`UserStore.save`, and does not list them as callers of an unrelated `AuditLog.save`.

**Why this priority**: "Who calls this?" is the core question ProjectLens answers, and code
written with annotations and dependency injection is where it is most often wrong today.

**Independent Test**: Index a synthetic project in each language where two types define a method
of the same name and callers reach each one through a typed parameter, a typed local, a declared
field, a property and a constructor-built local. Each caller's edge goes to the declared type's
method only.

**Acceptance Scenarios**:

1. **Given** a Python function `def run(store: UserStore): store.save(u)` and a second class
   `AuditLog` with a method `save`, **When** the project is indexed, **Then** `run` has one
   inferred edge to `UserStore.save` and none to `AuditLog.save`.
2. **Given** a C# class with `private readonly UserStore _store;` assigned from a constructor
   parameter, and a method calling `_store.Save(u)`, **When** indexed, **Then** the method has an
   inferred edge to `UserStore.Save`.
3. **Given** a receiver declared as a type whose method `save` is inherited from a project base
   class, **When** indexed, **Then** the edge goes to the base class's `save`.
4. **Given** `x = UserStore()` followed by `x.save(u)` in one function, **When** indexed,
   **Then** the edge goes to `UserStore.save` even when other project types define `save`.
5. **Given** a C# 12 class with a primary constructor `class Sync(UserStore store)` and a member
   calling `store.Save(u)`, **When** indexed, **Then** the member has an edge to
   `UserStore.Save`.

---

### User Story 2 - A call on an outside type is not attached to a project method (Priority: P1)

An agent asks who calls the project's `Formatter.info`. A service declares
`def handle(log: logging.Logger)` and calls `log.info(...)`. Today the name match may list the
service as a caller of `Formatter.info`. With this feature it does not: the receiver's type is
outside the project, so the call has no in-project edge.

**Why this priority**: A wrong caller misleads an agent's impact analysis more than a missing
one; removing guessed edges is half of the feature's value.

**Independent Test**: Index a project with calls on receivers declared as library, builtin and
collection types whose method names match project methods. None of those calls has an edge.

**Acceptance Scenarios**:

1. **Given** `log: logging.Logger` and a project method named `info`, **When** indexed, **Then**
   `log.info()` has no edge.
2. **Given** C# `string s` and a project method named `Trim`, **When** indexed, **Then**
   `s.Trim()` has no edge.
3. **Given** a declared type name imported from a library (`from lib import Session`) and a
   project class also named `Session`, **When** indexed, **Then** a call on the receiver does not
   resolve to the project class's method.
4. **Given** a receiver declared as `IRepo`, an interface from another project, and a project
   class `SqlRepo : IRepo` with a method `Save`, **When** indexed, **Then** `repo.Save()` keeps
   the edge it gets today.

---

### User Story 3 - Services that pass a library object around are listed as data consumers (Priority: P2)

An agent asks which code reads a shared data container. A service receives a library's
`UserStore` as a parameter, or keeps it in a declared field, and calls a helper that queries the
container. Today spec 004 does not list the service, because parameters are not a way in. With
this feature the service is listed, with the helper and the container.

**Why this priority**: It extends spec 004's answers to the common way services hold a library
object, but depends on the typing in Story 1.

**Independent Test**: Extend spec 004's synthetic workspace with consumers that reach a library
helper through a typed parameter, a typed local, a declared field and an annotated module-level
name. Each is listed for the right container, direction and helper; a consumer calling through an
untyped parameter is not listed.

**Acceptance Scenarios**:

1. **Given** a consumer `def sync(store: UserStore): store.find_user(i)` where the library's
   `UserStore.find_user` reads container `users`, **When** the workspace is indexed, **Then** the
   container answer for `users` lists `sync` as a reader through `UserStore.find_user`.
2. **Given** a C# consumer with a field `private readonly UserStore _store;` calling
   `_store.FindUser(i)`, **When** indexed, **Then** it is listed as a reader of `users`.
3. **Given** a consumer calling `store.find_user(i)` on a parameter without an annotation,
   **When** indexed, **Then** it is neither listed nor counted as unresolved (as today).
4. **Given** a C# consumer with a field of an interface type from the library, **When** indexed,
   **Then** its answer is the same as before this feature.

### Edge Cases

- A name declared with a type and also assigned an untyped value (`db: Db = make()`, then
  `db = other()`): the declared type stands; the untyped value does not make the name untyped.
- A field assigned through another object (`obj.db = x`) when the field is declared: the
  declaration stands. When it is not declared, the field stays untyped, as today.
- A field declared in a base type and redeclared with another type in a subtype: the receiver is
  bound to both types, giving an edge per type's method (ambiguous when there are several).
- A declared type that is a type parameter (`T`), `object`, `dynamic`, `Any` or `type[T]`: the
  receiver is untyped and resolves as today.
- A declared type with generic arguments (`Repo<User>`), nullable (`T?`, `Optional[T]`,
  `T | None`) or a quoted forward reference (`"T"`): the type is `Repo` / `T`.
- A union annotation (`A | B`): bound to each member, as today.
- A declared name whose every value is a constructor (`IStore s = new SqlStore();`): typed by the
  constructor (`SqlStore`), not the declaration (FR-004).
- A chain of attributes (`self.repo.session.query()`): untyped, as today (FR-012).
- A declared type whose method of that name is not found in the type or its project bases: no
  edge, never a fallback to name matching.
- A receiver typed as an interface or abstract type of the project, or whose method is abstract:
  today's answer (rule FR-008).
- A Python capitalised call naming a project function (a factory) rather than a class: the
  receiver is untyped.
- A local parameter or name shadowing a field or module-level name: the innermost binding's type
  wins, as names already shadow today.
- A file with syntax errors: declarations in the parsed parts are used; skipped parts give no
  type.

## Requirements *(mandatory)*

### Functional Requirements

- **FR-001**: A Python receiver MUST take its type from: a parameter annotation; an annotated
  local (`x: T` or `x: T = v`); an annotated module-level name; a class-body annotation; an
  annotated attribute in a method (`self.x: T`, `self.x: T = v`); and, for a field assigned a
  parameter (`self.x = p`), the parameter's annotation.
- **FR-002**: A C# receiver MUST take its type from: a parameter type (methods, constructors,
  lambdas with explicit parameter types, and primary constructors, whose parameters are visible
  in every member of the type); a typed local (`T x = ...`, `T x;`); a field or property type,
  with or without an initial value; and, for a field or property assigned a parameter, the
  parameter's type.
- **FR-003**: Type names MUST be read in these forms: a simple or qualified name; generic
  arguments dropped; C# nullable `T?`; Python `Optional[T]`, `T | None` and a quoted forward
  reference. `object`, `dynamic`, `Any`, `type[T]` / `Type[T]`, `var` without a constructor value
  and type parameters MUST leave the receiver untyped. Builtin types, arrays and collection types
  MUST count as types outside the project.
- **FR-004**: A declared type MUST bound every value the name may hold: an untyped assignment to
  the name, or an assignment through another object to a declared field, MUST NOT make it
  untyped. Several declarations of one name bind it to each declared type. When every value the
  name may hold is a constructor or literal of a known type, those types MUST be used instead of
  the declared type (they are more precise, and spec 004 already uses them).
- **FR-005**: A call on a receiver bound to one type (declared, or built by a single constructor)
  MUST resolve to that type's method of the call's name, searching its project bases nearest
  first, exactly as a receiver bound to several types does today. One target gives an inferred
  edge, several an ambiguous edge, more than the ambiguity cap none. A type without such a method
  in its project hierarchy gives no edge.
- **FR-006**: A call on a receiver whose type is outside the project MUST give no in-project
  edge, except as FR-008 states. A declared type name bound by an import or using MUST resolve
  through that import and never to a same-named project type.
- **FR-007**: Spec 004's links MUST use the same types: a parameter, a function-local name or a
  module-level name whose declared type comes from another project of the workspace is a typed
  way in (way 3), and a declared field with such a type is way 3 instead of way 5. A parameter or
  function-local name without a declared type or constructor value stays excluded (spec 004
  FR-003).
- **FR-008**: A receiver MUST keep today's answer, both its in-project edges and its link row,
  when its declared type is a project interface, when the type's method of that name is abstract
  (C# `abstract` or interface member; Python `@abstractmethod`, or a method without a body in a
  `Protocol` or abstract base class), when its type is outside the project but named in a
  project type's base list, or, in C#, when its type is outside the project or lacks the method
  and every candidate today is an extension method. Today's link row is way 5 for a field, a module-level name or an
  imported name, and nothing for a parameter or function-local name.
- **FR-009**: A receiver with neither a declared type nor a constructor value MUST resolve
  exactly as before this feature. Go resolution MUST NOT change.
- **FR-010**: Edges MUST keep their existing trust labels: provenance `syntax`, confidence class
  `inferred` or `ambiguous`, and the existing confidence values. No new agent-facing field or
  value is added.
- **FR-011**: Results MUST NOT depend on the order in which files or repositories are indexed.
- **FR-012**: Typing MUST apply to a receiver that is a name, `self.x` / `this.x`, or a C# field
  or property by its bare name. A longer attribute chain (`self.a.b.m()`) MUST stay untyped and
  resolve as today.
- **FR-013**: Indexing MUST log, per project, the number of calls resolved through a type, the
  number of typed calls with no edge because the type is outside the project, the number that
  kept today's answer under FR-008, the number still resolved by name because the receiver is
  untyped, and the number left with no edge. The last two size the work no rule covers yet. The
  log is diagnostic and not an agent-facing contract.

### Key Entities

- **Declared type**: the type a parameter, local, module-level name, field or property states in
  the source, as written, normalised per FR-003, and resolved through the file's imports.
- **Receiver binding**: everything a name may hold, from declarations, constructor values,
  literals and union annotations; it is typed when every value it may hold has a known type or a
  declaration bounds it.
- **Typed receiver**: a receiver whose binding gives one or more types; a call on it resolves
  through those types (FR-005) unless FR-008 keeps today's answer.

## Success Criteria *(mandatory)*

### Measurable Outcomes

- **SC-001**: On a synthetic fixture covering every declaration form of FR-001 and FR-002 in both
  languages, 100% of the seeded typed calls have an edge to the declared type's method (through
  its bases where seeded), and none has an edge to a same-named method of another project type.
- **SC-002**: Every seeded call on a receiver typed outside the project (library, builtin,
  collection) has no in-project edge; before this feature, at least one of them had a wrong one.
- **SC-003**: Spec 004's synthetic workspace, extended with consumers reaching a library helper
  through a typed parameter, a typed local, a declared field and an annotated module-level name,
  lists each with the right container, direction and helper; no consumer calling through an
  untyped parameter is listed.
- **SC-004**: Every answer on the existing spec 001, 003 and 004 fixtures whose receiver has
  neither a declared type nor a single constructor value, and every call covered by FR-008, is
  unchanged. Each answer that changes is listed with its reason in the change's description.
- **SC-005**: Indexing takes at most 10% longer than before this feature on the existing
  generated benchmarks (the syntax benchmark and spec 004's 5 repositories × 500 functions).

## Assumptions

- Python annotations are trusted as the code's intent, as union annotations already are; the code
  is not type-checked.
- A C# receiver's declared type is the static type; a call on it reaching an override in a
  subtype is dispatch, which spec 006 adds.
- Typing uses only what a file and its project declare, through the existing imports and narrowing
  rules; no build, compiler or type checker runs on the target (spec 001).
- The existing ambiguity cap (`resolution.ambiguity_cap`) applies to typed calls.
- A run against a real workspace, kept private and outside the repository, checks that consumer
  answers improve without new wrong links; its results are reported, not committed.

### Out of Scope

- Interface and abstract-base dispatch to the implementation, and inherited library helpers
  (spec 006).
- Return types: typing `db = get_db()` from `def get_db() -> Db` or `Db GetDb()`.
- Element types of collections and generics (`for u in users: u.save()` with
  `users: list[User]`; `T` bound from a generic argument).
- Bindings spec 004 does not collect: cross-project object initializers, `for self.x in` and
  `with ... as self.x`, C# tuple deconstruction into fields, `setattr`, Python `global`
  rebinding. For a declared field, FR-004 already makes most of them harmless.
- Type inference beyond declarations and constructors: flow analysis, `isinstance` and pattern
  narrowing.
- Typing through a chain of attributes (`self.repo.session.query()`).
- Go, whose resolution already uses the compiler's types.
