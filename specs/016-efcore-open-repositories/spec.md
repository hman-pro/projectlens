# Feature Specification: SQL Tables Through Generic Repositories Used Without a Subclass

**Feature Branch**: `016-efcore-open-repositories`

**Created**: 2026-12-24

**Status**: Draft

**Input**: User description: "Show which C# code reads and writes a SQL table when it does so through a
generic repository that names the entity at the place of use." (Full text: the `docs/tasks.md` row "EF
Core tables through generic bases used without a subclass", and the spec input this file summarises.)

## Context

[Spec 015](../015-efcore-generic-bases/spec.md) lists accesses through a generic base class when a
subclass closes it (`OrderRepository : Repository<Order>`). Many codebases have no such subclass. They
register one generic class for one generic interface (`IRepository<>` to `Repository<>`), and a controller
asks for `IRepository<Order>`. Such a table shows no reader or writer today.

SimplCommerce works this way: 483 calls that touch a table, in 145 files, for 71 entities. Only 9 of its 85
mapped tables have any line today. After this feature:

```csharp
class OrderController(IRepository<Order> orders)
{
    Task List()   => orders.Query().Where(o => o.Open).ToListAsync();
    Task Delete() { var o = orders.Query().First(); orders.Remove(o); return orders.SaveChangesAsync(); }
}
```

```text
read   OrderController.List     inferred   via Repository.Query
both   OrderController.Delete   inferred   via Repository.Query
```

An answer has one line per function and table, and that line has one `via`: here that of the first access.

**The rule behind specs 015 and 016**: a line goes to the place where the entity stops being a type
parameter. In spec 015 that is a class, so the base function is listed and names the class. Here it is a
use, so the function that holds the use is listed and names the base function.

Everything not said here is as in specs 014 and 015.

### Terms

- **Generic repository**: a generic class of the member, whatever its name, with a function that reads,
  writes or hands out the set of one of its type parameters. It is spec 015's generic base.
- **Naming use**: a call of a function, or a read of a property or indexer, on an object whose declared
  type is a generic class or interface of the member with a concrete entity as type argument
  (`IRepository<Order> orders`).
- **Repository function**: the function, property or indexer that a naming use leads to.
- **Handed back**: what a repository function returns when that is the entity's set, a query on it, or a
  loaded row.
- **Base function**, **closing class**, **set**, **context**, **entity**, **loaded row**, **unattached
  access**: as in specs 014 and 015.

## Clarifications

### Session 2026-12-24

Owner rulings:

- Q: Is the code that calls `repo.Remove(order)` on an `IRepository<Order>` a writer, or only its caller? → A:
  A writer, via `Repository.Remove`. The use names the entity, and no subclass exists to name it.
- Q: Does spec 015 FR-012 still hold for calls through a subclass (`OrderRepository`)? → A: Yes.
- Q: Is the query that `repo.Query()` hands back followed? → A: Yes, at naming uses. In SimplCommerce 371 of the
  483 calls (77%) are `Query()`, the only read path, and about 60 functions change a row loaded that way and
  write nothing else. Queries handed out inside a subclass, or by a member that is not generic, keep their
  own `docs/tasks.md` row.

Answered from the code, earlier specs and an independent review:

- Q: `IRepository<Order>` is registered to `OrderRepository`, or only `OrderRepository` implements it. Is the
  caller listed? → A: Yes, for a function `OrderRepository` inherits from its generic base. The declared type
  at the use decides who is listed, and the registration only decides which body is read. Otherwise one
  registration line would remove a controller from the answer, and its `Query()` reads would be nowhere.
- Q: And for a function that `OrderRepository` writes itself, an override for example? → A: No. Its entity is
  written out, so specs 014 and 015 already list that function, and callers of such functions are never
  listed. The same holds for `OrderStore : IRepository<Order>`, a class with no generic base.
- Q: Two classes implement the interface, and nothing says which one runs. What is the direction? → A: What
  they have in common. A hard delete (write) and a soft delete (read and write) share the write. With
  nothing in common the line is a `reference`.
- Q: A caller only stores or passes on the repository, or only calls `SaveChanges`. Is it listed? → A: No.
  Neither touches a set of the entity.
- Q: Does the context of `Repository.Remove` list every table its callers name? → A: No. It keeps the tables of
  its subclasses. Those tables are found from its callers, each of which is listed under its own table.
- Q: Does a generic repository still count as a gap when it can be used without a subclass? → A: Only while no
  naming use of it is listed. From then on what remains is counted at the use that cannot be attached.

Answered after merging, from the third review:

- Q: A class written for one entity wraps the repository it stands for (`CachedOrders(IRepository<Order> inner) :
  IRepository<Order>`). Where does `inner` lead? → A: To the next class that FR-009 finds, not to `CachedOrders`
  itself or another such wrapper, as long as there is one. `CachedOrders.Remove` is listed; its callers are not, as for any class that
  writes its entity out.
- Q: Is a use of a generic class with no entity among its type arguments (`Cache<int>`) followed? → A: No. It names
  no entity, so nothing changes for it.
- Q: `DbSet<Order> Orders { get { return db.Orders; } }` names the context's own set in a block. What is an access
  through it? → A: `extracted`, on that context's table, as for `=> db.Orders`. Before, the block was not
  read, and the answer was `inferred`, or `ambiguous` when two contexts map the entity.

Answered in the clarify pass, from the code:

- Q: A function reads through `Query` and writes through `Remove`. Which one does its line name? → A: Today's merge
  rule decides: the least trusted access, and among equals the first in the source. The direction shows `both`.
  Naming several functions would change the shape of the answer for little.
- Q: A function already listed as `extracted` through the context also uses the repository. What does its line show?
  → A: `inferred`, as any line that stands for both kinds does today. The stored access keeps its trust.
- Q: Where does a use of the class itself lead (`Repository<Order>`, no interface)? → A: To that class, whatever
  is registered. Only an interface or an abstract class needs the search of FR-009.
- Q: The measured output differs from the expected list. Which one is right? → A: The source is read again for each
  difference. An error in the list is corrected and reported; the list is never adjusted to the output silently.

## User Scenarios & Testing *(mandatory)*

### User Story 1 - Writers through a generic repository (Priority: P1)

An agent about to change the orders table asks who writes it. The answer lists every function that adds,
changes or removes an order through an `IRepository<Order>`, and names the repository function.

**Why this priority**: A missed writer is the costliest mistake before a schema change. In a codebase built
this way every writer is missed today.

**Independent Test**: A synthetic project with one generic interface, one generic class, one registration
and services that call its functions for two entities. Ask for each table.

**Acceptance Scenarios**:

1. **Given** a service with a field `IRepository<Order> _orders` and an open-generic registration, **When** a
   function calls `_orders.Remove(order)`, **Then** that function is a writer of the orders table, `inferred`,
   via `Repository.Remove`, and it is not listed for any other table.
2. **Given** `new Repository<Order>(db)`, a parameter, a primary-constructor parameter, a local from the service
   provider, or the result of `unitOfWork.Repository<Order>()`, **Then** the answer is the same.
3. **Given** a repository function that reaches the set only through another function of its class
   (`DeleteById` calls `Remove`), **Then** the caller of `DeleteById` is a writer, via `Repository.DeleteById`.
4. **Given** the function is declared in a class or interface further up
   (`IRepository<T> : IRepositoryWithKey<T, long>`), **Then** the caller is listed the same way.
5. **Given** a function that only calls `_orders.SaveChanges()`, **Then** it is not listed.

---

### User Story 2 - Readers, and rows changed after loading (Priority: P1)

The same agent asks who reads the orders table, and who updates orders. The answer lists the functions that
query through `IRepository<Order>.Query()`, and shows as writers those that change an order they loaded.

**Why this priority**: Three quarters of the uses go this way. Without it the table seems to have no readers
and no updates.

**Independent Test**: The same project with functions that filter, count, project, page and return the
query, load a row and change it, and load a row without tracking.

**Acceptance Scenarios**:

1. **Given** `_orders.Query().Where(...).ToListAsync()`, **Then** the function is a reader, via
   `Repository.Query`.
2. **Given** `var o = await _orders.Query().FirstAsync(...); o.Status = "paid";`, **Then** the function is listed
   as reader and writer, whether or not it saves.
3. **Given** `var o = await _orders.GetByIdAsync(id); o.Status = "paid";`, **Then** the answer is the same.
4. **Given** the interface offers the query as a property (`IQueryable<T> Table { get; }`), **Then** the answer
   is the same.
5. **Given** a function that only returns `_orders.Query()`, **Then** it is a `reference`.
6. **Given** a query over the repositories of two entities, joined, **Then** the function is a reader of both
   tables.

---

### User Story 3 - Calls through a subclass stay callers (Priority: P1)

An agent reads the answer for a table that has its own repository class. The lines are those of spec 015: the
functions of `OrderRepository`, and the base functions `for OrderRepository`. Services that call
`OrderRepository` or `IOrderRepository` are not readers or writers.

**Why this priority**: Without a clear line between the two cases one codebase would give two kinds of
answers to the same question.

**Independent Test**: A project with both styles side by side for one table.

**Acceptance Scenarios**:

1. **Given** a service that calls `Remove` or `Query` on an `OrderRepository`, or on an `IOrderRepository` that
   extends `IRepository<Order>`, **Then** it is in no answer a reader or writer of the table.
2. **Given** a function of `OrderRepository` that calls the inherited `Remove`, **Then** it is not a writer by
   that call.
3. **Given** `IRepository<Order>` registered to `OrderRepository`, which inherits `Remove`, **When** a service
   calls `Remove` on an `IRepository<Order>`, **Then** the service is a writer.
4. **Given** the same, and `OrderRepository` overrides `Remove`, **Then** the service is not listed by that call;
   the override is listed for what it does itself.

---

### User Story 4 - From the interface to the class (Priority: P2)

The class behind `IRepository<Order>` is found as the codebase itself decides it: from a registration, else from
the classes that implement the interface.

**Why this priority**: One implementation is the common case. Several must not produce a wrong direction.

**Independent Test**: Projects with one implementation and no registration, two with one registered, two with
none registered, and a decorator over another implementation.

**Acceptance Scenarios**:

1. **Given** one generic class implements the interface and no registration is seen, **Then** uses lead to it.
2. **Given** two implementations and an open-generic registration of one, **Then** uses lead to that one.
3. **Given** two implementations, none registered, one deleting the row and one loading it and setting a flag,
   **Then** the caller is a writer.
4. **Given** one implementation whose `Get` reads and another whose `Get` adds a missing row without reading,
   **Then** the caller is a `reference`.
5. **Given** a caching class that wraps another `IRepository<T>`, **Then** the caller gets the direction of the
   wrapped class.

---

### User Story 5 - What is still missing is visible (Priority: P3)

An agent or operator reads the index status and sees how many accesses through generic code are not attached.

**Why this priority**: The count tells an agent when to search by hand. It must drop when the gap closes, and
must not hide one that remains.

**Independent Test**: A generic repository with naming uses, one with none, and a method that takes the entity
as its own type parameter.

**Acceptance Scenarios**:

1. **Given** a generic repository with a listed naming use, **When** status is shown, **Then** its own accesses no
   longer count as `generic_entity`, whether or not subclasses close it.
2. **Given** a generic repository that is not abstract and has no listed naming use, **Then** its accesses count
   as in spec 015.
3. **Given** `void Clear<T>(IRepository<T> repo) => repo.Remove(...)`, **Then** that place counts once as
   `generic_entity`.
4. **Given** a member indexed before this feature, **Then** it is reported as needing a re-index.

### Edge Cases

- **A use inside a generic class that names its type parameter** (`class Service<T>(IRepository<T> repo)`): the
  entity is still open, so the function is a base function. It is listed for the classes that close
  `Service<T>`, and a naming use of `Service<Order>` lists its caller.
- **A declared type with an assigned subclass** (`IRepository<Order> r = new OrderRepository(db)`): the written type
  counts. With `var` it is the type of the value.
- **A row passed to a repository function** (`repo.SoftDelete(order)`, which sets a property): the caller is a
  writer if the row is a loaded row.
- **An abstract generic class as declared type**: treated as an interface.
- **Other type arguments** (`IRepository<Order, Guid>`): a class counts only if it can implement the interface
  with exactly these arguments, bound through its base list. `Repository<T>`, which implements
  `IRepository<T, long>`, does not serve `IRepository<Culture, string>`.
- **Explicit interface implementations** are repository functions of that interface.
- **An entity that no context maps**: unattached, `unknown_model`.
- **One function that uses the repository and the context directly**: one line, as FR-012 says.
- **A repository function that also touches a fixed table** (`db.AuditLogs.Add(...)`): that access stays with the
  repository function.
- **Uses in test code** give nothing, and a registration in test code decides nothing.

## Requirements *(mandatory)*

### Functional Requirements

**Who is listed**

- **FR-001**: The function that holds a naming use MUST be a reader, writer or reference of the entity's table
  when the repository function reads, writes or hands back the entity's set, and that repository function is
  written in a generic class against its open type parameter.
- **FR-002**: The declared type MUST be recognised for a field, property, parameter (primary-constructor and lambda
  ones included), local, construction, service lookup, and the result of a member's method that declares it,
  with the type arguments written at the call. A type written in the code MUST win over the type of the value
  assigned.
- **FR-003**: These MUST NOT make a function a reader or writer: a call on a closing class or a class derived from
  one, a call on a type that is not generic (also when it extends a generic interface with the entity named), a
  call on `this` or `base` in a subclass, and a call that leads to a function whose entity is written out in its
  own class. Spec 015 FR-004 and FR-012 stay in force for them.
- **FR-004**: What a repository function does through other functions of its object, and through members whose type
  names the still open entity (a wrapped `IRepository<T>`), MUST count as done by it, up to 5 functions deep. A
  function MUST NOT be followed into itself.
- **FR-005**: Where the entity named is a type parameter of the enclosing class, the function MUST be a base function
  under spec 015's rules.

**Directions**

- **FR-006**: A repository function's reads and writes of the entity's set MUST be those of the naming use, with
  the direction rules of spec 014.
- **FR-007**: A set, query or loaded row handed back MUST be followed in the function that holds the use, with the
  rules of spec 014 for queries and loaded rows, as if the code had it from the context. A row that the
  repository function loads without tracking MUST NOT count as loaded. A set or query that is only passed on
  MUST be a `reference`.
- **FR-008**: A loaded row passed to a repository function that changes it MUST make the caller a writer.

**From interface to class**

- **FR-009**: A use of a generic class that is not abstract MUST lead to that class. For an interface or abstract
  class with the entity named, the classes MUST be found in this order:
  (1) a registration of the interface for that entity; (2) open-generic registrations of the interface;
  (3) the generic classes, not abstract, that implement it and leave the entity open; (4) the closing classes that
  implement it for that entity. The first step that gives a class decides. Only classes and registrations of the
  member's own code count, tests excluded. The class that holds the use counts only when no other is found.
  Among overloads the one meant MUST be looked for as C# does, from the declared type upwards without
  overrides, and then the last override of it runs. For an interface these are its own members with their
  default values, and the class member with the same signature runs, an explicit implementation first.
  An overload is ruled out only by a type that is known; where one is not, FR-011 applies to those left.
- **FR-010**: A registration MUST be recognised by what it names, not by the container's method name: one call
  that names the interface and an implementing class as its type arguments or as `typeof` arguments, or
  `RegisterGeneric(typeof(C<>))` with `As(typeof(I<>))` in the same call chain. Calls that follow each other in a
  chain MUST NOT be mixed.
- **FR-011**: When several classes remain, those whose function touches no set of the entity MUST be ignored. Of the
  rest, the directions all share MUST be the use's; with none shared it is a `reference`. If each hands back a
  query or row, it MUST be followed, and a row counts as loaded if any of them tracks it. If their contexts map
  the entity to different tables, the access MUST be `ambiguous` over those tables.

**Trust and answers**

- **FR-012**: Each access MUST be `inferred`, or `ambiguous` when the entity has several candidate tables, and MUST
  name in `via` the repository function called at the use. A change of a loaded row MUST follow spec 014: no `via`
  when the function sets the property itself, the entity's method when it calls one. Where an answer line stands
  for several accesses, today's merge rules apply.
- **FR-013**: Every access found today MUST keep its table, direction, trust and closing classes. An answer
  line that stands for both kinds MAY gain a direction, and shows the least trusted class, as today. The one
  exception is an access through a getter written as a block, which is read like `=>` (see Clarifications).
- **FR-014**: The repository functions MUST NOT get lines for the entities that naming uses name. The operations
  guide and the skill MUST say that these tables are found from the function's callers.
- **FR-015**: `get_data_context`, `list_data_containers`, `get_symbol_context`, `index_status` and `lens status` MUST
  include these accesses. Changes to their answers MUST be additive.
- **FR-016**: A member indexed before this feature MUST be reported as needing a re-index.

**Gaps**

- **FR-017**: Accesses of a generic class to its open entity MUST stop counting as `generic_entity` once a listed
  naming use leads to that class, or to a generic class derived from it that leaves the entity open. Otherwise
  spec 015 FR-009 applies.
- **FR-018**: A use whose entity is a method's own type parameter, and an access from outside through the public set
  of a closing class, MUST count as `generic_entity`, once per place in the source.

**Documentation**

- **FR-019**: The operations guide, internals guide and use-projectlens skill MUST describe these lines and what is
  out of scope. The advice to search for `<Order>` by hand MUST be narrowed to what is still not covered.

**Amended rules of earlier specs**, for naming uses only: 014 FR-018 ("never its callers"), 015 FR-009 (first and
second reason), 015 FR-012, 015 US1 scenario 5 and US2 scenario 5.

### Key Entities

- **Naming use**: a place in a function, the entity it names, and the repository functions it leads to.
- **Registration**: an interface, the class registered for it, and the entity when it is for one entity only.
- **Entity access**: as in spec 014, with the repository function as `via`.

## Success Criteria *(mandatory)*

Measured on SimplCommerce, with bitwarden-server, eShop, dotnet-eShopSupport and dotnet-aspire-samples as
regression checks: a search of their source found no naming use of a repository. The expected list for SimplCommerce
(function, table, direction) is read from the source and fixed before the reader changes. It holds the pairs these
rules cover. Pairs that only rules out of scope could find are listed apart and reported as a number.

### Measurable Outcomes

- **SC-001**: Every pair on the expected list is found with its direction, and every pair found is on the
  list. Each difference is settled by reading the code, and corrections of the list are reported.
- **SC-002**: None of the 8 table calls through a subclass's interface makes its caller a reader or writer.
- **SC-003**: In a blind random sample of 50 new lines, none has a wrong table and at most 1 a wrong direction,
  checked by reading the code.
- **SC-004**: `generic_entity` in SimplCommerce goes from 4 to 0.
- **SC-005**: No access found on `main` is missing or changed on any of the five codebases, and the four regression
  codebases have no new one.
- **SC-006**: Answers of the existing fixtures for Go, Django, dispatch, cross-repository data and declared
  containers are unchanged.
- **SC-007**: A full code index takes at most 5% longer than on `main` for bitwarden-server and at most 10% longer for
  SimplCommerce, as the median of three runs each on one machine.

## Out of Scope

Each is, or becomes, a `docs/tasks.md` row:

- Queries and rows handed out inside a subclass, or by a member that is not generic (`GetPublished()`). In
  SimplCommerce 6 `Query()` calls go through a subclass's interface.
- Rows changed after they passed through a private helper of the caller, as in SimplCommerce's translation
  controllers, and rows changed in a lambda handed to a repository function (`repo.Update(id, o => ...)`).
- Which subclass a caller of a base function goes through.
- Type parameters of methods, extension methods on a repository included (`orders.ById(5)` with
  `ById<T>(this IRepository<T> r)`).
- A generic repository in a library or in another member of the workspace.
- Choosing among registrations by project, key or run-time condition: they count as several.

## Assumptions

- A full re-index of existing workspaces is acceptable before v1.
- Where both a generic class and a subclass implement `IRepository<Order>` and no registration is seen, the generic
  class is meant: a subclass is usually registered under its own interface.
- A class registered in a way FR-010 does not see (assembly scanning) is found by step 3 or 4 of FR-009.
- Fixtures and documentation are synthetic and generic; public code is used only for measurement.
