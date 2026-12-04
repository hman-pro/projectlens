# Research: Receiver Types from Declarations

Decisions for spec 005. Each names what was chosen, why, and what else was considered. The
approach (extend the binder, approach A) was chosen in the brainstorm; see spec Clarifications.

## R1. Declared types travel on the existing binding facts

- **Decision**: Add `Local.Type` (a single declared type, normalised) and fill `Field.Type` for
  declarations without a value. Emit:
  - Python: a `Local` with `Type` for a typed parameter (`def f(x: T)`), an annotated local
    (`x: T`, `x: T = v`, now also with a value), and an annotated module-level name (FromSymbol
    -1, `Declared`). A `Field` with `Type` for a class-body annotation (`x: T`, `x: T = v`) and an
    annotated attribute in a method (`self.x: T`, `self.x: T = v`). `Union` stays for two or more
    members; `Type` is set only for exactly one.
  - C#: a `Local` with `Type` for every parameter (methods, constructors, lambdas with explicit
    types, local functions, primary constructors) and every typed local declaration (`T x;`,
    `T x = v;` — the existing `Declared` Local gets `Type`; `var` gives none). A `Field` with
    `Type` and no `Value` for a field or property declarator without an initializer.
- **Normalisation** (FR-003), one function per language:
  - C#: the existing `declaredType` (dotted, generic arguments dropped) plus `T?` → `T`,
    predefined types kept as written (`string`), arrays → `System.Array`, tuples →
    `System.ValueTuple`, `object`/`dynamic`/`var` → "" (untyped).
  - Python: strip quotes; `Optional[T]`, `T | None`, `Union[T, None]` → `T`; subscripted
    generics → their head (`list[User]` → `list`, `Dict[str, X]` → `Dict`); `Any`,
    `typing.Any`, `object`, `type[T]`, `Type[T]` → "".
  - Type parameters → "": C# names in a `type_parameter_list` of the enclosing method or types;
    Python names bound at module level by `TypeVar(...)` / `ParamSpec(...)` and PEP 695 type
    parameters (`def f[T](x: T)`, `class C[T]`).
- **Rationale**: the binder, the resolver and the linker already read these facts; one string per
  declaration keeps the cost flat (SC-005).
- **Alternatives**: a separate per-function type table (approach B, rejected in the brainstorm:
  two sources of truth); recording raw annotation text and normalising in the resolver (rejected:
  the extractor sees the syntax tree, the resolver only text).

## R2. The binder keeps declared types beside value types (FR-004)

- **Decision**: `bound` gains `decl []boundType` (declared types, from `Local.Type` and
  `Field.Type`) and `vals []boundType` (the types of values typed by a declaration: a typed
  parameter or local assigned to a field, `self.x = p` / `_x = p`, is a value of the parameter's
  type, not a declaration of the field). Each `boundType` records its origin (`declared` or
  `ctor`). The types a call uses:
  1. If the name has values, all of them constructors, typed names (`vals`) or literals of known
     types (no unknown value), and at least one is not a literal: the value types (more precise;
     spec 004 already uses them, so links do not change).
  2. Else, if it has declared types: the declared types; untyped values and outside assignments
     (`obj.db = ...`) do not make it untyped.
  3. Else: as today (union annotations, unknown).
  `typed()` holds in cases 1 and 2. A Python capitalised constructor value whose name resolves to
  a project function and no project class (a factory) counts as an unknown value (resolved in the
  resolver, which has the context; R4).
- **Rationale**: C# guarantees a value conforms to its declaration; Python annotations are
  trusted as union annotations already are. Preferring constructor types keeps every spec 004
  way-3 row identical (`IStore s = new SqlStore()` stays `SqlStore`).
- **Alternatives**: declaration always wins (rejected: loses precision and changes way-3 links);
  union of both (rejected: makes `IStore s = new SqlStore()` ambiguous).

## R3. One bound type resolves through its type

- **Decision**: `typedCandidates` applies when the receiver's effective types come from a
  declaration or a constructor, with one type or several. Per type: find the project's types it
  names (R4); walk them and their bases for the method (existing `walk`). Outcomes:
  - every type found in the project and the walk finds the method: the candidates, step `class`;
  - any type triggers FR-008 (R6): `ok=false`, the name-based steps decide as today;
  - any type outside the project (and not FR-008): no candidate, no edge;
  - the walk finds nothing in a project type: no candidate, no edge.
  A receiver bound only to literals uses its declaration when it has one (R2 case 2), else keeps
  today's answer (FR-009: literals are no declaration or constructor).
  In C#, an outside type or a project type lacking the method keeps today's answer instead when
  the call's today's candidates are all extension methods (R6). With two or more types the existing T027 rules hold unchanged, except that a
  declared type now counts as a type.
- **Rationale**: the same rule for one type as for several, as spec FR-005 requires; no name
  fallback, so nothing is guessed.
- **Alternatives**: a new `narrowed_by` value such as `type` (rejected: FR-010, no new
  agent-facing value; `class` already means "through the receiver's class").

## R4. Looking up a declared type name

- **Decision**: a declared type resolves without the project-wide step:
  - Python: a name bound by an import of the file resolves only through that import (`atPaths`);
    nothing there means outside. Otherwise same file, then same module (`steps` without the
    project step), then the file's own star imports. An import path that finds no class follows
    re-exports through the project's own modules: the module's `from`/alias binding of the name,
    else (the module defining no such name) its star imports; nested imports are not followed,
    the chain is bounded and cycles end it, and a library or another project's module is never
    followed.
  - C#: a using alias resolves through it; otherwise the file, the enclosing namespace and its
    parent namespaces, then the namespaces of the file's `using` directives and of the project's
    `global using` directives. A qualified name (`A.B.T`) matches as a path suffix, as today.
  The resolver looks constructor values up the same way; only the linker keeps today's lookup
  (`projectTypes`, project step included) for constructor rows, so spec 004 links built on them
  do not change.
- **Rationale**: a declared `Session` imported from a library must never land on a project class
  `Session` (spec FR-006). For C# the chosen scopes are those the compiler searches.
- **Alternatives**: reuse `projectTypes` (rejected: its project-wide step resolves an imported
  library name to a same-named project type).

## R5. Types outside the project

- **Decision**: an outside type (R4 finds no project type) gives no in-project edge, unless its
  simple name is the simple name of an unresolved base reference of a type in the same project
  (phase 1 already resolves base references; the ones with no candidate are collected into a set
  per language and project). Then FR-008 applies (R6).
- **Rationale**: a project type deriving from an outside type means that type may be an
  interface or abstract base implemented here (the dependency-injection case); today's name
  match finds that implementation, so it is kept until spec 006.
- **Alternatives**: always no edge (rejected in the brainstorm, option a: loses correct edges);
  an `I`-prefix rule (option c: a naming guess, no Python equivalent).

## R6. Interface and abstract types keep today's answer (FR-008)

- **Decision**: `parser.Symbol.Abstract` marks a method with no body to dispatch to:
  - C#: every member of an interface; a method, property or event with the `abstract` modifier.
  - Python: a method decorated `@abstractmethod` / `@abc.abstractmethod` (also on
    `@property`-style stacks), or a method whose body is only `...`, `pass`, a docstring or
    `raise NotImplementedError` in a class whose bases name `Protocol`, `ABC` or use
    `metaclass=ABCMeta`.
  In the resolver, a typed call keeps today's answer when the bound type is a project interface,
  or the walk's targets are all abstract, or R5's outside-base rule holds, or (C# only) the type
  is outside the project or lacks the method and the call's today's candidates are all extension
  methods (static, first parameter `this`; the compiler binds such a call to one). An in-memory
  `parser.Symbol.Extension` flag, set by the C# extractor and never stored, marks them. The flag is stored in
  `symbols.abstract` (migration 014) for the join (R7).
- **Rationale**: a typed edge to a method without a body loses the implementation that today's
  name match finds; dispatch is spec 006.
- **Alternatives**: computing abstractness in the resolver from `Signature`/`Body` (rejected:
  the join in `lens-mcp` has no body text and no extractor; one flag set once serves both).

## R7. Links: typed way 3 for declared receivers, today's row as fallback

- **Decision**: in `classify`, a receiver whose effective types are declared (R2 case 2) gets
  `l.typed` (a qualified row over the types' targets) with `Declared` set, plus, at the same call
  site, the row today's rules give it: a way-5 member row for a field, a module-level name or an
  imported name; nothing for a parameter or a function-local name. In `internal/datalink`, a
  declared qualified row whose matched definitions are all abstract (or whose type is an
  interface, `symbols.abstract` on its members) is dropped and pins nothing, so the fallback
  decides; a declared qualified row that matches a concrete method pins the fallback (existing
  pinning). Constructor-typed rows are unchanged (case 1 never sets `Declared`).
- **Rationale**: matches spec FR-007 and FR-008 exactly ("today's row"), with the join deciding
  what only it can see (the library's definitions). `outbound_calls.declared` keeps every
  existing row's behaviour identical.
- **Alternatives**: decide in the resolver (rejected: it cannot see another project's kinds);
  drop the fallback (rejected: loses today's injected-interface links).

## R8. Diagnostic counts (FR-013)

- **Decision**: the resolver counts, per language and project, each call reference with a source
  symbol into exactly one bucket: `typed` (edge through a type), `typed_outside` (typed, no edge,
  type outside), `kept` (FR-008 kept today's answer), `by_name` (untyped, edge from the name
  steps), `no_edge` (untyped, no candidate or over the cap). `ResolveLinks` and `Resolve` return
  them through a new `Stats` value (an extra return value), and the indexer logs one
  `syntax resolution` line per language and project at info level. The counts are not stored in
  run metrics (FR-010: diagnostic only).
- **Rationale**: sizes the residue a later model-assisted stage would face (the owner's review of
  LLM-assisted resolution, spec Clarifications).
- **Alternatives**: storing them in run metrics (rejected: becomes a contract the TUI and
  `lens status` would show).

## R9. Tests and fixtures

- **Decision**: per declaration form, extractor tests in both languages; binder and resolver
  tests in `resolve_test.go` with hand-built `FileResult`s (single declared type, outside type,
  import-pinned name, interface and abstract fallback, outside-base rule, declared field with an
  outside assignment, constructor beats declaration, factory guard, chains untyped); linker tests
  in `outbound_test.go`; a join test in `internal/datalink/link_test.go` for the abstract
  fallback. SC-001/SC-002: a small synthetic project per language under
  `internal/syntax/resolve/testdata/receiver-types/` read by the real extractors in the external
  test package (like `fixture_test.go`), with expected edges in comments. SC-003: new consumer
  functions in `testdata/data-workspace` (`orders-svc` Python, `billing-svc` C#) with `expect:`
  lines, checked by `make smoke`. SC-004: run the existing suites; every changed expectation is
  listed in the PR with its reason. SC-005: compare `BenchmarkExtractAndResolve3000Facts` and
  `TestDataLinksPerf` before and after.
