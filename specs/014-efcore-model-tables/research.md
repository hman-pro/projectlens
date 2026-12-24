# Research: SQL Tables Through EF Core Models

EF Core rules below were read in the sources of `dotnet/efcore` and `dotnet/aspnetcore` and in the
documentation on 2026-12-24.

## R1. What the reader works on

- **Decision:** a light tree. `syntax.Node` (kind, field, text, line, children) has no cgo;
  `csharp.Trees` turns source text into one. The indexer passes the reader the flat facts of every C#
  file (types, bases, usings, projects) and a function that gives the text and tree of a file.
- **Rationale:** the flat facts drop generic arguments, attributes, query expressions and lambda
  scopes. Adding them would touch facts five other specs read.
- **Which files:** a tree is built only for a file that can reach a context: its text names a context,
  an interface of one, `DbContext`, `DbSet`, a builder type, or a *carrier* (a type with a
  non-private member that gives a context or a set, and its descendants). Files of entities,
  configuration classes and extension methods are read when needed.

## R2. Types and names

- Types come from the flat facts; partial declarations of one project are one type. A name denotes, in
  C# order, a nested or enclosing type's member, then per enclosing namespace its types, usings and
  aliases, then the project's global usings. The first name that a type of the member has wins. Among
  equal names the asking file's project wins, else all count.
- A context is a class with a base chain that ends at a name the member does not define: `DbContext`,
  `IdentityDbContext`, `IdentityUserContext` or another name ending in `DbContext`, in a file that
  does not import `System.Data.Entity` (EF6).

## R3. Snapshots

- A file is a snapshot when it holds a class deriving from `ModelSnapshot`; the census finds it by the
  name `*ModelSnapshot.cs`, generated or not, test files left out. `*.Designer.cs` is never read.
- `modelBuilder.Entity("Full.Name", b => {...})`, repeated per entity; blocks are merged. In a block:
  `ToTable("t")`, `ToTable("t", "s")`, `ToTable("t", (string)null)`, `ToTable((string)null)` (none),
  `ToView`, `HasBaseType("...")`; `OwnsOne`/`OwnsMany` nest a block whose table, when it differs from
  the owner's, is an extra table without accesses. `HasDefaultSchema` is already written into each
  `ToTable`, except where the schema is not given: then it applies.
- Entity names drop generic arguments (`IdentityUserRole<string>`); `+` for nesting reads as `.`.
- FR-004: per context, a snapshot scores the entities it holds that the context's code maps; the best
  score, ties included, is used.

## R4. Mapping code

- **Decision:** run the context's `OnModelCreating` over the tree with two special values, the model
  builder and an entity builder, following calls into the member's own methods (depth 8, each method
  once per builder).
- Order of names: `ToTable` (or `Metadata.SetTableName` with a shown string), then `[Table]`, also from
  a base class, then the set's name when exactly one set of the context has the type, then the class
  name. `HasDefaultSchema` applies where no schema is given.
- Inheritance: the nearest base class that is an entity. Table per hierarchy unless the root calls
  `UseTptMappingStrategy` or `UseTpcMappingStrategy`, or the derived class has a `ToTable` or a
  `[Table]` of its own. Under the first two a derived entity takes its own set or class name, and
  under the last an abstract one has no table.
- `ApplyConfiguration(new C())` runs `C.Configure`; `ApplyConfigurationsFromAssembly` runs every
  configuration class of the project of the type it names, else of the context's.
- Unreadable: a table name that is no literal, `nameof`, constant or join of those; an entity builder
  passed to code the member does not hold; every name after `SetTableName` in a loop; every default
  name when a file that names the context calls `Use...NamingConvention`.
- Also unreadable (from the final review): a name set in a branch that may not run, or one of several
  strings; an entity in several closed generic forms (`Log<A>`, `Log<B>`), for which a snapshot gives
  its tables as candidates; every name when a table name is set on an entity type nobody knows
  (`Entity(e.ClrType)` in a loop); default names after an unknown `ApplyConfiguration` argument.
- Overloads are chosen by argument count, then by the types that are known; when several are left, the
  builder counts as passed to unknown code, and a result is known only when all give the same.
- Called methods have a budget of 300,000 evaluated nodes for each function, and for the mapping code
  of each context. When it runs out, every name of the context is unreadable.
  Joined strings are cut off at 4,096 characters (then unreadable) and the type arguments a value is
  made from at 500.
- `Ignore<T>()` and `[NotMapped]` map nothing. The name `TableNameFromDbSetConvention` in the context
  (its removal) turns set names off.
- Identity: `Users`, `Roles`, `UserClaims`, `UserRoles`, `UserLogins`, `RoleClaims`, `UserTokens`, tables
  `AspNet...`; the user and role types are the base's type arguments. Passkeys (schema version 3) are
  listed only when the code names them.

## R5. Values in a function

- **Decision:** each member body is walked once, statement by statement, with lexical scopes. A name
  holds a value: a context (or any context that maps the entity), a query with its element and the
  sets it came from, a row (entity, whether it is tracked, the set it came from), a list of rows, an
  `Entry`, an anonymous object with named parts, an object of a member type, or nothing known.
- A set mentioned at one place in the source is one access record. Query methods mark it read, a
  terminal one (`ToListAsync`, `Find`, `Count`, iteration) *run*; a write method marks it written. At
  the end: written and not run is a write; written and run is both; read or run is a read; else a
  reference. A variable shares the records of its query, so a chain goes on through it (FR-008).
- A write after a query over several sets goes to the set of the row the query selects.
  `ExecuteUpdate` on an anonymous result takes the row its `SetProperty` names.
- Types of members, parameters and results come from their declarations: `Task<T>` and `T?` are `T`;
  arrays and the collection types of the base library are lists. A type parameter whose constraint is
  a context is any context; a set of another type parameter is `generic_entity`.
- A member is looked up in the type and its bases, then as an extension method of that name.
- FR-011 and FR-014: the body of a project's extension method is walked with the caller's value as its
  first parameter; only what happens to that value counts, with the method as `via`, to depth 5. An
  entity method counts when its own body assigns a member of the class.
- **Alternative rejected:** Spec 005's receiver types: no generic arguments, one scope per function.

## R6. Known methods

- Lists in `calls.go`: row-keeping, projecting, single-row, list, scalar (all read); writes on sets and
  contexts; linq2db (`Insert*`, `Update*`, `Delete*`, `Merge*`, `BulkCopy*`, `Set`); the bulk
  extension packages' `Bulk*` names, which write by their name too. A method on neither list that the
  member does not define marks a reference (FR-010) and ends what is known about the element.
- `AsNoTracking` and `AsNoTrackingWithIdentityResolution` give untracked rows.

## R7. Trust

FR-020. `extracted`: a set of a known context, name stated by snapshot, `ToTable` or `[Table]`.
Everything through a row, `Entry`, a context-level write, a typed `DbSet` whose context is unknown, or
a method: `inferred`. A default name: `inferred`. Several tables: `ambiguous`, 1/n.

## R8. Index step

- `modelTablesStep` runs both readers and merges the results. A table name both give is one table.
- A digest of the snapshot files (path and checksum) is stored with the facts. On the no-change path
  the step runs when the version or the digest differs (FR-022).
- `ModelTablesVersion` becomes `2`.

## R9. Measurement (SC-001 to SC-005, SC-007)

- Oracles are scripts in the session scratchpad, written and run before the reader: tables from the
  snapshots; every written use of a declared set outside tests; functions that change a loaded row,
  listed by reading. Samples use a fixed seed; a judge who sees only file, line and claim reads the
  source. Index time: three runs each, `main` in a separate worktree, no embedding or summaries.
