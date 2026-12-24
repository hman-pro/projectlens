# Feature Specification: SQL Tables Through Django Models

**Feature Branch**: `013-django-model-tables`

**Created**: 2026-12-24

**Status**: Draft

**Input**: User description: "Show which Python code reads and writes each SQL table when the code
reaches the table through a Django model." (Full text: the `docs/tasks.md` row "SQL tables through
Django models", and the spec input this file summarises.)

## Context

`get_data_context` on a SQL table lists only Go code, and ProjectLens knows a table only when a
`.sql` migration file creates it. Most Python projects have no such file: their tables are declared
by model classes. Sentry declares 314 explicit table names in its models and has no `.sql` file
that creates a table, so ProjectLens knows none of its tables, and an agent about to change one
cannot see who uses it.

A Django model class answers both halves of the question. It names the table, and it explains the
query: `Order.objects.filter(...)` reads whatever table `Order` maps.

This is the first of several ORM features. It also builds what the next ones share: tables known
from code, their join with tables known from migrations, and how tools answer for them. EF Core
follows as spec 014.

### Terms

- **Model**: a concrete Django model class: one that derives from Django's `Model`, directly or
  through other classes of the member, and is not abstract.
- **Mapped table**: the table a model maps, known from the class alone. It belongs to one member.
- **Direct access**: code that itself queries or changes a model through the ORM.
- **Model manager**: the object a query starts from: `objects`, or another manager the model
  declares or inherits.
- **Unattached access**: a direct access whose model or table name could not be determined.

## Clarifications

### Session 2026-12-24

Owner rulings:

- Q: Where do tables come from? → A: From the model classes. Replaying ORM migrations gives more
  precise columns, but the class is still needed to read the queries; using only tables already
  known finds almost nothing.
- Q: One spec for Django and EF Core? → A: No. Django first, EF Core as spec 014.

Answered from the code, Django's documented behaviour and earlier specs:

- Q: Django runs a query only when it is used. Is `Order.objects.filter(...)` a read where it is
  written, even if another function uses it? → A: Yes. That function names the table, and following
  the query set into other functions would be a guess.
- Q: What if the chain is split over a variable (`qs = Order.objects.filter(...)`, then
  `qs.delete()`)? → A: Inside one function the variable continues the chain, `inferred`.
- Q: Which store kind does a mapped table show, since the class does not say which database it is? →
  A: `sql`. Joined with a migration table it shows that table's kind, and both kinds find it.
- Q: Do the exclusions of a `datastore.data` declaration apply to models? → A: No. They describe
  declared containers, and this feature must give the same answers with or without a declaration.
- Q: Can a mapped table and a declared container of one name merge? → A: No. They are different
  stores, and the answer is ambiguous by kind, as today.

## User Scenarios & Testing *(mandatory)*

### User Story 1 - Who reads and writes a model's table (Priority: P1)

An agent about to change a table asks `get_data_context` for it by name. It sees the Python
functions that read and write the table through its model, with file, line, direction and trust.

**Why this priority**: It is the reason for the feature. Today the answer is "not found".

**Independent Test**: Index a synthetic Django project with one model with an explicit table name,
one with the default name, and functions that query, create, update and delete them. Ask for each
table.

**Acceptance Scenarios**:

1. **Given** a model with `db_table = "shop_orders"` and a function that calls
   `Order.objects.filter(...)`, **When** an agent asks for `shop_orders`, **Then** the function is
   listed as a reader, `extracted`.
2. **Given** a model `Invoice` in the app `billing` with no table name, **When** asked for
   `billing_invoice`, **Then** its readers and writers are listed, `inferred`.
3. **Given** a function that calls `Order.objects.filter(...).delete()`, **When** asked, **Then** it
   is listed as a writer and not as a reader.
4. **Given** a function that builds `order = Order(...)` and calls `order.save()`, **When** asked,
   **Then** it is listed as a writer.
5. **Given** a workspace with no `datastore.data` declaration, **When** asked, **Then** the answers
   are the same.
6. **Given** two members that each map a table `tasks`, **When** asked for `tasks`, **Then** the
   answer is ambiguous and names both members; with `repo` set, it answers for that member's table.

---

### User Story 2 - Code behind a project's own managers (Priority: P1)

A project adds methods to its managers (`Activity.objects.create_group_activity(...)`). A function
that calls one is listed with the right direction when the method's body shows it, and as a
reference with unknown direction when it does not.

**Why this priority**: Sentry has about 750 such calls. Treating them all as reads would hide
writers, the more dangerous mistake before a schema change.

**Independent Test**: A manager with one method that only filters, one that creates, and one whose
body shows neither; a caller of each.

**Acceptance Scenarios**:

1. **Given** a manager method whose body only queries, **When** asked for the table, **Then** its
   caller is a reader, `inferred`, with the method named.
2. **Given** a manager method whose body creates a row, **Then** its caller is a writer, `inferred`.
3. **Given** a manager method whose body shows no access, or that no member defines, **Then** its
   caller is a reference with unknown direction.

---

### User Story 3 - Every table is listed, from either side (Priority: P2)

An agent new to a codebase lists its tables and sees every mapped table with reader and writer
counts, including those nothing accesses. Asked about a function, it sees the tables the function
touches.

**Why this priority**: Discovery. The agent cannot ask about a table whose name it does not know.

**Independent Test**: List the containers of the synthetic project; ask for one function's context.

**Acceptance Scenarios**:

1. **Given** a model no code accesses, **When** containers are listed, **Then** its table is listed
   with zero readers and writers.
2. **Given** a function that reads one table and writes another, **When** its symbol context is
   shown, **Then** both tables are named with their directions.
3. **Given** a model is deleted and the member re-indexed, **Then** its table is no longer listed.

---

### User Story 4 - One table known from two sources (Priority: P2)

A member has `.sql` migrations and Django models for the same table, with Go and Python code using
it. An agent gets one answer: the migration's columns and the lines of both languages.

**Why this priority**: Two entries for one table would each look complete and each be wrong.

**Independent Test**: A synthetic member with a `.sql` migration, a Go function and a Django model
for one table, indexed in both stage orders.

**Acceptance Scenarios**:

1. **Given** both sources name the table, **When** asked, **Then** one table is shown, with columns,
   Go lines and Python lines.
2. **Given** the stages ran in the other order, or only one was re-run, **Then** the join, name,
   kind, columns and Python lines are the same. Go lines follow the present rule that
   `index-datastore` runs after the code stage.
3. **Given** the migration creates `sales.orders` and the model maps `orders`, **Then** they are one
   table only if no other schema of that member has a table `orders`; otherwise they stay apart.
4. **Given** the same table, **When** containers are listed, **Then** it appears once, with the same
   counts as `get_data_context`.

---

### User Story 5 - Gaps are visible (Priority: P3)

An agent or operator checks the index status and sees, per member, how many mapped tables there
are, how many models have no readable table name, and how many accesses are unattached.

**Why this priority**: Without it, an incomplete answer looks complete.

**Independent Test**: A model with a computed table name and an access through an unknown model.

**Acceptance Scenarios**:

1. **Given** a model whose table name is computed, **When** status is shown, **Then** it is counted
   as a model without a table name, and no table is invented for it.

### Edge Cases

- **Abstract models** map no table. A concrete model that derives from one is a model, and a
  manager or `Meta` option it inherits applies as Django defines (an inherited `db_table` or
  `app_label` included, `abstract` not).
- **Proxy models** use their concrete parent's table.
- **Multi-table inheritance**: a model that derives from a concrete model has its own table. An
  access is recorded for the class the code names, not for the parent's table.
- **Django's own models** (`User`, `Group`, `Permission`, content types, sessions and admin log)
  have fixed table names no member's code states. They are mapped tables of a member that accesses
  them. `get_user_model()` is the member's configured user model, else Django's `User`.
- **Unmanaged models** (`managed = False`) are mapped like any other: code still uses the table.
- **A model defined in another member** (a shared library): the access is unattached and counted.
- **`cls.objects` and `self.__class__.objects`** inside a model are that model. In an abstract model,
  they name no single table and are unattached.
- **Module-level code** is listed under its file, with no symbol.
- **Migration files and test code**, including Django's `migrations` packages, create no reader or
  writer. Historical models in migrations map no table.
- **Two models of one member with the same table name** share one table.

## Requirements *(mandatory)*

### Functional Requirements

**Tables**

- **FR-001**: Every model of a member MUST give that member a mapped table, with no configuration
  and whether or not the workspace has a `datastore.data` declaration.
- **FR-002**: The table name MUST be `Meta.db_table` when it is a string the source shows, else
  `<app label>_<model name in lower case>`. The app label is `Meta.app_label`, else the label the
  app's configuration class declares, else the last part of the app's package name.
- **FR-003**: A table name that the source does not show MUST NOT be guessed. The model is counted
  as one without a table name, and its accesses are unattached.
- **FR-004**: A mapped table MUST be listed even when no code accesses it, and MUST disappear when a
  code run no longer finds a model for it.
- **FR-005**: Mapped tables MUST NOT merge across members. A name several members map is ambiguous
  until `repo` picks one, as for migration tables today.
- **FR-006**: A mapped table and a migration table of the same member and name MUST be one table in
  every answer, whatever order the index stages ran in. A name without a schema matches a
  schema-qualified one when exactly one schema of the member has it. Names match exactly,
  including case.

**Accesses**

- **FR-007**: A chain of calls that starts at a model manager MUST be one access to the model's
  table. The last call that decides a direction decides it: `create`, `bulk_create`, `update`,
  `bulk_update` and `delete` write, `get_or_create` and `update_or_create` read and write, and any
  other Django query method reads. Asynchronous forms count as their synchronous ones. A variable
  that holds a query set continues the chain inside the same function. The access belongs to the
  function that starts the query, whether or not the query runs there.
- **FR-008**: `save()` and `delete()` on an instance MUST be a write to its model's table when the
  function shows the model: built there, taken from a query there, a parameter declared with the
  model's type, or `self` in a method of the model.
- **FR-009**: An instance method a project's model or its base defines, and that saves, updates or
  deletes the instance, MUST make its caller a writer, `inferred`, under the same condition.
- **FR-010**: A call to a manager or query-set method the project defines MUST take its direction
  from that method's body: write if it writes the model, else read if it queries it. When the body
  shows neither or cannot be found, the access is a reference with unknown direction.
- **FR-011**: Only the table of the model the code names MUST be recorded. Related tables reached
  through a relation (`select_related`, `order.items`, `filter(user__name=...)`) MUST NOT be.
- **FR-012**: A model used in one project of a member and defined in another project of the same
  member MUST be found.
- **FR-013**: Only the code that makes the access is a reader or writer. Its callers MUST NOT be
  listed as readers or writers, in its own member or another, whether or not a data declaration
  exists. FR-009 and FR-010 are the only exceptions. The declaration's exclusions MUST NOT apply.
- **FR-014**: Test code, test-support code of the kinds the index already excludes, and Django
  migrations MUST NOT be readers or writers.

**Trust**

- **FR-015**: An access is `extracted` when the code names the model and the model states its table
  name. It is `inferred` when the table name is Django's default, or the model is known from a
  variable, a declared type or a project method. It is `ambiguous`, once per candidate, when the
  code allows several models up to the ambiguity cap; above the cap it is unattached.

**Answers**

- **FR-016**: `get_data_context`, `list_data_containers` and the tables in `get_symbol_context` MUST
  answer for mapped tables as they do for migration tables, with the same grouping, counts and caps.
  A mapped table's kind is `sql`; joined with a migration table, it shows that table's kind and is
  found by either. It MUST NOT merge with a declared data container.
  Changes to their answers MUST be additive.
- **FR-017**: `index_status` and `lens status` MUST report, per member, the number of mapped tables,
  models without a table name, and unattached accesses by reason. A member indexed before this
  feature MUST be reported as unknown and needing a re-index, not as having no tables.
- **FR-018**: Answers for Go code, migration tables and declared data containers MUST stay the same
  in a member with no Django models.
- **FR-019**: The operations guide, internals guide and use-projectlens skill MUST describe mapped
  tables, their trust and the limits in Out of Scope. The rule on declared data containers in
  `AGENTS.md` MUST say that a model class declares its table.

### Key Entities

- **Mapped table**: member, name, and the model or models that map it, with file and line.
- **Model access**: the function or file that makes it, the table, direction, line, trust, and the
  project method it goes through, if any.
- **Unattached access**: the function or file, line and reason.

## Success Criteria *(mandatory)*

### Measurable Outcomes

- **SC-001**: On Sentry, every concrete model's table is listed under the right name and no other
  table is, checked against the names in its Django migrations. Each exception is listed with its
  reason.
- **SC-002**: On Sentry, at least 90% of the manager chains outside tests and migrations are
  attached to a table, counted from the source text. The rest are reported by reason.
- **SC-003**: In a blind random sample of 100 attached Sentry accesses, none has a wrong table and
  at most 2 have a wrong direction, checked by reading the code.
- **SC-004**: In a second blind sample of 50 instance `save` and `delete` calls on models in Sentry,
  drawn from the source text before the feature runs on it, at least 70% are listed as writes to
  the right table, and none to a wrong one.
- **SC-005**: The two-source fixture gives the same single table, with the same name, kind, columns
  and Python lines, for every order of index stages. Go lines follow the present rule that
  `index-datastore` runs after the code stage.
- **SC-006**: Existing data-access, cross-repository and SQL table fixtures give unchanged answers.
- **SC-007**: A full code index of Sentry takes at most 10% longer than on `main`, as the median of
  three runs each on one machine.

## Out of Scope

Each is, or becomes, a `docs/tasks.md` row:

- EF Core (spec 014), SQLAlchemy, and raw SQL in C#/Python, Django's `raw()` and cursors included.
- Columns, keys and relations from model fields; replaying Django migrations.
- Tables reached through a relation, and the join tables of many-to-many fields.
- Callers of an accessing function as indirect readers or writers.
- A model defined in another member, and several services sharing one physical database.
- Several databases in one Django project (`using(...)`, routers): the table is one table.
- Mapped tables in the graph export and as knowledge anchors (extends the existing row).

## Assumptions

- A full re-index of existing workspaces is acceptable before v1.
- Django's documented defaults for table names and app labels hold; a project that overrides them
  at run time is a known gap.
- Fixtures and documentation are synthetic and generic; public code is used only for measurement.
- An operator who wants one physical database across members to appear as one container still uses
  the `datastore.data` declaration.
