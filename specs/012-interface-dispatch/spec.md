# Feature Specification: Interface and Abstract-Base Dispatch

**Feature Branch**: `012-interface-dispatch`

**Created**: 2026-12-23

**Status**: Draft

**Input**: User description: "Make a C# or Python call on an interface or abstract method lead to
the code that can run." (Full text: the `docs/tasks.md` row "Interface and abstract-base dispatch,
and inherited library helpers", first half, and the spec input this file summarises.)

## Context

When a C# or Python receiver is declared as an interface, or its method is abstract, ProjectLens
knows the type but does not use it. It matches the method name instead, narrowing by file,
namespace and import before the whole project. The answer is often a set of `ambiguous` edges that
can include unrelated methods. A cross-repository data link stops at the interface method, which
has no body. Code that injects its dependencies, the usual C# style, is therefore missing or
uncertain in the answers to "what calls this?" and "who reads this container?".

Calls edges into interface methods on two public codebases (`main` at 6e0aa7b), by the number of
types in the same project that implement the method:

| Codebase | Calls | One | Several | None |
|---|---|---|---|---|
| eShop | 111 | 75 | 34 | 2 |
| Bitwarden | 2494 | 1111 | 308 | 1075 |

A text scan finds implementations for almost all of the 1075 in other projects of the same
repository, mostly two each. "One" was counted per project and without inherited implementations,
so it does not prove there is only one. How many implementations exist can be judged only over the
whole workspace.

This feature separates two facts. **The call** (which abstract method, on which declared type) is
certain from the caller's source and is stored when a member is indexed. **The dispatch** (which
concrete methods can run) depends on every member, so it is worked out when a tool answers, from
inheritance facts each member stores, and is never stored as a call edge.

### Terms

- **Abstract method**: any interface method (with a default body or not), a C# `abstract` member, or a Python
  abstract member as spec 005 defines it.
- **Declared type**: the type the receiver is declared as at the call; for `self` and `this`, the
  enclosing class.
- **Implementation**: the concrete method that a type below the declared type would run: its own,
  or one it inherits, even from a base that does not itself implement the interface.
- **Dispatched**: reached from a call through an abstract method to an implementation.

## Clarifications

### Session 2026-12-23

Owner rulings:

- Q: Should symbol context list dispatched callers from other projects of the same member? → A: Yes,
  same member only.
- Q: How does a data answer show a call with several implementations? → A: In `unresolved_calls`,
  as spec 004 rules. Reversing that is a later spec.

Answered from the code and earlier specs:

- Q: Does a call on an interface method that has a default body dispatch too? → A: Yes. The type is
  an interface, so another type may replace the body; the body counts as one candidate.
- Q: Does a call on `self` or `this` to an abstract method of the enclosing class dispatch? → A: Yes,
  among the types below the enclosing class. This is the template-method pattern.
- Q: Does the interface method's own symbol context list callers from other projects of the member?
  → A: Yes, as direct callers. Otherwise the implementation would show more callers than the
  interface.
- Q: What does a data answer do with a single implementation that is only `ambiguous` (a `Protocol`,
  an uncertain base, a union receiver)? → A: The same as with several: `unresolved_calls`. Only an
  `inferred` dispatch makes a reader or writer.
- Q: How does an answer treat a member indexed before this feature? → A: Its missing inheritance
  facts prevent "exactly one" in every answer that asks it, and the answer names the member as
  needing a re-index.

## User Scenarios & Testing *(mandatory)*

### User Story 1 - Data consumers behind an interface are listed (Priority: P1)

An agent asks who reads or writes a data container. A service that reaches it only by calling a
method on an injected interface is listed, when that interface has one implementation.

**Why this priority**: It is the reason for the feature: most C# consumers inject interfaces and
are absent from these answers today.

**Independent Test**: Index a synthetic workspace where a service calls `Save` on an injected
`IStore` whose only implementation writes container X, in three layouts: one project, several
projects of one member, and several members. Ask for X in each.

**Acceptance Scenarios**:

1. **Given** interface, implementation and caller in one project, **When** an agent asks for X,
   **Then** the service is listed as a writer, `inferred`, with the interface method it called and
   the implementation that touches X.
2. **Given** the three in different projects of one member, **When** asked, **Then** the same.
3. **Given** the three in different members, **When** asked, **Then** the same, whatever order the
   members were indexed in.
4. **Given** a second implementation is added in any member and only that member is re-indexed,
   **When** asked, **Then** the service is no longer listed as a writer and its call is unresolved.
5. **Given** the service's symbol context, **When** shown, **Then** it lists X.

---

### User Story 2 - Symbol context crosses the interface (Priority: P1)

An agent about to change `SqlStore.Save` asks for its context and sees the callers that reach it
through `IStore.Save`, from every project of the same member. Asked about a caller, it sees the
interface method and the implementations behind it.

**Why this priority**: Without it, an implementation looks as if nobody calls it, and an agent
concludes a change is safe.

**Independent Test**: In the fixture above, ask for the context of the implementation, of the
interface method and of the caller.

**Acceptance Scenarios**:

1. **Given** callers of `IStore.Save` in the interface's project and in another project of the
   same member, **When** an agent asks about `SqlStore.Save`, **Then** both are listed as callers,
   marked as dispatched, naming `IStore.Save`.
2. **Given** a caller that also calls `SqlStore.Save` directly, **When** asked, **Then** it is
   listed once, as a direct caller.
3. **Given** a method that calls `IStore.Save`, **When** asked, **Then** its callees include
   `IStore.Save` and, marked as dispatched, the implementations.
4. **Given** an unrelated class with a method named `Save`, **When** asked about it, **Then** no
   caller of `IStore.Save` is listed.
5. **Given** a workspace with no data declaration, **When** asked, **Then** the answers are the
   same.
6. **Given** a caller in another member, **When** asked about `SqlStore.Save`, **Then** that caller
   is not listed, and the documentation says so.

---

### User Story 3 - Several implementations are shown, never guessed (Priority: P2)

When an interface has several implementations, the agent sees each one as a possibility and never
reads a guess as a fact.

**Why this priority**: Several implementations are common (one per database engine, decorators),
and a wrong certain answer is worse than an uncertain one.

**Independent Test**: Fixtures with two implementations, with more than the ambiguity cap, and with
one implementation plus an unresolved base that may be another.

**Acceptance Scenarios**:

1. **Given** two implementations, **When** an agent asks for the caller's context, **Then** both
   are listed as `ambiguous`; the same holds for the caller on each implementation's context.
2. **Given** two implementations of which at least one touches X, **When** asked for X, **Then**
   the call is in `unresolved_calls` with its candidate count, not among readers or writers.
3. **Given** more implementations than the cap (default 5), **When** asked for the caller's
   context, **Then** the interface method is shown with the number of implementations, and none is
   listed or followed.
4. **Given** one implementation and a type whose base may be the interface but is not resolved for
   certain, **When** asked, **Then** the implementation is `ambiguous`.
5. **Given** `IUserStore` that inherits `Create` from `IStore`, and many other interfaces that do
   too, **When** a caller invokes `Create` on an `IUserStore`, **Then** only implementations of
   `IUserStore` count.

---

### User Story 4 - HTTP caller answers do not get worse (Priority: P1)

An agent that asks who calls an HTTP endpoint gets every caller it got before.

**Why this priority**: HTTP value sets and wrapper callers read the same calls. Losing a call site
would make a value set claim to be complete when it is not, which is a silent wrong answer.

**Independent Test**: The public HTTP benchmark before and after, plus fixtures for an HTTP wrapper
called through its interface and for an implementation inherited from a base.

**Acceptance Scenarios**:

1. **Given** an HTTP wrapper method called only through its interface, **When** an agent asks for
   the endpoint's callers, **Then** every caller listed before is still listed.
2. **Given** a base class method with a path parameter, a subclass that gives an interface this
   method, and a call through the interface, **When** the value set is computed, **Then** it holds
   that call's value or is open.

### Edge Cases

- **Overloads**: an interface with `Save(int)` and `Save(string)` is one target for a call to
  `Save`. An interface that overloads an inherited method keeps the inherited overload in reach.
  Same-named overloads on one type are one implementation. If they touch different containers, a
  data answer treats the call as unresolved, as spec 004 does.
- **Explicit C# implementation** (`void IStore.Save()`) is the implementation for that interface
  only. A public `Save` on the same type is a separate method.
- **Default interface body**: the body is itself a candidate, beside the types that replace it.
- **Abstract class in between**: a class that leaves the method abstract is not an implementation;
  the search continues below it.
- **Decorators**: a class that implements the interface and calls it is one of the implementations,
  and the cycle ends.
- **Python `Protocol`** with one declared implementation is `ambiguous`, because classes match it
  without naming it. An abstract base class with one is `inferred`.
- **Union receivers** (`SqlStore | Store`): dispatch covers the abstract types, and all results are
  `ambiguous`.
- **Guessed bases**: a base found only by its name anywhere in the project never makes an
  implementation by itself; it prevents "exactly one".
- **Template method**: `this.Step()` in an abstract class dispatches among the types below that
  class.
- **Extension methods** on an interface receiver keep today's answer.
- **Third-party interface** that no member defines: today's answer stays.
- **Skipped member**: it is reported as skipped, as today. Labels are judged over the members that
  could be asked.
- **Member indexed before this feature**: see FR-019.
- **Excluded code** (data exclusions) passes nothing on in data answers, as today.

## Requirements *(mandatory)*

### Functional Requirements

**The call**

- **FR-001**: A call whose receiver is declared as an interface or abstract type of the caller's
  project, and whose method is abstract, MUST be recorded as a call to that abstract method, with
  the receiver's declared type. It MUST NOT produce an edge to any other method.
- **FR-002**: Overloads of the abstract method, inherited ones included, MUST count as one target:
  the call is `inferred`, not `ambiguous`, when they are the only candidates.
- **FR-003**: A call on an interface declared in another project of the member MUST be recorded for
  dispatch in every workspace, with or without a data declaration.
- **FR-004**: When the declared type is outside the caller's project but defined in the workspace,
  no answer may present a name-matched local method as `inferred`.
- **FR-005**: Receivers of a concrete type, untyped receivers, extension-method calls and types no
  member defines MUST keep today's MCP answers. Go MUST be unchanged.

**Inheritance facts**

- **FR-006**: Each member MUST store every base reference of its C# and Python types, those that
  leave the project or exceed the ambiguity cap included, with how certain each is.
- **FR-007**: Base references that leave the project MUST follow the same naming, import, `using`
  and re-export rules as outbound calls.

**The dispatch**

- **FR-008**: Dispatch MUST be worked out when a tool answers, over every member that can be asked.
  Its result MUST NOT depend on indexing order.
- **FR-009**: Dispatch MUST consider only types below the call's declared type, following chains of
  interfaces and abstract classes across projects and members, and never across languages.
- **FR-010**: Exactly one implementation, with no uncertain base that could add another, MUST be
  `inferred`. Two to `resolution.ambiguity_cap` MUST each be `ambiguous`. Above the cap, symbol
  context lists and follows none and MUST show the count.

**Symbol context**

- **FR-011**: `get_symbol_context` MUST list dispatched callers and callees at both levels it
  shows, from every project of the same member, each marked as dispatched with the abstract method
  it passed through. The abstract method's own context MUST list its callers from every project of
  the member, as direct callers. A symbol reached both ways is listed once, as direct.
- **FR-012**: Implementations in another member MUST be listed as dispatched callees with their
  member. Callers in another member MUST NOT be listed (spec 004's ruling).

**Data answers**

- **FR-013**: A call that dispatches to exactly one implementation MUST link to the containers that
  implementation reaches, in `get_data_context` and in the caller's `get_symbol_context`.
- **FR-014**: A call whose dispatch is not `inferred`, above the cap included, with at least one
  implementation that reaches the container, MUST be in `unresolved_calls` with its candidate count, never among readers or writers.
- **FR-015**: The call to the abstract method costs one hop of the existing 3-hop budget; the step
  to the implementation costs none.
- **FR-016**: A data line that is correct today MUST remain in the answer.

**Members without inheritance facts**

- **FR-019**: While a member that is asked was indexed before this feature, no dispatch may be
  `inferred`, and the answer MUST name that member as needing a re-index.

**HTTP answers**

- **FR-017**: No HTTP caller listed today may disappear, and no value set may be reported complete
  while it misses a value that a dispatched call passes.

**Contracts**

- **FR-018**: Additions to tool answers MUST be additive. The operations guide, internals guide and
  use-projectlens skill MUST describe dispatch, its labels, the same-member limit on callers, and
  that the `lens` CLI and search routing do not dispatch.

### Key Entities

- **Abstract call**: caller, line, abstract method, declared type of the receiver.
- **Base reference**: a type, the base it names, where that base may be defined, and how certain
  that is.
- **Dispatch**: an abstract call's implementations with their member and certainty. Computed per
  answer, never stored.

## Success Criteria *(mandatory)*

### Measurable Outcomes

- **SC-001**: On eShop and Bitwarden, 100% of the calls FR-001 covers resolve to the declared
  abstract method only, counted per call.
- **SC-002**: The data-consumer fixture lists the consumer in all three layouts, for every indexing
  order.
- **SC-003**: In a blind random sample of 50 dispatched calls per codebase, drawn from all calls
  with at least one implementation, no `inferred` dispatch is wrong or has a second implementation
  in the workspace, checked by reading the code. A codebase with fewer than 50 is checked in full.
- **SC-004**: For 10 Bitwarden repository interfaces with one implementation per database engine,
  a caller in the interface's project shows both implementations, and each implementation's context
  shows that caller.
- **SC-005**: The public HTTP benchmark's coverage does not fall and its wrong matches do not rise.
- **SC-006**: Median and 95th-percentile answer times stay within 1.5 times today's: symbol context
  on Bitwarden, and data context on spec 004's generated workspace.
- **SC-007**: Every data line in the existing data-access and cross-repository fixtures is still
  given, except lines that rested on a name match with several implementations; each exception is
  listed with its reason.

## Out of Scope

Each is, or becomes, a `docs/tasks.md` row:

- `self` / `this` in a subclass of a library class reaching the inherited helper.
- Overrides of a concrete virtual method.
- Choosing one implementation from dependency-injection registration.
- Callers in another member in `get_symbol_context`.
- Listing a call with several implementations as an `ambiguous` reader or writer. This reverses a
  spec 004 rule and needs a ranking change.
- Implementations of interfaces no member defines.
- Matching generic arguments: a call on `IHandler<OrderPaid>` counts every `IHandler`
  implementation, which usually exceeds the cap.

## Assumptions

- A full re-index of existing workspaces is acceptable before v1.
- Test code is not indexed, so test doubles do not count as implementations.
- Specs 004 (cross-repository links) and 005 (receiver types) provide the lookup rules this feature
  builds on.
- Fixtures and documentation are synthetic and generic; the public codebases are used only for
  measurement.
