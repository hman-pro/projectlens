# Feature Specification: SQL Tables Through Generic Base Classes

**Feature Branch**: `015-efcore-generic-bases`

**Created**: 2026-12-24

**Status**: Draft

**Input**: User description: "Show which C# code reads and writes a SQL table when it reaches the table
through a generic base class." (Full text: the `docs/tasks.md` row "EF Core tables through generic base
repositories", and the spec input this file summarises.)

## Context

Many EF Core codebases write their data access once, in a generic class (`Repository<T>`), and derive
one class per entity from it (`OrderRepository : Repository<Order>`).
[Spec 014](../014-efcore-model-tables/spec.md) attaches no access whose entity is a type parameter and
counts it as `generic_entity`. An agent about to change the orders table therefore misses:

1. functions of `OrderRepository` that use the set they inherit (`Table.Where(...)`), and
2. the base's own methods (`Repository.DeleteAsync`), which run against the orders table on behalf of
   `OrderRepository`.

A table reached only this way shows no readers or writers at all. After this feature the answer for the
orders table holds both:

```text
read   OrderRepository.GetByNumber   inferred
write  Repository.DeleteAsync        inferred   for OrderRepository
```

Everything not said here is as in spec 014: tables, directions, loaded rows, trust classes, answers.

### Terms

- **Generic base**: a generic class of the member, whatever its name, whose code reaches a set of an
  entity that is one of its type parameters.
- **Closing class**: for one access in a generic base, the first class down an inheritance chain in
  which the type parameter that is the access's entity becomes a concrete type. Generic classes may lie
  in between (`OrderRepository : AuditedRepository<Order>`, `AuditedRepository<T> : Repository<T>`). A
  class that fixes only another parameter (`GuidRepository<T> : Repository<T, Guid>`) is not one, and
  neither is a class derived from a closing class.
- **Base function**: a function of a generic base that makes an access to the entity of a type
  parameter.
- **Set**, **context**, **entity**, **loaded row**, **unattached access**: as in spec 014.

## Clarifications

### Session 2026-12-24

Owner rulings:

- Q: What is listed for a table that is reached through a generic base? → A: The functions of the closing
  classes, and the base functions with the closing classes they serve. Only the former would leave
  tables without a writer. Callers outside (`_orders.DeleteAsync(order)`) are not listed: a table answer
  says what touches the table, the call graph says who calls that.

Answered from the code, earlier specs and a trial run on public code:

- Q: How is the entity known when a subclass hands the base its set (`: base(db => db.Orders)`)? → A: From
  the type argument alone. It says the same, and it works for every way a base gets its set.
- Q: Does an override hide the base function? → A: Only when nothing on the way calls it through `base`.
  Overriding `DeleteAsync` as a soft delete and calling `base.DeleteAsync` from a purge method keeps it a
  writer.
- Q: Is a base function that serves 50 tables `ambiguous`? → A: No. It accesses all of them, each on
  behalf of a named class. `ambiguous` means that one of several is right.
- Q: Is `OrderRepository.Archive`, which calls the inherited `DeleteAsync`, a writer? → A: No, it is a
  caller. The base function is listed, and its callers are in the call graph.
- Q: Do lines that exist today stay the same? → A: Every access found today stays as it is. A line can
  gain a direction, when a function reads through the inherited set and writes in a way already seen.
- Q: Does a closed base still count as a gap? → A: Yes, when it can also be used without a subclass, that
  is, when it is not abstract. In SimplCommerce 5 classes close the base while about 70 entities use it
  directly as `IRepository<X>`; a count of 0 would hide those.
- Q: Is a base constructor that stores the set (`DbSet = context.Set<T>()`) a use of every table? → A: No.
  Whatever uses the stored set is listed itself. As a `reference`, a possible writer, it would only add
  noise to every table.
- Q: What is a base function that hands out its set (`IQueryable<T> Query() => DbSet`)? → A: A
  `reference`, as in spec 014: its callers may do anything with it, and following them is out of scope.
- Q: How many tables may the context of a base function list? → A: 200, the limit `get_data_context` has
  for its lines.

## User Scenarios & Testing *(mandatory)*

### User Story 1 - Functions that use the set they inherit (Priority: P1)

An agent asks who reads and writes the orders table. The answer lists the functions of
`OrderRepository` that query or change the set their generic base gives them.

**Why this priority**: These are hand-written, entity-specific queries, the code most likely to break
with the table.

**Independent Test**: A synthetic project with a generic base and two closing classes whose functions
read, write and change loaded rows through the inherited set. Ask for each table.

**Acceptance Scenarios**:

1. **Given** `OrderRepository : Repository<Order>` and a base with `protected DbSet<T> Table`, **When** a
   function of `OrderRepository` runs `Table.Where(...).ToListAsync()` and an agent asks for the orders
   table, **Then** that function is a reader, `inferred`.
2. **Given** a base that gets its set as a delegate from its subclass's constructor, or calls `Set<T>()`,
   **Then** the answer is the same.
3. **Given** a function that loads an order through the inherited set and changes a property, **Then** it
   is listed as reader and writer.
4. **Given** a generic class between the base and `OrderRepository`, or a class derived from
   `OrderRepository`, **Then** functions of either concrete class are attached to the orders table.
5. **Given** a class that is no subclass and uses the public set of a repository it holds, **Then** it is
   not listed, and the access is counted as unattached.

---

### User Story 2 - The base's own functions (Priority: P1)

An agent asks for the orders table and sees that `Repository.DeleteAsync` deletes from it on behalf of
`OrderRepository`. For a table whose repository has no code of its own, these are the only lines.

**Why this priority**: Without it, tables with ordinary create, update and delete paths look as if
nothing writes them.

**Independent Test**: The same project with one closing class that is empty, one that overrides a base
function without calling it, one that overrides and calls it, and one that calls it from elsewhere.

**Acceptance Scenarios**:

1. **Given** `CustomerRepository : Repository<Customer>` with an empty body, **When** asked for the
   customers table, **Then** the base functions are its readers and writers, each naming
   `CustomerRepository`.
2. **Given** `OrderRepository` overrides `DeleteAsync` and nothing in it calls `base.DeleteAsync`, **When**
   asked for the orders table, **Then** the base's `DeleteAsync` is not listed for `OrderRepository`.
3. **Given** the override, or any other function of `OrderRepository`, calls `base.DeleteAsync`, **Then**
   the base's `DeleteAsync` is listed.
4. **Given** two closing classes for one entity, **Then** the base function is one line that names both.
5. **Given** a service that calls `orders.DeleteAsync(order)`, directly or through an interface, **Then**
   the service is in no answer a reader or writer of the table.

---

### User Story 3 - What a function of the base touches (Priority: P2)

An agent about to change `Repository.DeleteAsync` asks for its context and sees every table it touches
and the class behind each.

**Why this priority**: It shows how far a change to the base reaches. The data is the same as in story 2.

**Independent Test**: Ask for the context of one base function with several closing classes, and of one
with more tables than an answer lists.

**Acceptance Scenarios**:

1. **Given** a base function that serves three closing classes, **When** its context is shown, **Then** the
   three tables are listed with direction and closing class.
2. **Given** more tables than the limit, **Then** the list is cut and the full number is shown.

---

### User Story 4 - What is still missing is visible (Priority: P3)

An agent or operator reads the index status and sees how many accesses through generic code are still
unattached.

**Why this priority**: Generic bases can be used without a subclass, which this feature does not cover.

**Independent Test**: A generic base that no class closes, a closed one that is not abstract, a generic
method, and a closing class whose type is no entity.

**Acceptance Scenarios**:

1. **Given** a generic base no class closes, **When** status is shown, **Then** its accesses count as
   `generic_entity`.
2. **Given** an abstract base that a class closes, **Then** its accesses no longer count.
3. **Given** a base that is not abstract, **Then** its accesses still count when a class closes it, and are
   listed for that class all the same.
4. **Given** a member indexed before this feature, **Then** it is reported as needing a re-index.

### Edge Cases

- **Several type parameters** (`Repository<TDto, TEntity, TKey>`): only the one that is the access's entity
  matters.
- **Entity fixed first, context later** (`OrderRepository<TContext> : Repository<Order, TContext>`):
  `OrderRepository` is the closing class. While the context is open, it may be any context that maps the
  entity.
- **Closing type that no context maps**: unattached, `unknown_model`.
- **Two closing classes with the same type arguments** and different overrides: each is judged alone.
- **A method hidden with `new`**: the base function still runs for callers that hold the base type, so it
  stays listed.
- **Overloads**: an override replaces only the overload with its parameter types.
- **An override in a class derived from a closing class** removes nothing: the closing class itself still
  uses the base function.
- **A base function that also names a fixed table** (`db.AuditLogs.Add(...)`): that access is listed once,
  as today.
- **Nested or partial closing classes, and closing classes in another project of the member**: as any other
  class.
- **A closing class in test code** closes nothing.

## Requirements *(mandatory)*

### Functional Requirements

**The entity**

- **FR-001**: The entity of an access through a generic base MUST come from the type argument that reaches
  the base through the inheritance chain, however the base gets its set: `Set<T>()`, a `DbSet<T>` member,
  or a set or delegate handed to its constructor. A context that is a type parameter MUST be resolved the
  same way; while it is open, spec 014 FR-015 applies.
- **FR-002**: Any generic class of the member MUST count, whatever its name and in whichever project of the
  member it is.

**Functions of closing classes**

- **FR-003**: In a closing class and in classes derived from it, an access through an inherited member that
  is a set, or gives one (a method returning `DbSet<T>`, a delegate giving one), MUST be an access of the
  function that contains it, with the direction and loaded-row rules of spec 014.
- **FR-004**: A function that calls an inherited function which itself reads or writes MUST NOT become a
  reader or writer by that call, with or without `base` or `this`.

**Functions of the base**

- **FR-005**: Each base function MUST be a reader, writer or reference of the table of every closing class
  it serves, one line per table, and the line MUST name those closing classes. Spec 014's rules decide
  what is an access and its direction, except that storing the set in a member of its own class is no
  access of a base function.
- **FR-006**: A base function MUST serve a closing class unless an override replaces it there. It is
  replaced when a class from the closing class up to the base overrides that overload, and no function of
  those classes calls it through `base`. Calls in functions that are themselves replaced do not count, and
  calls inside a lambda do. Hiding with `new`, and overrides in classes derived from the closing class,
  MUST NOT replace it.
- **FR-007**: The number of closing classes MUST NOT make an access `ambiguous` and MUST NOT count against
  the ambiguity cap.

**Trust and gaps**

- **FR-008**: Every access of this feature MUST be `inferred`, or `ambiguous` when its entity itself has
  several candidate tables.
- **FR-009**: These MUST count as `generic_entity`: accesses in a generic class nothing closes, accesses in
  a generic class that can be used without a subclass (it, or a generic class derived from it that leaves
  the entity open, is not abstract) even when they are also attached for closing classes, accesses whose
  entity is a type parameter of a method, and accesses of code outside the inheritance
  chain through the public set of a generic class. An access whose closing type no context maps is
  `unknown_model`. One place in the source MUST count at most once per reason, however many classes close
  it.
- **FR-010**: Test code MUST give no access and close no generic class.

**Answers**

- **FR-011**: `get_data_context`, `list_data_containers`, `get_symbol_context`, `index_status` and
  `lens status` MUST include these accesses. Changes to their answers MUST be additive.
- **FR-012**: No answer may list the caller of a base function as a reader or writer of its tables, also
  not when the call goes through an interface with one implementation.
- **FR-013**: The accesses found today MUST keep their table, direction and trust. When an answer line
  stands for accesses of both kinds, today's merge rule applies: directions add up and the least trusted
  class shows. Such a line MUST NOT name closing classes; a line whose accesses all come from base
  functions names all of theirs.
- **FR-014**: Closing classes with one simple name MUST be told apart in an answer.
- **FR-015**: The context of a function MUST list at most 200 tables, and MUST show the full number when the
  list is cut.
- **FR-016**: A member indexed before this feature MUST be reported as needing a re-index.
- **FR-017**: The operations guide, internals guide and use-projectlens skill MUST describe these lines and
  the limits in Out of Scope. The skill's advice to search generic repositories by hand MUST be narrowed
  to the cases still not covered.

### Key Entities

- **Closing**: a generic base, the closing class, the entity it fixes, and the base functions that serve it.
- **Entity access**: as in spec 014, and for a base function the closing classes behind it.

## Success Criteria *(mandatory)*

Measured on two public codebases: bitwarden-server (one base that gets its set as a delegate, 52 closing
classes, 67 `generic_entity` accesses today) and SimplCommerce (a base that calls `Set<T>()`, a generic
class in between, 5 closing classes). Lists read from the source are fixed before the feature runs.

### Measurable Outcomes

- **SC-001**: In bitwarden-server's repositories, whose base is abstract, no access counts as
  `generic_entity`. In SimplCommerce the accesses of the base still do.
- **SC-002**: On both codebases, every pair of base function and closing class that the source shows is
  listed under the right table, and no pair that an override replaces.
- **SC-003**: In a blind random sample of 50 new lines, 25 from closing classes and 25 from bases, none has
  a wrong table and at most 1 a wrong direction, checked by reading the code.
- **SC-004**: The 7 functions that change a loaded row and that spec 014 missed (its SC-005) are listed as
  writers.
- **SC-005**: No access found on `main` is missing or changed, on the four codebases of spec 014. Every
  answer line that differs is listed, and FR-013 explains it.
- **SC-006**: Answers of the existing fixtures for Go, Django, dispatch, cross-repository data and declared
  containers are unchanged.
- **SC-007**: A full code index of bitwarden-server takes at most 5% longer than on `main`, as the median of
  three runs each on one machine.

## Out of Scope

Each is, or becomes, a `docs/tasks.md` row:

- Generic bases used without a subclass: `IRepository<Order>` with an open-generic registration, or
  `new Repository<Order>(db)`.
- Which closing class a caller of a base function goes through, needed to answer "who deletes orders" from
  the call graph.
- Following a query that a member hands out (`protected IQueryable<T> Query()`), generic or not. The member
  itself is listed; what its callers do with the query is not, a write included.
- A row loaded through a called function and then changed: spec 014 follows rows inside one function.
- Type parameters of methods (`Get<T>()`) and generic contexts (`ShopContext : TenantContext<Order>`).
- A generic base in a library or in another member of the workspace.

## Assumptions

- A full re-index of existing workspaces is acceptable before v1.
- A private helper that only a replaced function calls is still listed; the reader does not work out which
  base functions can run beyond FR-006.
- An abstract closing class counts like any other.
- Fixtures and documentation are synthetic and generic; public code is used only for measurement.
