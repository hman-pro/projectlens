# Feature Specification: SQL Tables Through EF Core Models

**Feature Branch**: `014-efcore-model-tables`

**Created**: 2026-12-24

**Status**: Draft

**Input**: User description: "Show which C# code reads and writes each SQL table when the code
reaches the table through an Entity Framework Core model." (Full text: the `docs/tasks.md` row "SQL
tables through EF Core models", and the spec input this file summarises.)

## Context

`get_data_context` on a SQL table lists Go code, and since spec 013 Python code that uses Django
models. C# code is absent, and a table that only EF Core declares is "not found". An agent about to
change such a table cannot see who uses it.

EF Core code names a table indirectly. A context class exposes a set per entity
(`DbSet<Order> Orders`), a mapping says which table the entity is stored in, and queries start from
the set (`db.Orders.Where(...)`). EF Core also generates a snapshot of the whole mapping, committed
with the migrations, that states every entity's table after all of its naming rules are applied. The
index skips that file today because it is generated code.

This feature reuses the storage, the join with migration tables, the answers and the trust rules of
[spec 013](../013-django-model-tables/spec.md).

### Terms

- **Context**: a class that derives from EF Core's `DbContext` or from one of ASP.NET Core Identity's
  contexts, directly or through other classes of the member. An interface of the member that declares
  sets and that a context implements stands for that context.
- **Set**: what a context offers to query one entity: a `DbSet<Order>` property, or `Set<Order>()`.
- **Entity**: a class a context maps: named in its snapshot, exposed as a set, or configured in its
  mapping code. An owned type is part of its owner and is no entity.
- **Snapshot**: the generated class that describes a context's mapping (`ModelSnapshot`).
- **Mapping code**: the hand-written configuration: the context's model-building method, the
  configuration classes it applies, and the methods of the member that these call with a builder.
- **Mapped table**, **direct access**, **unattached access**: as in spec 013.
- **Loaded row**: an entity object that a function got from a set by a query that tracks changes, or
  attached to a set, in that same function.

## Clarifications

### Session 2026-12-24

Owner rulings:

- Q: Where do table names come from? → A: From the snapshot, and from the mapping code for a context
  without one. Mapping code alone re-implements EF Core's rules (a simple reading was wrong for 9 of
  the 81 entities of bitwarden-server); the snapshot alone finds nothing in a project without
  migrations.
- Q: What about writes that name no table, such as loading a row, setting a property and saving? → A:
  Follow the row inside one function, `inferred`. Showing such a function only as a reader would hide
  a writer.
- Q: Are generic base repositories (`Repository<T, TEntity>`) part of this? → A: No, they are the next
  spec. That includes calls of the inherited set inside a concrete subclass, though the subclass
  shows the table: they need the same step.

Answered from the code, EF Core's documented behaviour and earlier specs:

- Q: Does a change to a loaded row count when the function does not save? → A: Yes. Repositories often
  leave saving to their caller, `Add` counts without a save too, and a missed writer is the worse
  mistake.
- Q: Is a function that loads a row and changes it a reader, a writer or both? → A: Both. It runs a
  query and it changes the table.
- Q: Do contexts, entities and snapshots in test code give tables? → A: No, as Django models in test
  files give none.
- Q: What does a snapshot give whose context the member does not define? → A: Its tables, since the
  database that member migrates has them. Accesses need a context of the member.
- Q: Two snapshots of one context hold different entities. Which counts? → A: The one closest to the
  code. An old snapshot can stay behind for years: bitwarden-server has one with 31 of the 81 entities,
  13 of them under class names that are gone.

## User Scenarios & Testing *(mandatory)*

### User Story 1 - Who reads and writes an entity's table (Priority: P1)

An agent about to change a table asks `get_data_context` for it by name. It sees the C# functions
that read and write the table through its entity, with file, line, direction and trust.

**Why this priority**: It is the reason for the feature. Today the answer is "not found" or lacks
all C# code.

**Independent Test**: Index a synthetic C# project with one context, its snapshot, and functions that
query, add, update and delete entities. Ask for each table.

**Acceptance Scenarios**:

1. **Given** a snapshot that maps `Order` to `shop_orders` and a function that calls
   `db.Orders.Where(...).ToListAsync()`, **When** an agent asks for `shop_orders`, **Then** the
   function is listed as a reader, `extracted`.
2. **Given** a function that calls `db.Orders.Add(order)`, with or without `SaveChanges`, **When**
   asked, **Then** it is listed as a writer.
3. **Given** a function that calls `db.Orders.Where(...).ExecuteDeleteAsync()`, **When** asked,
   **Then** it is a writer and not a reader.
4. **Given** a function whose query joins `db.Orders` with `db.Customers`, **When** asked for either
   table, **Then** the function is a reader of it.
5. **Given** a function that calls `db.Remove(order)` where `order` is a parameter of type `Order`,
   **When** asked, **Then** it is a writer, `inferred`.
6. **Given** a workspace with no configuration for its data, **When** asked, **Then** the answers are
   the same.

---

### User Story 2 - Writers that never name the table (Priority: P1)

A function loads an order, sets its status and saves. An agent asking for the orders table sees that
function as a writer.

**Why this priority**: It is an ordinary way to update a row with EF Core. Listed only as a reader,
the function is a hidden writer, the more dangerous mistake before a schema change.

**Independent Test**: Functions that change a loaded row directly, in a loop, through a method of the
entity and through `Entry`; and functions that must not count (an untracked query, a projection, a
row only read).

**Acceptance Scenarios**:

1. **Given** a function that loads an `Order` from `db.Orders` and sets a property on it, **When**
   asked for the table, **Then** it is listed as a reader and as a writer, the write `inferred`.
2. **Given** a function that loads a list of orders and sets a property on each in a loop, **Then** it
   is a writer.
3. **Given** a function that loads an order and calls a method of `Order` whose body sets a property
   of the order, **Then** it is a writer, with the method named.
4. **Given** a function that loads an order with `AsNoTracking()` and sets a property, **Then** it is
   a reader only.
5. **Given** a function that sets `db.Entry(order).State = EntityState.Modified`, **Then** it is a
   writer; with `EntityState.Detached` it is not.

---

### User Story 3 - Tables of a project without a snapshot (Priority: P2)

A project creates its database without migrations, or keeps them elsewhere. Its tables are still
listed under the names its mapping code gives them.

**Why this priority**: Such projects exist (eShopSupport, and three of the six contexts of the Aspire
samples), and without this they show nothing.

**Independent Test**: The project of story 1 without its snapshot, with every way of mapping FR-005
names, and one computed name.

**Acceptance Scenarios**:

1. **Given** no snapshot and `ToTable("shop_orders")` in a configuration class, **When** asked for
   `shop_orders`, **Then** its accesses are listed, `extracted`.
2. **Given** no snapshot and no stated name, **When** asked for the name of the set property, **Then**
   its accesses are listed, `inferred`.
3. **Given** a derived entity without a table of its own, **Then** its accesses are listed for its
   base's table.
4. **Given** a table name the code computes, **Then** no table is invented and the entity is counted
   as one without a table name.

---

### User Story 4 - Every table is listed, from either side (Priority: P2)

An agent new to a codebase lists its tables and sees every mapped table, with reader and writer
counts, including those nothing accesses. Asked about a C# function, it sees the tables it touches.

**Why this priority**: The agent cannot ask about a table whose name it does not know.

**Independent Test**: List the containers of the synthetic project; ask for one function's context.

**Acceptance Scenarios**:

1. **Given** an entity no code accesses, **When** containers are listed, **Then** its table is listed
   with zero readers and writers.
2. **Given** a function that reads one table and writes another, **When** its symbol context is
   shown, **Then** both tables are named with their directions.
3. **Given** a `.sql` migration and an entity for one table, **When** asked, **Then** one table is
   shown, with the migration's columns and the lines of every language.
4. **Given** only the snapshot changed, **When** the member is re-indexed, **Then** the tables follow
   the new snapshot.

---

### User Story 5 - Gaps are visible (Priority: P3)

An agent or operator checks the index status and sees, per member, how many entities have no readable
table name, and how many accesses are unattached and why.

**Why this priority**: Without it, an incomplete answer looks complete. Generic base repositories are
the largest known gap until the next spec.

**Independent Test**: A generic base repository with one concrete subclass, a raw SQL query on a set,
and an entity with a computed table name.

**Acceptance Scenarios**:

1. **Given** a generic base repository, **When** status is shown, **Then** the accesses through its
   set are counted under a reason of their own, in the base and in its subclasses.
2. **Given** a member indexed before this feature, **When** status is shown, **Then** it is reported
   as needing a re-index.

### Edge Cases

- **Several snapshots for one context** (one per database provider, or an old one left behind): FR-004.
- **Identity**: its own entities have no class in the member, but have tables; its contexts bring sets
  the member's code does not declare (`Users`, `Roles`).
- **Entity mapped to a view, a query or nothing** has no table. Its accesses are unattached.
- **Owned type with a table of its own**: the table is listed, without accesses.
- **Join table of a many-to-many relation**: listed when the snapshot has it, without accesses unless
  the code has a set for it.
- **Several contexts in one member**: each access uses the table of the context the code names.
- **Two entities, or two contexts, with one table name** share one table, as in spec 013, and the
  answer lists each entity.
- **Two classes of one simple name** (a domain class and an entity) are told apart by namespace.
- **A property that only exposes a set** (`=> Set<Order>()`) is a set of the context, not an access.
- **Top-level statements and lambdas** (minimal APIs): the access belongs to the enclosing function, or
  to the file when there is none.
- **A member with both Django models and EF Core entities** has the tables of both.

## Requirements *(mandatory)*

### Functional Requirements

**Tables**

- **FR-001**: Every entity of a member's contexts MUST give that member a mapped table, with no
  configuration, whether or not any code accesses it. The table MUST disappear when a code run no
  longer finds an entity for it.
- **FR-002**: For a context with a snapshot, an entity's table and schema MUST be the ones the snapshot
  states. An entity with a base there and no table of its own uses its base's table. The snapshot
  wins over the mapping code, because the database is built from the migrations. An entity the code
  maps and the snapshot does not hold MUST be read from the code.
- **FR-003**: A snapshot entity whose class the member does not define MUST be a table all the same.
- **FR-004**: With several snapshots for one context, the ones that hold the most entities the code
  maps MUST be used, and the others ignored. Where the used ones give an entity different names, each
  name is a candidate and its accesses are `ambiguous`. A snapshot whose context the member does not
  define MUST give its tables all the same.
- **FR-005**: For a context without a snapshot, the name MUST follow EF Core's documented rules: the
  mapping code's `ToTable`, else the class's `[Table]` attribute, else the name of the set property,
  else the class name, in the schema the mapping, the attribute or the context's default gives. A
  derived entity whose base is an entity uses the base's table, unless it states a table of its own
  or the mapping asks for a table per type or per concrete type. The mapping MUST be read when it is
  chained, in a lambda, on a variable, in a configuration class the context applies, or in a method of
  the member that takes the model or entity builder. Identity's own entities have their documented
  default tables unless the code renames them.
- **FR-006**: A name the source does not show MUST NOT be guessed. That holds for a computed name, for
  an entity whose builder goes to code the member does not hold, and for a default name in a context
  whose names a convention rewrites. The entity is counted as one without a table name, and its
  accesses are unattached.
- **FR-007**: Mapped tables of this feature MUST join migration tables, stay apart between members and
  stay apart from declared containers as spec 013 FR-005, FR-006 and FR-016 say.

**Accesses**

- **FR-008**: A query that starts at a set MUST be one access to the entity's table. Every set that a
  query expression names, and every set used inside another query's lambda, is an access of its own.
  The last call that decides a direction decides it. The query methods of EF Core and LINQ read;
  iterating a set reads.
- **FR-009**: `Add`, `AddRange`, `Update`, `UpdateRange`, `Remove`, `RemoveRange`, `ExecuteUpdate` and
  `ExecuteDelete` on a set or on a query from it, and their asynchronous forms, MUST be writes,
  whether or not the function saves. So MUST the insert, update, delete, merge and bulk-copy methods
  of linq2db. When a query over several sets ends in a write, the write is to the set whose row the
  query selects; the others are reads.
- **FR-010**: `Attach` alone, a set that is only passed on or returned, and a method on a set or query
  that is neither known nor readable MUST be a reference with unknown direction. A chain that goes on
  to a known method takes that method's direction.
- **FR-011**: A method the project defines on a set or a query MUST take its direction from its body, as
  spec 013 FR-010 says for project managers.
- **FR-012**: The write methods of FR-009 on the context itself (`db.Add(order)`) MUST be writes to the
  table of the entity passed, or of the items of a list passed, when the function shows the type:
  built there, loaded there, a parameter or variable of that type, or the result of a call whose
  only written type argument is that entity (`Map<Order>(dto)`).
- **FR-013**: `Entry(order)` under the same condition, directly or through a variable, MUST be a write
  when its state is set to added, modified or deleted, its values are replaced, or a property is
  marked modified. Any other shown value is no access; a value the source does not show is a reference.
- **FR-014**: Setting a property of a loaded row MUST be a write to the entity's table, whether or not
  the function saves. The row may be a variable, the item of a loop over loaded rows, or the parameter
  of a per-item lambda over them. A call of an entity method whose own body sets a property of that
  entity counts as setting one. A row from a query that does not track or that selects something
  other than the entity does not count, and rows are not followed into other functions.
  The function stays a reader for the query that loaded the row.
- **FR-015**: The context MUST be recognised when it is a field, property, parameter or variable of that
  type (inherited, primary-constructor and lambda ones included, and a property of another object of
  the member), the context itself inside its own class, a construction, the result of a member's
  method that declares it, or the result of resolving it from the service provider or a context
  factory by its type. A context typed only by a type parameter may be any context of the member that
  maps the entity.
- **FR-016**: Accesses through a set whose entity is a type parameter MUST be unattached under a reason
  of their own, in the generic class and through what a subclass inherits from it. Raw SQL that starts
  at a set (`FromSql` and its variants) MUST be unattached, with raw SQL as the reason.
- **FR-017**: A context or an entity defined in another project of the same member MUST be found. A name
  the asking file's project defines wins over the same name elsewhere.
- **FR-018**: Only the function that makes the access is a reader or writer, never its callers, also
  when it is a method on the context. FR-011 and the entity method of FR-014 are the only exceptions.
  Only the table of the entity the code names is recorded, not the tables of its base, its derived
  entities or its relations (`Include`, `order.Items`).
- **FR-019**: Test code, migrations, snapshots, mapping code, and the constructor argument that hands a
  set to a generic base class MUST NOT create accesses. Contexts, entities and snapshots in test code
  MUST NOT give tables.

**Trust**

- **FR-020**: An access is `extracted` when the code names the set of a known context and the snapshot,
  the mapping code or the attribute states the table name. It is `inferred` when the name is a
  default, or the access is known through a loaded row, an entity object, a type-parameter context
  with one candidate, or a project method. It is `ambiguous`, once per candidate, when the code allows
  several tables up to the ambiguity cap; above the cap it is unattached.

**Answers**

- **FR-021**: `get_data_context`, `list_data_containers`, `get_symbol_context`, `index_status` and
  `lens status` MUST answer for these tables as they do for Django's. Changes to their answers MUST be
  additive. A member indexed before this feature MUST be reported as needing a re-index.
- **FR-022**: The snapshot MUST stay out of symbols, search, call graphs and every other answer. A
  re-index in which only the snapshot changed MUST update the tables.
- **FR-023**: Answers for Go, Python and Django code, migration tables and declared data containers MUST
  stay the same, and so MUST symbols and call edges of C# code.
- **FR-024**: The operations guide, internals guide and use-projectlens skill MUST describe EF Core
  tables, their trust and the limits in Out of Scope. The rule on declared data containers in
  `CLAUDE.md` MUST name EF Core's contexts beside Django's model classes.

### Key Entities

- **Mapped table**: as in spec 013, with the entity or entities that map it, each with file and line
  (none for an entity without a class in the member).
- **Entity access**: the function or file that makes it, the table, direction, line, trust, and the
  project or entity method it goes through, if any.
- **Unattached access**: the function or file, line and reason.

## Success Criteria *(mandatory)*

Measured on public code: bitwarden-server (one context, 73 tables), eShop (four contexts),
eShopSupport and the Aspire samples. "Outside tests" also leaves out sample data generators. Every
list and sample taken from the source text is fixed before the feature runs on that code.

### Measurable Outcomes

- **SC-001**: Every table of the snapshots in use is listed under its name, and no other table is. Each
  exception is listed with its reason.
- **SC-002**: With the snapshots hidden, no table has a name the snapshots contradict, in any of the
  repositories, and at least 95% of the snapshots' entities get their table. Each miss is listed with
  its reason.
- **SC-003**: At least 90% of the places outside tests where the source text uses a set of a context are
  attached to a table, those of FR-016 and FR-019 left out and reported by number. At most 10% of the
  attached ones have an unknown direction.
- **SC-004**: In a blind random sample of 100 attached accesses, none has a wrong table and at most 2
  have a wrong direction, checked by reading the code.
- **SC-005**: Of all functions outside tests that change a loaded row, listed by reading the source
  text, at least 70% are listed as writers of the right table, and none as a writer of a wrong one.
- **SC-006**: Existing data-access, cross-repository, Django, dispatch and SQL table fixtures give
  unchanged answers.
- **SC-007**: A full code index of bitwarden-server takes at most 10% longer than on `main`, as the
  median of three runs each on one machine.

## Out of Scope

Each is, or becomes, a `docs/tasks.md` row:

- Generic base repositories, in the base and through its subclasses (the next spec).
- Raw SQL in C#, stored procedures and Dapper.
- Tables reached through a relation, and accesses to the join tables of many-to-many relations.
- EF6 (`System.Data.Entity`), linq2db without EF Core, and other .NET ORMs.
- Library services over a context, such as Identity's `UserManager`.
- Columns, keys and relations from entities; replaying migrations.
- A context or entity defined in another member, and several databases with one table name in one
  member.
- Without a snapshot: entities known only through a relation, implicit join tables, and contexts or
  entities in files marked as generated (scaffolding from an existing database).
- Reading SQL Server's bracketed names (`[dbo].[Order]`) in `.sql` migrations, so such a project gets
  no join between its two sources.

## Assumptions

- A full re-index of existing workspaces is acceptable before v1.
- EF Core's documented naming rules hold. A project that changes them at run time in a way its source
  does not show is a known gap, and only for a context without a snapshot.
- A snapshot is generated by EF Core's tools and not edited by hand.
- Fixtures and documentation are synthetic and generic; public code is used only for measurement.
