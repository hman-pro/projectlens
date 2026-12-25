# ProjectLens Internals

Last verified against: `cmd/lens`, `internal/indexer`, `internal/syntax`, `internal/dataaccess`, `internal/datastore`, `internal/history`, `internal/mcpserver`, `internal/workspace`, `internal/tui`, `internal/storage`, `migrations/*.up.sql`, and `migrations/catalog/`, `internal/httpeval`, and `internal/httplink` on 2026-12-10 (the multi-language sections follow [`specs/001-multi-language-indexing/`](../specs/001-multi-language-indexing/); the workspace sections follow [`specs/002-workspaces/`](../specs/002-workspaces/); the data-access sections follow [`specs/003-shared-data-containers/`](../specs/003-shared-data-containers/) and [`specs/004-cross-repo-data-consumers/`](../specs/004-cross-repo-data-consumers/); the HTTP link sections follow [`specs/009-cross-service-http-links/`](../specs/009-cross-service-http-links/) and [`specs/010-honest-http-callers/`](../specs/010-honest-http-callers/); the model-table sections follow [`specs/013-django-model-tables/`](../specs/013-django-model-tables/), 2026-12-24).

This guide explains how ProjectLens works under the hood without requiring a code walk.

## Indexing Pipeline

The core code indexer turns a target repository's Go, C#, and Python source into searchable records and graph edges. Go goes through `go/packages` type information and a CHA call graph; C# and Python go through the tree-sitter syntax pipeline described [below](#syntax-pipeline-c-and-python).

```mermaid
flowchart TD
    Cmd["bootstrap / reindex / index-all"] --> Lock["writer lock<br/>mutating commands"]
    Lock --> Census["census.Walk<br/>discover .go/.cs/.py files"]
    Census --> Classify["classifier<br/>handwritten/test/generated/excluded<br/>per-language rules"]
    Classify --> Work["work list<br/>changed vs unchanged files"]
    Work --> Git["git state<br/>HEAD commit + checksums"]
    Git --> Parse["parser/go packages<br/>type info + symbols"]
    Git --> Syntax["syntax/csharp, syntax/python<br/>tree-sitter, all files every run"]
    Parse --> Files["store files"]
    Syntax --> Files
    Parse --> Symbols["store symbols<br/>names, kinds, packages, SCIP IDs,<br/>language, exported"]
    Syntax --> Symbols
    Symbols --> Orphans["delete orphan edges<br/>(keeps knowledge anchors)"]
    Symbols --> Chunks["symbol chunks<br/>signature + docs + body"]
    Symbols --> Graph["Go call/interface graph<br/>calls + implements"]
    Syntax --> Resolve["syntax/resolve<br/>calls + inherits + implements"]
    Graph --> Edges["polymorphic edges"]
    Resolve --> Edges
    Syntax --> Data["dataaccess.Recognise<br/>only with a data declaration"]
    Resolve --> Data
    Data --> Edges
    Chunks --> Summaries["file/package summaries"]
    Chunks --> Embeddings["missing chunk embeddings"]
    Edges --> Run["index_runs stage records"]
    Summaries --> Run
    Embeddings --> Run
    Run --> Unlock["release writer lock"]
```

### Code Stage

1. Census walks the target repo, finds `.go`, `.cs`, and `.py` files, and records C# (`*.csproj`) and Python (`pyproject.toml`, `setup.py`, `setup.cfg`, Django's `manage.py`) project markers. `manage.py` is the one marker that is also indexed as source. It prunes hidden directories and directories a global exclude pattern covers (by default `vendor/`, `third_party/`, `testdata/`, `node_modules/`) without reading them.
2. The classifier sets each file's language from its extension and marks it handwritten, test, generated, or excluded. The user's `index` config patterns apply to every language; the built-in C# and Python excludes, generated markers, and test rules apply only to files of their own language, so Go classification is unchanged. Rules and syntax: [`operations.md`](operations.md#index-configuration). Test and generated files are dropped from the work list.
3. The work list compares file checksums and git state so incremental runs skip unchanged files. A C# or Python file with an unchanged checksum still joins when its freshly parsed package or definition SCIP ids differ from the stored ones, which happens when a project marker (`.csproj`, `pyproject.toml`, `setup.py`, `setup.cfg`, `manage.py`) or a `python.projects` entry is added, moved, or removed. When any part file of a C# partial type is new, changed, or deleted, every part file of that type joins the work list so canonical ownership is recomputed. An incremental run with an empty work list is recorded as a no-op only when the latest code run completed with every language `ok`; after an interrupted or degraded run the pipeline runs anyway, which rebuilds the Go graph and re-resolves every syntax edge.
4. Parsing: Go uses package loading and type information. C# and Python use the tree-sitter extractors, which re-parse **every** C#/Python file on every run (not only changed ones) because resolution needs the full reference set. A C# or Python file that cannot be read or fails extraction (not merely contains syntax errors) degrades its language and is not stored: a new file gets no row, a changed file keeps its previous checksum and symbols, so the next run retries it.
5. Files and symbols are written first because chunks and edges point back to them. Each work file's old symbols are deleted (cascading to chunks and embeddings) and new ones inserted.
6. Orphan-edge cleanup deletes edges whose symbol endpoint no longer exists, for every provenance except `knowledge`. Knowledge anchors keep dangling, as before, until a re-anchoring feature exists.
7. Chunks are symbol-shaped in every language, not arbitrary token windows, and stay bounded before embedding.
8. Graph construction: the Go call graph emits `calls` and `implements` edges and runs only when the census found Go files; if it fails, the Go language is recorded as degraded and the run continues. Go `callgraph` and `parser` edges are replaced each run the same way, deleted just before the new set is inserted and only once the graph has built, so a failed build leaves the old edges. The syntax resolver replaces all `syntax` edges (see below).
9. Model tables, step 9a (every member): see [Model Tables Step](#model-tables-step).
10. Data access, logged as step 9b (only when the workspace declares `datastore.data`): see [Data Access Step](#data-access-step).
11. HTTP facts, logged as step 9c (every member): see [HTTP Facts Step](#http-facts-step); the workspace link step that uses them runs after the index commands ([HTTP Link Step](#http-link-step)).
12. Per-language results are written to the code stage's `index_runs.metrics.languages` (see [Per-language run metrics](#per-language-run-metrics)).
13. Summaries and embeddings are generated for missing work, depending on the command and provider configuration.

### Syntax Pipeline (C# and Python)

The pipeline lives under `internal/syntax/`. Design detail: [`specs/001-multi-language-indexing/research.md`](../specs/001-multi-language-indexing/research.md) and [`data-model.md`](../specs/001-multi-language-indexing/data-model.md).

| Step | Package | What it does |
|---|---|---|
| Extract | `internal/syntax/csharp`, `internal/syntax/python` (cgo) | Walk the tree-sitter syntax tree with an explicit scope stack (namespace, type chain, function chain). Emit language-neutral `parser.Symbol` records and runtime references (`call`, `base`, `import`). ERROR and MISSING subtrees are skipped and their siblings kept, so a file with a syntax error still contributes the symbols that can be recovered. Non-UTF-8 files are skipped with a warning. |
| Project roots | `internal/syntax` | C# project: the nearest ancestor holding a `*.csproj`. Python root: the nearest ancestor holding `pyproject.toml`, `setup.py`, `setup.cfg`, or a Django `manage.py` (it names `django.core.management` or `DJANGO_SETTINGS_MODULE`, has no `__init__.py` beside it, and is not in the `src/` of the project above); module paths are relative to `<root>/src` when the file is under it, otherwise to `<root>`. A project declared in `python.projects` replaces the markers in its directory and its import roots; a file's module path is the longest name an import reaches it by (its path behind `/.` when none does), and the extractor records each import under the module name it reaches through the roots ([rules](operations.md#python-import-roots)), so every later step sees one name per module. The code run's `python_projects` metric keeps the declaration and a digest of the modules on disk its roots offer, and a run that finds another value re-resolves. Files with no marker belong to an implicit repo-level project per language. |
| Partial types | `internal/syntax` | A C# partial class is one type symbol. The part whose file path sorts first is canonical (`roles = 1`); other parts are stored with `roles = 0`, and members of every part attach to the canonical type. Lookups, search, exported listings, and resolution use only `roles <> 0` rows. |
| Resolve | `internal/syntax/resolve` (pure Go) | Turns references into `calls`, `inherits`, and `implements` edges with `provenance = 'syntax'`. Each run deletes all `syntax` edges and re-inserts the full result, so unchanged files are re-resolved whenever candidate sets change. |

Symbol identifiers follow SCIP descriptor style, with the project key in the manager slot so identifiers stay unique across projects (`csharp services/billing/Billing.csproj Acme.Billing . InvoiceService#Charge(Invoice,decimal).`, `python services/billing billing.service . make_service().`; files outside any project use `.`); the full grammar, including overloads, nested scopes, and the `[n]` collision suffix, is in [`contracts/scip-ids.md`](../specs/001-multi-language-indexing/contracts/scip-ids.md). The `exported` flag is `public` (with every enclosing type public) for C#, and "no leading underscore, or listed in a literal `__all__`" for Python.

Not recorded in this pipeline: import edges (imports are only a narrowing input), test code, SQL strings in C#/Python code, and cross-service dependencies (HTTP, gRPC, queues, generated clients). Declared document-database access is recorded by the [data access step](#data-access-step), and tables reached through Django or EF Core models by the [model tables step](#model-tables-step).

#### Resolution rules

For each reference, candidates narrow in this order. The **first** step that yields at least one candidate decides the set; later steps are not consulted.

| Step | `narrowed_by` | Candidates |
|---|---|---|
| 1 | `class` | For `self.`/`this.`/`base.`/`super()` and unqualified member calls: members of the enclosing class and its known bases (transitively). |
| 2 | `file` | Symbols with that name declared in the same file. |
| 3 | `module` | Same Python module or same C# namespace. |
| 4 | `import` | Symbols in modules or namespaces the file imports (Python `alias.name` and `from m import name` resolve directly). |
| 5 | `project` | Symbols with that name anywhere in the same project. |

A call whose receiver is declared as an interface or abstract class skips the steps and gets `narrowed_by = declared`: the declared type's own abstract method ([Interface dispatch](#interface-dispatch)).

A receiver whose bindings give it two or more types in the project (`self.x = A() if c else B()`, `x: A | B`, a parameter `db: A | B` or a field assigned one, a field assigned different types across its class, bases and subtypes) skips the steps: its candidates are each bound type's member, found through that type's bases (`narrowed_by = class`), and a bound type outside the project or without the member stores nothing. The extractors collect these binding facts (`Assigns`, `Locals`, `Fields`) in every run, so the edges do not depend on a data declaration (spec 004 T027).

Every step is filtered to the same language **and** the same project; there is no step beyond the project, so a syntax edge never crosses a language or project boundary. A qualifier naming a type (`Foo.Bar()`) first narrows to members of `Foo`. Call references match callable kinds (method, func, constructor, delegate); base references match type kinds.

| Candidates after narrowing | Stored |
|---|---|
| exactly 1 | one edge, `confidence_class = 'inferred'`, `confidence = 0.8` |
| 2 to `resolution.ambiguity_cap` (default 5) | one edge per candidate, each `ambiguous`, `confidence = 0.8 / n` |
| 0, or more than the cap | nothing |

Two spec 011 extractor changes also move receiver typing, so edges can change: a name assigned a concatenation (`"a" + b`) counts as a literal value, like a string, rather than an unknown one; and a Python `match` capture is a binder with no recorded value, so a name a `case` captures is no longer typed by its other bindings alone.

Each syntax edge's `properties` carries `{"candidates": n, "narrowed_by": "<step>"}`, so its trust is auditable. Edge types: `calls` (method/function to method/function/constructor), `inherits` (class to base class; every Python base), and `implements` (C# class, struct, or record to an interface, decided by the target symbol's kind).

Go edges keep their `callgraph`/`parser` provenance and do not use these rules. Each Go edge matches its symbols by exact SCIP id, built from the declaring file's directory, the receiver, and the name, and looked up among `language = 'go'` symbols only. A generic instance resolves to its generic declaration. There is no fallback: an id with no symbol row stores no edge (logged as `no_symbol_row`), and a call made inside a closure stores none either. A receiver with several type parameters is written as in source (`*Cache[K, V]`); before 2026-11-30 the id held the literal `*ast.IndexListExpr`, which collided across types, so those symbols' SCIP ids changed. ProjectLens itself has no such receiver.

#### Typed receivers

Design: [`specs/005-receiver-types/`](../specs/005-receiver-types/) (research R1-R8). The binder (`internal/syntax/resolve/bindings.go`) types a call's receiver from declarations as well as constructors. A receiver is a bare name, `self.x` or `this.x` (Python `self`, C# `this`), or a bare C# field name; a longer chain (`a.b.m()`, `f().m()`) stays untyped, so its call uses the steps above.

- **Effective type.** If every value a name may hold has a known type (a constructor, a literal, or a typed parameter or local assigned to a field) and at least one is a constructor or such a typed name, the value types win (literals alone are not enough: a declaration then types the name, else today's answer stands), so spec 004 answers do not change (`IStore s = new SqlStore()` is `SqlStore`). Otherwise its declared types are used: Python annotations on parameters, locals, module-level names, class-body and `self.x` fields; C# parameter (primary-constructor ones included, visible to every member of the type), typed local, field and property types; an untyped or outside assignment (`obj.db = ...`) does not remove a declaration. Otherwise today's rules apply. `var`, `object`, `dynamic`, `Any`, type parameters and `type[T]` are untyped; `T?` and `Optional[T]` are `T`, a subscripted generic is its head. A Python capitalised call naming a project function and no project class (a factory) counts as an unknown value, not a constructor.
- **One type resolves like several.** Each effective type, from a declaration or a constructor, is looked up (below) and walked with its project bases for the method; the candidates keep `narrowed_by = class` and the edge labels do not change. A type that is a project interface, or whose walk finds only abstract members, resolves to its own abstract method (`narrowed_by = declared`, [Interface dispatch](#interface-dispatch)); one that lacks the method but has a base outside the project gets a `dispatch_calls` row and no edge, and the reader looks above it. Else a type outside the project, or a project type whose hierarchy lacks the method, gives no edge: nothing falls back to the name steps. The one exception is C#: there either case keeps today's answer when today's candidates are all extension methods (static, first parameter marked `this`), because the compiler binds such a call to an extension method; any other candidate leaves no edge.
- **Declared-type lookup (R4).** There is no project-wide step, so a `Session` imported from a library never lands on a project class `Session`. Python: a name an import of the file binds resolves only through that import (nothing there means outside), else the file, then the module, then the file's own star imports. An import path that finds no class follows re-exports through the project's own modules, as Python does: the module's `from a import X [as Y]` or `import a.b as Y` binding of the name, else, when the module does not define the name itself, its star imports. Nested (function-level) imports are not followed, the chain is bounded and a cycle ends it, and a library or another project's module is never followed, so a name it re-exports stays outside. C#, in compiler order: types nested in the enclosing class chain (nested types are found nowhere else), the file's top-level types, the enclosing namespace and its parents, a using alias, then the file's `using` namespaces and the project's `global using`. The resolver looks constructor values up the same way; the linker keeps the project-wide lookup for constructor rows.
- **Outside types (R5).** A type that finds no project type gives no edge, unless a project type in the same language and project lists its simple name as a base that resolved to no project type (a dependency-injected interface or base implemented here). Such a call stores no edge either: its name-matched candidates go to `dispatch_calls`, and the reader decides.
- **`symbols.abstract`.** Set by the extractors: every C# interface method, property or event without a body (a default body is not abstract), and every `abstract` method, property or event; a Python `@abstractmethod` method, or a body that is only `...`, `pass`, a docstring or `raise NotImplementedError` in a class whose bases name `Protocol` or `ABC` or use `metaclass=ABCMeta`. Go symbols are never abstract.
- **Links.** A receiver whose types come from declarations gets a `declared` qualified outbound row over the targets of each type outside the project (a project type gives none); a constructor-typed row is never `declared`. A field, a module-level name or an imported name also keeps today's `member` row at the same site; a parameter or function-local name has the declared row alone, and an untyped one still has none. The join ([Cross-repository links](#cross-repository-links)) drops a declared row whose matched definitions are all abstract, so the member row decides; it pins its site (hiding the member row) only on a concrete match; and, matching nothing, counts as unmatched only when no member row shares its site.
- **Diagnostics.** The resolver counts each call reference with a source symbol once, and `lens index` logs one `syntax resolution` line per language and project ([operations](operations.md#index)). The counts are not stored or served.

#### Interface dispatch

Design: [`specs/012-interface-dispatch/`](../specs/012-interface-dispatch/) (research R1-R12). A member stores what its own syntax says; the implementations are worked out at query time over every member, so no answer depends on indexing order.

| Part | Where | What it does |
|---|---|---|
| Facts | `internal/syntax/resolve/dispatch.go`, `internal/indexer/dispatch.go` | Every base of every type (`type_bases`) and every call on an abstract method or on a type outside the project (`dispatch_calls`), written whole by each code run with a new token (`dispatch_meta`). `symbols.explicit_interface` marks C# explicit implementations. A member with missing or old facts re-resolves its edges on the next run, changed files or not. |
| Implementations | `internal/dispatch` (pure Go) | Builds one type hierarchy per language from all members' facts and gives, for an abstract method, the nearest concrete method of each type below it, inherited bodies and C# explicit implementations included. It also says whether the answer is certain: a guessed base link, an implementation outside the workspace or a member without current facts makes it not certain. |
| Cache | `internal/mcpserver/dispatch.go` | The hierarchy is kept per workspace and rebuilt when a member's token changes. |
| Symbol context | `internal/mcpserver/handlers.go` | Callers and callees get the dispatched hits; at the same depth a direct hit beats a dispatched one. |
| Data answers | `internal/datalink`, `internal/mcpserver/datalinks.go` | A certain dispatch is one more step of the caller walk and counts as a hop. Several implementations that all reach the same containers and directions count as one; otherwise the call is an unresolved call. Implementations `datastore.data.exclude` removes do not count. |

The CLI and search routing read stored edges and are not dispatched.

#### Per-language run metrics

The code stage's `index_runs.metrics` gains `languages: {<lang>: {files, symbols, edges, status, reason?, dropped_edges?}}`, with `status` one of `ok`, `degraded`, `failed`. `dropped_edges` appears only when nonzero: resolved C#/Python edges skipped because an endpoint's SCIP id is declared by more than one file (for example `app.py` and `app/__init__.py` in one project). Languages with zero files are omitted. MCP `index_status` exposes it as top-level `languages`, `lens report` renders a per-language line, and the TUI runs panel shows it generically. A repository with no supported source files completes and says so instead of reporting a silent success.

### Model Tables Step

Runs inside the code stage for every member, after the syntax edges and before the data access step; it needs no declaration. What users see: [`operations.md`](operations.md#model-tables). Design: [`specs/013-django-model-tables/`](../specs/013-django-model-tables/) (research R1-R8), [`specs/014-efcore-model-tables/`](../specs/014-efcore-model-tables/) (research R1-R8), [`specs/015-efcore-generic-bases/`](../specs/015-efcore-generic-bases/) (research R1-R9) and [`specs/016-efcore-open-repositories/`](../specs/016-efcore-open-repositories/) (research R1-R9). The step runs both readers and merges their results.

| Part | Where | What it does |
|---|---|---|
| Facts | `internal/syntax/python` | Calls also record that they are inside a longer chain, the full receiver chain when it is deeper than the expression tree, and what a loop target or an unpacked name comes from. |
| Models | `internal/dataaccess/django_models.go`, `django_classes.go` | A class is a model when its bases, followed through imports and re-exports over all projects of the member, reach Django's `Model` or one of Django's abstract models. The table name follows Django's rules for `Meta`, abstract parents, proxies and app labels. Test files and `migrations` packages are left out. |
| Accesses | `django_access.go`, `django_continued.go` | Each chain is read whole, from its root. Names are looked up by Python's scope rules, and a name holds what all its bindings in the function allow. A query set in a variable continues in the same function, and a start that a later chain continues is not reported twice. |
| Project methods | `django_managers.go`, `django_methods.go` | The direction of a manager, query-set or model method the project defines comes from its body, following further project methods to a fixed depth: a write if the body writes the model, a reference if it may write it through something nobody can read (`rows[0].delete()`, `on_commit(self.purge)`), else a read if it queries it, else a reference. The return statements of a manager or query-set method show whether it gives a query set or a row of the model. |
| EF Core | `internal/dataaccess/efcore`, trees from `internal/syntax/csharp` | Reads a light syntax tree (`syntax.Node`, no cgo) of the member's C# files. `types.go` and `contexts.go` find the classes, contexts and sets; `snapshot.go` and `mapping.go` the tables; `files.go` leaves out files that cannot reach a context; `values.go`, `eval.go` and `calls.go` evaluate each function: what an expression holds (a query, a row, an entry, a context) and what a call does to it. An access is recorded where the code names the set. |
| EF Core, generic bases | `efcore/closings.go` | A generic class is walked with its type parameters open. A function whose access is to one of them is walked again for each closing class: the class whose own base list gives the parameter a type. Only accesses to an entity that class gives are kept, so a class in between that fixes one of two parameters serves its own. A closing class is left out when a class below the base overrides the function and no function that runs calls it through `base`. A set that is only stored in a member, compared with null or returned by a property makes no access. |
| EF Core, generic repositories | `efcore/uses.go`, `efcore/implement.go` | A call, property or indexer on an object whose declared type is a generic type of the member with its arguments written out (`IRepository<Order>`) is a use that names the entity. `implement.go` finds the classes behind it: the class itself, else registrations, else implementing classes, with type arguments matched. The function is looked up as C# does: overloads from the declared type upwards, then the last override of the one meant, or what implements it when an interface declares it. Its body is walked for the use with the type parameters bound to its arguments; accesses to the entity move to the calling function and what is returned goes on there; a repository of a fixed entity held inside (`IRepository<Audit>` in `Service<T>`) stays with the function that holds it. A class that writes the entity out is not walked. Several classes give what they have in common. A walk is remembered by type, function and shape of the arguments; depth and steps are bounded as for project methods. `files.go` also reads files that name such a type. |
| Store | `internal/indexer/modeltables.go`, `internal/storage/modeltables.go` | `ReplaceModelTables`, one transaction: upsert the tables (ids stay stable), replace `mapped_models` and the `orm` edges, delete tables no model maps, write `model_tables_meta`. One edge is kept per (source, table, edge type), the most certain first, then the smallest line; a reference is dropped when the same source reads or writes the table. `properties.for_classes` holds the closing classes behind any edge of that source and table, on each of its edges, or is absent when one access is the function's own. A source without a stored symbol, or whose SCIP id several files declare, is skipped and logged. |

- **Unknown, never a guess.** A name with an unreadable binding, an import the member does not hold, or bases that disagree gives no table name or no access; the access is counted by reason when it is known to be one. Following names, ordering base classes and reading method bodies each have a fixed work budget per question, so hostile or generated code cannot make the step slow without limit. When a budget runs out, the table name is unreadable, the model is unknown or the direction is a reference. A remembered answer is charged again to each question that uses it, so what fits in a budget does not depend on the order of the questions.
- **When it runs.** Every code run that has work replaces the facts whole. A run with nothing to do stores them only when the version in `model_tables_meta` is missing or old, or when the member's EF Core snapshots changed (`metrics.snapshots` is their digest; snapshots are generated files and never enter `files`). A member with no source files stores empty facts, so it reads as zero tables, not as unknown.
- **The join runs when a tool answers.** `joinModelTables` (`internal/mcpserver/data.go`) gives a mapped table the kind and name of the member's migration table of the same name. Without an exact match it takes the one migration table with that name apart from the schema, provided migrations and models together give the name at most one schema. `get_data_context`, `list_data_containers` and `get_symbol_context` share it, so stage order does not matter and nothing joined is stored.
- **No spreading.** `orm` edges are never helpers in the [cross-repository join](#cross-repository-links), so callers of an accessing function are not listed.

### Data Access Step

Runs inside the code stage, after syntax resolution, on every run of a workspace whose config declares `datastore.data` (declaration: [`operations.md`](operations.md#data-containers); design: [`specs/003-shared-data-containers/`](../specs/003-shared-data-containers/)).

| Step | Package | What it does |
|---|---|---|
| Facts | `internal/syntax/csharp`, `internal/syntax/python` | The extractors emit, within the existing walk and in every run, `Calls` (every call expression as a small expression tree: name, attribute, call, subscript, string, concat, depth-bounded; each call also records the line and byte column of every argument), `Constants` (class-body string constants), `Assigns` (simple-name assignments), `Locals`, `Fields` and `Returns` (the resolver types receivers from the first three; HTTP value sets use all of them). Spec 011 removed `FileContext.Facts`, so a run without a data-access declaration no longer skips `Calls` and `Constants` (spec 003 SC-005 allowed that skip). |
| Compile | `internal/dataaccess` | `Compile` turns the declaration into lookup maps and merges the built-in SDK defaults of kind `cosmos`. |
| Recognise | `internal/dataaccess` (pure Go) | `Recognise(files, calls, decl)` binds receivers to declared access classes (`self` in the class, `inner` attributes, a local `x = Class()`, else the method name: one declaring class binds it, several give one `ambiguous` access per candidate database up to `resolution.ambiguity_cap`, more give the unknown database `''`; a string literal counts only on a bound receiver, and a literal given to a name-bound getter is `ambiguous` over the kind's databases), reads the container argument (a catalog member, Python `Catalog.member.value` included, or a string literal), and emits accesses: access methods, SDK methods on a container object (getter call, subscript, delegate, local alias), literal SDK calls, and references. Callers of a helper that accesses a container, up to 3 hops over this run's `inferred` `calls` edges, get `inferred` accesses with `via`. It also returns the member's catalog values and the declaration entries that matched. Excluded classes, modules and paths, the catalog's own file, and test code (never parsed) contribute nothing. |
| Store | `internal/storage` | `ReplaceDataAccess`, one transaction: upsert this run's nodes (ids stay stable), replace `data_catalog_values`, replace the `data_access` edges, delete `origin = 'code'` nodes no edge references. |
| Metrics | `internal/indexer` | `index_runs.metrics.data`: `accesses`, `extracted`, `inferred`, `ambiguous`, `references`, `matched_decls`, `outbound_calls` and `reexports` (rows stored by the [link step](#cross-repository-links)). `index_status` adds `unresolved` at query time and derives `data_declarations_unmatched` from `matched_decls`. |

An incremental run with nothing to do still runs the step (from a fresh parse and an in-memory resolve), so a declaration change applies without a full reindex. Without a declaration the step logs `data access: no declaration, skipped` and deletes rows an earlier declaration left; a member with no source files clears them too.

#### Cross-repository links

Design: [`specs/004-cross-repo-data-consumers/`](../specs/004-cross-repo-data-consumers/) (research R1-R9). A member stores only its own facts; the join happens when a tool answers, so a library re-index changes every consumer's answer and indexing order never matters.

| Part | Where | What it does |
|---|---|---|
| Outbound calls | `internal/syntax` resolvers, `internal/indexer/data.go`, table `outbound_calls` | While resolving a project's calls, each call left external whose target could be in another project becomes one row per call site. `qualified` rows name the pinned module or type (`m:x`, `m:T`; one target per C# `using` namespace); `member` rows are untyped receivers (a field, `self.x` / `this.x`, a module-level name or one imported from the project's own modules) with `m:*` targets over the file's imported modules and namespaces (one the project also declares included) and `local_candidates` for the project's same-named methods. A field or name whose every binding has a known type is pinned like a typed local: one library type gives a `qualified` row, a literal, builtin collection, own or third-party type gives none. A receiver bound to two or more types stores `bound_types` and is never linked. Parameters and function-local names with neither a constructor nor a declared type store nothing; one with a declared type gets a `declared` row ([Typed receivers](#typed-receivers)). Rows exist only when the workspace declares `datastore.data`; without it they are cleared. |
| Re-exports | `python_reexports` | Targets are rewritten through the re-export rows, recursively, with a visited set and a depth cap of 8. A wildcard rewrites only names its target module binds. |
| Exclusion | `symbols.data_excluded` | Migration 013 column set by the data step for definitions that `datastore.data.exclude` or a catalog file removes. Excluded definitions are never link targets and pass nothing to their callers. |
| Join | `internal/datalink` (pure Go, no cgo; `lens-mcp` imports it), `internal/mcpserver/datalinks.go` | Helpers are the `extracted` or `inferred` read/write lines with fewer than 3 hops. Each member's outbound calls named like a helper, its re-exports and its definitions are fetched by bounded fan-outs, targets expanded, and definitions grouped across members (same-named C# overloads of one type in one file are one group, linking only when they reach the same containers and directions). Exactly one group links; several are unresolved; none is counted only for a qualified call whose module or type some member defines. |
| Callers | `calls` edges | From a linked call the consumer's own `inferred` `calls` edges are walked backwards up to `3 - helper hops - 1` levels, so each reached symbol gets a line at its call into the next one. Total `hops` = the helper's hops + 1 for the boundary + the consumer level. |
| Merge | `internal/dataaccess` `Preferred` | A stored line beats a linked one for the same repo, source and direction (extracted, ambiguous, smallest line, fewest hops). |

Syntax `calls` edges gain a `line` property (the first call site of the caller and callee pair; additive). Edges stored before it use the symbol's first line.

### HTTP Facts Step

Step 9c of the code stage (`internal/indexer/http.go`; design: [`specs/009-cross-service-http-links/`](../specs/009-cross-service-http-links/) research R1). It runs for every member, whether or not the workspace declares `datastore.data`.

| Part | What it does |
|---|---|
| Reads | `httpeval.LoadCorpus` loads the member's indexed, non-test, non-generated source from the checkout (a file whose content no longer matches its indexed checksum is skipped and counted) and the config values git tracks (`appsettings*.json`, `*.yaml`, `*.yml`, `*.toml`; `.env*`, untracked files and symlinks never). Only URL-like config keys are kept. |
| Extracts | `httpeval.ExtractFacts` finds endpoints (routes and handlers, router prefixes composed), outbound calls (with the wrapper function, when a call goes through one) and config values. Every text kept for display or for a prompt goes through the redactor first: URL userinfo and query tokens are stripped, excerpts masked. |
| Stores | `ReplaceHTTPFacts` replaces the member's facts whole in one transaction: `http_endpoints`, `http_calls`, `http_config_values` and the single `http_facts_meta` row (commit, `extractor_version`, extraction time, metrics). No meta row means the member has no HTTP facts. |
| Failure | A failure is logged and recorded as a failed `http_facts` stage run; it never fails the code run, and the member keeps its previous facts. |
| No-op path | A run with no changed files still stores facts when the member has no meta row or its `extractor_version` differs from the current `httpeval` version (extractor plus redactor version), so an old member gets facts on a plain `reindex`. A member whose census finds no supported files stores empty facts (tracked config still counts). |

**Path facts (spec 010).** Each stored call's `caller` JSONB holds a `Resolution` (`internal/httpeval/types.go`) computed once at extraction, so the link step and the callers answer never read a checkout. Besides `Full`, `Host` and the literal `Segments`, it carries the path facts: `State` (`resolved` when `Full` is set, `partial` when only literal segments are known, else `unresolved`), `Pattern` (the call's path with `*` for each opaque part, no scheme, host or query; empty when resolved, and an empty pattern means `*`), `Source` and `SourceName` (where the first opaque part came from: `parameter`, `local`, `field`, `call_result` or `unknown`, and the identifier visible in `url_expr`), and `BaseKey` and `BaseHost` (the config key and host the leading variable resolved through, used by the host map). Extractor version `2` writes them; a call from version `1` facts derives its state from `Full` and `Segments` and has source `unknown`, and its member reports `path_sources: false` in the run summary until it is re-indexed. A change that alters a `Resolution` must bump `ExtractorVersion`.

#### Caller value sets (spec 011)

A call whose URL the text rules cannot finish gets a *value set*: every value the member's own code can give the URL argument, or a reason it cannot list them. Design: [`specs/011-caller-value-sets/`](../specs/011-caller-value-sets/) (research R1 to R9). Code: `internal/syntax/resolve/values.go` (forms, fields, module names), `params.go` (parameters), `escapes.go`, `callresult.go`, `ctorassign.go`.

- **Where.** The evaluator reuses the receiver binder's indexes (assignments, locals, fields by type, class hierarchy) and the resolver's per-reference call candidates. `internal/indexer` runs it inside the HTTP facts step and hands the result to `httpeval` through a cgo-free `ValueSource` interface that `httpeval` defines (`ValueSets([]ValueQuery) []ValueSet`), so `httpeval`, `httplink`, `mcpserver` and `storage` import no tree-sitter. The indexer passes a source for every member; `httpeval` answers a Go call itself, open with `path_open_reason: go`. `lens eval-http --reextract` passes no source, so every call stays open with no reason, as in spec 010.
- **Hand-off key.** A query names the file plus the line and byte column of the URL argument's first byte (`Call.ArgPos` on the syntax side, the offset `httpeval` already has for a raw call). A query matching no argument, or more than one, is open with `ambiguous_call`. A byte column survives CRLF files, which offsets into joined text would not.
- **Forms.** The first form followed becomes `path_source`: `local`, `field`, `parameter` or `call_result`. Literals, leaves, class constants and Python module-level names have no form.
- **Parts.** Literals, f-strings, `+`, C# interpolated and verbatim strings, `.format(...)` and `string.Format(...)` are parts of a value, and a value is the product of its parts. A part the bindings do not explain is a *leaf* (for example `settings.API_URL`) that `httpeval` resolves exactly as it resolves an operand today (path constants, tracked config) or turns into `*`. A placeholder with a format spec, conversion, alignment or `=` (`{x:>8}`, `{x!r}`, `{x=}`) is `*`, and so is `%` formatting. Decimal integers and booleans render as their text; any other literal is `*`. Null (`None`, `null`) is no path as the whole value; as a part it is `""` in C# (string concatenation) and `*` in Python. A Python builtin such as `str(x)` is `*` as a part; it, or a literal other than a string, as the whole value opens the set.
- **Locals.** Every assignment to the name in the calling function, order ignored; a conditional gives both branches. A Python import of the name inside the function adds the imported name as a leaf. A binder with no recorded value opens the set: a loop, `with`, `except ... as`, comprehension, walrus or tuple target, a Python `match` capture, a C# `out`/`ref` argument, a deconstruction, an augmented assignment, `??=`, and C# `++`/`--` (through `(x)` or `x!` too).
- **Python module-level names.** A bare name a function does not bind is followed to the module level (no form, own). It opens on `global` or `nonlocal` of the name anywhere in the file, on `m.n = v` from another module, on a module-level loop, `with`, comprehension, walrus or `match` binder, on a name bound by nothing written, and on a variable an enclosing function binds (a closure). A name the module both assigns and imports (`try: from m import n` / `except ImportError: n = v`, or a star import), or that an import inside the calling function or a function enclosing it binds, gives the assigned values plus the imported name as a leaf. A name only imported is a leaf.
- **Fields** (`self.x`, `this.x`, a bare C# member): every binding across the type's hierarchy, each evaluated in its binding's scope. The hierarchy is the type, its project bases and its project subtypes, transitively; types of another project of the member linked by a base name the project does not have are walked too (up from every type of the hierarchy, down from the type itself), and any binding of the name there opens the set. It also opens on a binding through another object (`x.f = v`, a C# object initializer of a type outside the initializer's project, a `with` expression), on a write of no recorded value (augmented, `++`/`--`, `out`/`ref`, deconstruction), on a C# property with a computed getter in the hierarchy, on a Python method or property of the name in the hierarchy, and on no valued binding. A Python class-body name opens when a type of the hierarchy may get a constructor the member's code does not show, which takes it as a keyword (dataclass, pydantic, attrs, `NamedTuple`, a metaclass's `__call__`): a class decorator, a base outside the type's project that is not inert (`object`, `ABC`, `Protocol`, `Generic`), a class argument other than a base name (`metaclass=M` except `ABCMeta`, `six.with_metaclass(...)`, `**kw`), or an `__init_subclass__`. A C# field or auto-property without an initializer contributes null, unless every constructor of the class assigns it before anything can read it (no base, no primary constructor, a top-level assignment nothing before it may skip or reach the field through).
- **Class constants.** A class-body string constant (Python `X = "..."`, C# `const`) whose declaration is the only binding of the name in the hierarchy is its literal, and counts as own. It opens on the same triggers as a field (another binding through another object, a write of no recorded value, a type in another project binding the name, a Python method of the name or a built constructor).
- **Parameters.** The arguments every call site of the function in the member passes (each call reference's final candidates; a call of a method it overrides; for a Python `__init__`, a construction of a subtype without its own `__init__`), else the default, followed at most 3 hops (`MaxHops`). Hop 1 of a wrapper caller is the query's bound argument, the caller's own expression (own). A wrapper call site reached only through an `ambiguous` call edge is open (`ambiguous_call`): the call may reach another candidate of the name. When two callers share an id (member, file and line) and compute their values from different raw calls (another wrapper or URL expression), the first is kept with an open set (`ambiguous_call`). A Python receiver that may hold the type or an instance binds the arguments both ways (with and without `self`). The set opens when something the member's code does not show may call the function: a non-inert base outside the type's project above its type, a Python decorator other than `staticmethod`, `classmethod`, `abstractmethod`, `override`, `cache`, `lru_cache` or `wraps`, a module-level rebinding of it, a call of its name in another project, a call on an interface or abstract type that may run it and is not one of its call sites ([Interface dispatch](#interface-dispatch)), a dunder method, the function escaping (below), or a construction the index does not see (a C# subtype's `base(...)`, `this(...)` chaining, a target-typed `new(...)`, `typeof`/a type argument, Python `cls(...)`, `type(x)(...)`, `x.__class__(...)`). A variadic parameter, a parameter with no call site (`no_call_site`) and a C# accessor's `value` are open. A C# primary-constructor parameter is a parameter of the type's constructions; a member body's read opens when another member of the type assigns or writes the name without declaring it (the captured parameter holds that value everywhere), and in a positional record also when a `with` expression, an object initializer or any other write may set the property (an initializer reads the parameter itself).
- **Escapes.** A function or class used as a value opens its parameters (a class: its constructor's). The sources are name-based: names in recorded expressions, Python `Uses` (every name read as a value), a token scan of C# source text (it over-opens on comments and strings, never under-opens), `getattr` with a computed name, `__dict__`, and `eval`, `exec`, `globals`, `vars`, `locals`, `__import__`.
- **Call results.** Every `return` of the call's project candidates, parameters bound to the call's arguments, one hop; `return None` adds nothing. No return, a `yield`, a decorator other than the plain ones above, a module-level rebinding of the function and recursion open the set. A call with no project candidate is a leaf; as the whole value it is open `library_call`.
- **Closed means what the member's code shows.** A set is closed only when every binding it follows is listed, and has at most 16 values (`MaxValues`; more is `too_many_values`). Open reasons: [operations](operations.md#cross-service-http-links). Library code is not member code: library runtime behaviour (a settings class reading the environment, configuration binding) does not open a set, and values from outside the member (a caller in another service, configuration) are not seen, which is why `not_fit` is a part of the answer and not an exclusion.
- **Own (`own_local`).** Closed, and nothing but literals, leaves, class constants, Python module-level names, the calling function's own locals and a wrapper's hop-1 argument were followed (no field, deeper parameter or call result).
- **State.** One fully literal own value is `resolved`; any other closed set is `several`; an open set keeps the spec 010 text state (`partial` or `unresolved`). `Resolution` gains `Closed`, `Values`, `Patterns` (sorted, deduplicated, redacted), `OpenReason`, `OwnLocal` and `ValueSets`; `ExtractorVersion` is `4` (`3` was an earlier build of this feature), so every member re-extracts once, and a version 2 call reads as before with `value_sets: false`.
- **Linking.** The rules decider links a `several` call only when it is `own_local`, every value's path is known from the root (a value relative to an unknown base, pattern `*/...`, decides nothing: `jobs` may be `/api/v2/jobs`) and every value reaches one endpoint (a catch-all route never counts); a closed set's shortlist ranks the endpoints some pattern can reach first and keeps the rest in today's order; a `several` call is placed by the host map, or matched only when every value has the same host (case-insensitive). A field the text rules once matched through a config key name can now be `several` and no longer rule-matched.

The stage run's metrics carry `files_read`, `files_skipped_changed`, `files_skipped_missing`, `endpoints`, `endpoints_folded`, `calls`, `config_kept`, `config_dropped`, `urls_stripped` and `excerpt_redactions`.

### HTTP Link Step

The link step (`internal/httplink`, pure Go: `lens-mcp` and `lens-tui` can import it, since it never reaches `internal/indexer` or tree-sitter) turns the members' stored facts into the workspace's link set. It reads each member's facts from the member schemas, never a checkout, and writes only to the catalog ([Catalog Tables](#catalog-tables)). Commands and output: [`operations.md`](operations.md#cross-service-http-links). Entry: `cmd/lens/links.go` (`lens index-links`, and the hook that runs it after `bootstrap`, `reindex` and `index-all`).

```mermaid
flowchart LR
    Facts["member facts<br/>http_endpoints, http_calls,<br/>http_config_values"] --> Step["link step<br/>lock, outcomes, cache"]
    Step --> Catalog["catalog<br/>http_link_* tables"]
    Catalog --> MCP["get_http_links<br/>get_symbol_context.http<br/>index_status"]
```

1. **Lock.** The step holds a Postgres advisory lock on the catalog (`pg_advisory_lock` of the catalog schema and `:http_links`, on its own connection); a second step waits. The catalog pool therefore needs two connections.
2. **Load.** Each active member's facts are read in slug order with calls ordered by id. A member without a meta row, without the fact tables (not migrated) or without a database (not ready) is listed as `no_facts`, and contributes nothing.
3. **Outcomes, in this order**, per call: *external* (the resolved host is named by no member's config), *matched* (the rules pick one endpoint of the call's shortlist; an endpoint in test-double code never settles a call, so it stays a candidate for the model: `httpeval.IsTestDouble`, any path segment with a whole token fake, fakes, mock, mocks, stub, stubs, test, tests, testing, fixture, fixtures or testdata); nor does a catch-all route (`{x:path}`, `{*x}`, `{**x}`, `{x...}`, `<path:x>`), which fits any path, the model (below), otherwise *unresolved*. A call with no candidate endpoint is plainly unresolved: no model question, no note. The shortlist is at most 20 endpoints in rank order, de-duplicated by endpoint identity (`<member>|<normalised route>|<handler>`); it is stored in `http_link_candidates` for every non-external call.
4. **Model step.** The digest of the configured model is read once from the service's `/api/tags`; an unreachable service or a missing model makes the model unavailable for the run (`cannot connect`, `model not found`), as does a service without the `/v1/systemone` route on the first decision (`no /v1/systemone route`, a stock Ollama). Each call the rules left open is looked up in the **decision cache** by key, else asked. The key is the sha256 of the cache version (extractor plus redactor version), the decider prompt version (`httpeval.DeciderPromptVersion`), model name, model digest, the caller's material (caller, wrapper and config sections of the prompt) and the candidates in rank order, each as its identity plus its sorted methods. A change in the member that makes a call re-asks only that call, as does a candidate's method change; an endpoint moving lines in another member does not. A new digest (a different model build) misses the cache. Errors are never cached.
5. **Cutoff.** A model choice whose probability is at or above the cutoff recorded for the model's name and digest is `model_linked`; below it, or when none is recorded, `possible`; the choice `none` is `unresolved` with the score kept. The cutoff table is `internal/httplink/cutoff.go`, measured per model and digest with the evaluation harness (`lens eval-http`, [`bench/eval-http-oss/`](../bench/eval-http-oss/README.md)); it requires a minimum number of choices at or above the cutoff and precision confirmed on held-out cases, otherwise the entry has no cutoff.

   | Label | Provenance | `confidence_class` | Confidence |
   |---|---|---|---|
   | `matched` | `http_rule` | `inferred` | 1.0 |
   | `external` | `http_rule` | `inferred` | 1.0 |
   | `model_linked` | `http_model` | `inferred` | the score |
   | `possible` | `http_model` | `ambiguous` | the score |
   | `unresolved` | none | none | the score when the model chose `none`, else none |
6. **Breaker.** Three consecutive decisions failing with a timeout or a lost connection stop the model step for the rest of the run (`model.reason` `3 consecutive timeouts or connection failures`); later calls are `unresolved` with note `model_unavailable`. A model service that stops answering at all does the same at once. Other decision errors count under `decisions.errors` and leave the call unresolved with the error reason. Each decision has its own timeout (`http_links.decider.timeout_seconds`).
7. **Atomic replace.** All model calls happen before any write. Then one transaction deletes and re-inserts `http_link_endpoints`, `http_link_calls` and `http_link_candidates`, upserts the decisions the run used, and inserts the `http_link_runs` row, so a reader sees the old set or the new one, never a mix. Unused decisions are deleted only by a run that looked every key up (model available at the start), so a run with the model off or down does not empty the cache. The latest 20 run rows are kept.
8. **Failure.** An error once the lock is held leaves the link set as it was and records a `failed` run best-effort (summary so far plus an `error` key). `duration_ms` in the summary is taken before the final write transaction.

Redaction: the facts hold redacted display text and raw matching text derived from source (`template`, `handler`, caller material), like the `chunks` table; config secrets, URL userinfo and query tokens never reach storage. What the prompt contains and the accepted residuals: [privacy design](2026-05-21-privacy-egress-and-redaction-lessons.md).

**Path facts and the not-ruled-out rule (spec 010).** The link step stores each call's `path_state`, `path_source`, `path_source_name`, the path patterns and the member the host map placed it in (`placed_repo`) on its `http_link_calls` row (migration `c003`; rows are replaced every run, so a null state from before `c003` reads as `unresolved` with source `unknown` until the next run). It also stores each endpoint's raw route `template` (the identity uses the normalised route, which collapses catch-all parameters, so the raw template is kept for matching). When the workspace declares `http_links.members`, `HostMap.Place` places a call whose base host or config key is listed: its shortlist and the rules then see only that member's endpoints. A declared host is never `external`.

Spec 011 replaces `path_pattern` with `path_patterns TEXT[]` (every pattern of a closed set, one for an open or single-value call), `path_values INT` (the closed set's size, NULL when open) and `path_open_reason` (NULL when closed, when the text rules resolved the call, or when the member's facts predate value sets; the reader then shows `no_value_sets`); a resolved call, or an open one whose pattern is all `*`, stores NULL `path_patterns`, never an empty string, and the run summary counts an open reason only for an open call, and `path_state` gains `several` (migration `c004`; rows are replaced every run, so there is no backfill). The callers answer reads these columns with `httpeval.Classify(call, endpoint)` (`internal/httpeval/notruledout.go`), which returns the call's part: `not_ruled_out` below, or `not_fit` when the call's set is closed and every rule below passes except that no pattern satisfies `MayReach`; a closed call is `not_ruled_out` when any pattern may reach. Parts are checked in order `callers`, `unresolved`, `not_ruled_out`, `not_fit`. The next paragraph is the spec 010 rule, which `CannotRuleOut` still wraps.

A call is in the `not_ruled_out` part when it is not linked to the endpoint and either (a) the model linked it elsewhere (`possible`, `model_linked`) and its candidates list this endpoint, or (b) its path is `partial`, `unresolved` or `several`, it is not `external`, it is not placed in another member, its method is compatible (an unknown method is compatible with any), it is not an `unresolved` call that already lists the endpoint as a candidate (that call is in `unresolved`), and `MayReach(pattern, template, fold)` holds for some pattern. `MayReach` (`internal/httpeval/mayreach.go`) is a small dynamic program over segment tokens: it asks whether some concrete path fits both the call's pattern and the route template. A template parameter is one segment, a catch-all is a run of segments (empty for `{*x}`, `{**x}` and `{x...}`), a `*` that is a whole pattern segment is one or more segments, and C# routes compare case-insensitively. A stored route may lack a mount prefix the endpoint extractor did not compose (an app-level `include_router` prefix built from an expression, a router mounted from another file), so `MayReach` asks whether some mount prefix (any run of zero or more segments) followed by the route fits the pattern, with `*` keeping its multi-segment meaning (`/api/*` can reach `/x/y` as `/api/x/y`); `anchoredReach` is the same check with no prefix. The link rules' exact matching does not use this. It never rules a call out on a guess: an empty pattern contradicts nothing. The list is ordered by `SharedLiterals`, the count of literal segments the pattern shares with the route. The eval harness uses the same function to measure `covered` and `not_ruled_out` ([operations](operations.md#http-evaluation-experimental)).

### Datastore Stage

`index-datastore` scans configured migration paths and SQL scan paths. It writes `datastore_tables` and emits polymorphic edges from code symbols or files to datastore tables for read/write relationships.

`get_data_context` and `list_data_containers` read this stage's tables (`origin = 'migration'`), their columns, and the SQL scanner edges, beside the data-access nodes and [model tables](#model-tables-step) of the code stage. The scanner's edges start at stored Go symbols, so a code run that replaces those symbols drops them (orphan-edge cleanup) until this stage runs again. The other `datastore_tables` readers (knowledge `table` anchors, hot tables, `lens export graph`, the TUI count) read only `origin = 'migration'` rows.

### History And Coupling Stage

`index-history` walks git history inside the configured window. It writes `file_history` and `symbol_history`, then computes co-change coupling edges between files that repeatedly change in the same commits.

`get_change_history` reads the relevant history rows. `get_coupling` reads coupling from stored history-derived relationships.

### Knowledge Capture

`save_knowledge` is MCP-only write-back. It writes:

| Record | Purpose |
|---|---|
| `knowledge_entries` row | Category, title, body, tags, source, and session metadata. |
| `chunks` row with `source_type='knowledge'` | Makes the body embeddable and searchable. |
| `edges` with `edge_type='knowledge_about'` | Connects the entry to symbol, file, package, or table anchors. |

The next embedding run picks up knowledge chunks without a separate pipeline.

### Report And Export

`report` builds a read-only snapshot from storage and inspector/provider probes, then renders Markdown or JSON. The snapshot includes an `EdgeTrust` block (per-edge-type breakdown of `extracted` / `inferred` / `ambiguous` / unknown counts) produced by `storage.EdgeConfidenceBreakdown`.

`export graph` streams a native-schema JSON graph at `schema_version: projectlens-graph/v2`. Each edge document carries top-level `provenance` and `confidence_class` fields alongside `source`, `target`, `type`, optional `confidence`, `source_attr`, and `properties`. It can include all edge types or a comma-separated subset and can optionally include evidence blobs. The closure invariant — every edge endpoint resolves to a node in the same document — is enforced by the streamer and asserted by integration tests.

Endpoint resolution is type-aware (`edgeEndpoint`). Datastore endpoints stored as either `datastore_table` or the knowledge anchor type `table` both resolve through the `datastore_tables` JOIN to the same `table:<engine>:<schema>.<name>` node id, so a `save_knowledge` anchor of type `table` produces a real `knowledge_about` edge rather than a dropped `unknown:table:<id>`. When an endpoint still cannot be resolved to an emitted node — an unsupported endpoint type or a dangling reference — the edge is dropped to preserve closure but is never silent: it is recorded in the envelope's additive top-level `diagnostics.skipped_edges` array (`{source, target, type, reason}`) and the CLI prints a `WARN` summary with samples to stderr. An empty `skipped_edges` means the graph is fully closed. The `diagnostics` object is operational metadata sibling to `nodes`/`edges`; v2 readers that only consume the graph content ignore it.

`index-backfill-provenance` is an idempotent maintenance command for databases with edge rows that pre-date migration 006 or that were written by older/broken writers. It performs partial-field repair via `COALESCE`: rows are touched when **either** `provenance` or `confidence_class` is NULL, and an already-set value on the other column is preserved (not overwritten). Per-edge-type defaults live in `cmd/lens/main.go::edgeProvenanceDefaults`. Re-runs against a fully-filled set update zero rows.

## Storage Model

```mermaid
erDiagram
    files ||--o{ symbols : contains
    symbols ||--o{ chunks : chunks
    chunks ||--o{ embeddings : embeds
    files ||--o{ file_history : history
    symbols ||--o{ symbol_history : history
    files ||--o{ datastore_tables : source_file
    knowledge_entries ||--o{ chunks : body_chunk
    files ||--o{ summaries : package_summary
    edges }o--|| symbols : source_or_target
    edges }o--|| files : source_or_target
    edges }o--|| datastore_tables : target
    edges }o--|| knowledge_entries : source
```

The actual `edges` table is polymorphic. It stores `source_type`, `source_id`, `target_type`, `target_id`, `edge_type`, `properties`, `confidence`, `provenance`, and `confidence_class` instead of enforcing one foreign-key pair. That lets the same table hold calls, implements, datastore references, co-change coupling, document links, and knowledge anchors.

### Edge Trust

Every edge carries two text-enum axes alongside the numeric `confidence` score:

| Column | Vocabulary | Meaning |
|---|---|---|
| `provenance` | `parser`, `callgraph`, `sql_scanner`, `history`, `knowledge`, `docs`, `syntax`, `data_access`, `orm` (plus `http_rule`, `http_model` on HTTP links, below) | Which producer wrote the edge. |
| `confidence_class` | `extracted`, `inferred`, `ambiguous` | Graphify-style epistemic strength of the claim. |

Both are CHECK-constrained (migrations 006 and 007; 010 added `syntax`, 011 `data_access`, 017 `orm`). Adding a new producer requires extending the `provenance` CHECK in the same migration that adds the writer.

Writers and their defaults (see `cmd/lens/main.go::edgeProvenanceDefaults` and per-package writer code):

| Writer call site | Edge type(s) | Provenance | Confidence class |
|---|---|---|---|
| `internal/indexer/indexer.go::edgeProvenance` | `calls` | `callgraph` | `inferred` |
| `internal/indexer/indexer.go::edgeProvenance` | `implements` | `parser` | `extracted` |
| `internal/syntax/resolve` (via the indexer's syntax resolve step) | `calls`, `inherits`, `implements` (C#/Python) | `syntax` | `inferred` (1 candidate) or `ambiguous` (2..cap) |
| `internal/history/indexer.go` | `co_changes` | `history` | `inferred` |
| `internal/datastore/indexer.go` | `reads_table`, `writes_table` | `sql_scanner` | `extracted` |
| `internal/indexer/data.go` (data access step) | `reads_table`, `writes_table`, `references_table` (C#/Python, declared data) | `data_access` | `extracted` (direct, `confidence = 1.0`), `inferred` (helper hop, `0.8`) or `ambiguous` (database not determined, `1/n`) |
| `internal/indexer/modeltables.go` ([model tables step](#model-tables-step)) | `reads_table`, `writes_table`, `references_table` (Python and C#; Django models, EF Core entities) | `orm` | `extracted` (`1.0`), `inferred` (`0.8`) or `ambiguous` (table not determined, `1/n`) |
| `internal/storage/knowledge.go` | `knowledge_about` | `knowledge` | `extracted` |

HTTP links carry the same two axes but are not `edges` rows: an edge between two members lives in the catalog's `http_link_calls` table, and its CHECK constraints take their own vocabulary (migration `c002`): provenance `http_rule` (a rule decided: `matched`, `external`) or `http_model` (the model decided: `model_linked`, `possible`; the spec's "rule" and "model"), and `confidence_class` `inferred` or `ambiguous`. The label maps to the class: `matched`, `model_linked` and `external` are `inferred`; `possible` is `ambiguous`; `unresolved` has neither (NULL), as it is no link. Table of labels and confidence: [HTTP Link Step](#http-link-step). A new link producer extends those CHECKs in the same migration, like any other.

Go `imports` edges are not stored: their endpoint is a package, not a symbol (see the `P2` row in [`tasks.md`](tasks.md)).

`internal/graph/graph.go` returns graph values only; it does not write storage. The indexer is the boundary that translates graph edges into `storage.EdgeRecord`.

`storage.EdgeConfidenceBreakdown` powers the report's Edge Trust section and the consistency invariant: `SELECT COUNT(*) FROM edges WHERE provenance IS NULL OR confidence_class IS NULL` must be 0 after `index-backfill-provenance` (or any fresh index run).

### Table Overview

| Table | Contents |
|---|---|
| `files` | Indexed source files, package names, checksums, classification flags, line counts, heuristic summaries, commit SHA. |
| `symbols` | Go, C#, and Python symbols with language, kind, package (Go package, C# namespace, or Python module), receiver, signature, docs, line span, checksum, SCIP symbol, exported flag, role bits, and (migration 014) `abstract`, the member has no body to dispatch to. |
| `chunks` | Searchable text units for code and knowledge; `source_type` distinguishes code, knowledge, migration, docs, and future content. |
| `embeddings` | Halfvec embeddings keyed by chunk and model version. |
| `summaries` | Package summaries keyed by `(language, package_name)`. |
| `edges` | Polymorphic graph relationships. |
| `index_runs` | Per-stage run status, commit, processed counts, timings. Migration 008 added `error_text`, `provider_embed`, `provider_summarize`, and a `metrics JSONB` column for per-stage detail. Migration 012 dropped the legacy per-run file, symbol and edge counter columns; every stage count lives in `metrics`. Provider strings come from each client's role-specific `Identity()` method (see `internal/providers/identity`) — config is intent, the client is truth. `error_text` is sanitized (Bearer tokens, `sk-*`, `Authorization:`, Postgres URL passwords) and truncated to 4 KB. |
| `git_refs` | Branch to commit mapping. |
| `datastore_tables` | Data nodes: SQL tables from migrations (`origin = 'migration'`, with schema, columns, and source migration file), data containers recognised in code (`origin = 'code'`) and SQL tables ORM models map (`origin = 'model'`). See [Data nodes](#data-nodes-added-in-migration-011). |
| `data_catalog_values` | The values of the declared catalogs this member defines (`catalog`, `member`, `value`, `file_path`, `line`), replaced each code run. |
| `outbound_calls` | Migration 013. Calls a member could not resolve inside its own project and whose target may live in another one: caller (`source_type` `symbol` or `file`, `source_id`), `language`, `name`, `line`, `mode` (`qualified` or `member`), `targets` (qualified names), `local_candidates`, `bound_types`, and (migration 014) `declared`, a qualified row typed by a declaration. Replaced each code run by the data step. See [Cross-repository links](#cross-repository-links). |
| `python_reexports` | Migration 013. One row per module-level Python `from ... import ...` (`module`, `name`, `target_module`, `target_name`, `file_path`, `line`; a wildcard stores `*`), replaced each code run. |
| `dispatch_meta`, `type_bases`, `dispatch_calls` | Migration 016. The member's dispatch facts: format version and token; each C#/Python type's bases (candidates in the project, targets outside it, `guessed`); each call on an abstract or outside type (declared `type_ids`, `targets`, `types`, `name_candidates`). Replaced whole by each code run. See [Interface dispatch](#interface-dispatch). |
| `mapped_models`, `model_tables_meta` | Migration 017. One row per ORM model (`framework`, `model`, `table_id`, `name_source`, `file_path`, `line`; `table_id` is NULL when the table name is not readable), and one row with the facts' `version` and `metrics`. No meta row means the facts are missing. Replaced whole by each code run. See [Model tables](#model-tables-added-in-migration-017). |
| `http_facts_meta` | Migration 015. One row per member holding HTTP facts: `commit_sha`, `extractor_version`, `extracted_at`, `metrics`. No row means no facts. Replaced whole, with the three tables below, by each code run's HTTP facts step ([HTTP Facts Step](#http-facts-step)). |
| `http_endpoints` | Migration 015. The member's endpoints: `identity` (`<norm>\|<handler>`), `language`, sorted `methods` (empty means any), `template`, `norm`, redacted `shown_template`/`shown_handler`, `handler`, `handler_scip`, `file_path`, `line`. |
| `http_calls` | Migration 015. The member's outbound HTTP calls: site (`file_path`, `line`), `symbol_name`, `symbol_scip`, `language`, `method`, redacted `url_expr`, and the prepared caller as `caller` JSONB. |
| `http_config_values` | Migration 015. Redacted URL-like values read from tracked config files: `file_path`, `line`, `key`, `value`. They feed the workspace's host list and the prompt's config section. |
| `documents` | External document metadata/body for planned docs ingestion. |
| `symbol_history` | Commits touching symbols. |
| `file_history` | Commits touching files. |
| `knowledge_entries` | Durable lessons, conventions, how-tos, decisions, and domain notes captured by agents. |
| `index_locks` | Advisory-lock holder metadata for mutating indexer commands. |
| `schema_migrations` | Applied migration tracker created by the storage migrator. |

### Data nodes (added in migration 011)

Migration 011 (`migrations/011_data_access.up.sql`) generalises `datastore_tables` into one node table for SQL tables and data containers:

| Table | Change |
|---|---|
| `datastore_tables` | `database` (`''` = unknown or not applicable), `catalog` and `catalog_member` (a container named through a catalog constant; `name` is then `''`), and `origin` (`migration` or `code`, CHECK-constrained). `engine` holds the store kind: `postgres` for migration tables, the declared kind for containers. The unique key `(name, engine)` becomes `(engine, database, name, catalog, catalog_member, origin)`, so `users` in `main` and in `archive` are two nodes, and a code node never merges with a migration row of the same name. |
| `data_catalog_values` | New: `UNIQUE (catalog, member)`. |
| `edges` | `edges_provenance_check` also allows `'data_access'`. |

The code stage owns `origin = 'code'` rows and the datastore stage owns `origin = 'migration'` rows. A data-access edge goes from a symbol (or a file, for module-level code) to a node, with `edge_type` `reads_table`, `writes_table` (a readwrite method writes both) or `references_table`, and `properties` `{"line", "via"?, "via_scip"?, "hops"?, "candidate_databases"?}`. One edge is kept per (source, node, edge type), and a reference is dropped when the same source reads or writes the node.

**Catalog values map at query time.** An access through a catalog constant is stored against `(kind, database, catalog, catalog_member)`, even when the catalog lives in the same member. At query time the workspace reads every member's `data_catalog_values`, maps those nodes to their values, and merges on `(kind, database, value)`; a catalog member no member defines is reported as `unresolved`. Re-indexing the catalog's repository alone therefore changes every consumer's answer.

### Model tables (added in migration 017)

Migration 017 (`migrations/017_model_tables.up.sql`) lets `datastore_tables.origin` be `model` and `edges.provenance` be `orm`, and adds `mapped_models` and `model_tables_meta` ([Model Tables Step](#model-tables-step)). A mapped table is one row with `engine = 'sql'`, no database and no columns; its name is `schema.table` when the model names a schema. It has an origin of its own because `code` rows go when no edge names them or the declaration goes, while a mapped table stays as long as a model maps it. `orm` edges carry `properties` `{"line", "via"?, "via_scip"?}`. The `.down.sql` deletes the `orm` edges and `model` rows before restoring the constraints. Details: [`data-model.md`](../specs/013-django-model-tables/data-model.md).

### Multi-language columns (added in migration 010)

Migration 010 (`migrations/010_multi_language.up.sql`) adds no tables:

| Table | Change |
|---|---|
| `symbols` | `language TEXT NOT NULL DEFAULT 'go'` (`go`, `csharp`, `python`) and index `(language, name)` for language-scoped lookups. |
| `symbols` | `exported BOOLEAN NOT NULL DEFAULT false`, backfilled for existing (Go) rows with `name ~ '^[[:upper:]]'`. Every export check reads this flag instead of testing the first letter. |
| `symbols` | `roles` default raised from 0 to 1, and existing rows backfilled with `GREATEST(roles, 1)`, because lookups now filter `roles <> 0` (0 marks a non-canonical C# partial part). |
| `summaries` | `language TEXT NOT NULL DEFAULT 'go'`; `UNIQUE(package_name)` becomes `UNIQUE(language, package_name)`, since a Python module and a Go package can share a name. |
| `edges` | `edges_provenance_check` also allows `'syntax'`. |

`files.language` already existed (001) and is now set to `go`, `csharp`, or `python`. No references table is stored: the syntax pipeline re-parses every C#/Python file each run. The `.down.sql` deletes `syntax` edges and non-Go symbols and summaries before restoring the old constraints.

### Receiver types (added in migration 014)

Migration 014 (`migrations/014_receiver_types.up.sql`) adds two columns, both `BOOLEAN NOT NULL DEFAULT false`, so existing rows keep today's behaviour until their member is re-indexed:

| Table | Change |
|---|---|
| `symbols` | `abstract`: the member has no body to dispatch to ([Typed receivers](#typed-receivers)). Always false for Go. |
| `outbound_calls` | `declared`: the qualified row is typed by a declaration; the join drops it when every definition it matches is abstract. |

Migration 016 adds `symbols.explicit_interface`: the simple name of the interface a C# member implements explicitly, else NULL.

### Context graph tables (added in migration 009)

Migration 009 adds the Phase 1 context graph layer. The schema and design
rules live in
[`docs/2026-05-25-context-graph-data-model-design.md`](2026-05-25-context-graph-data-model-design.md).
Tables: `context_sources`, `context_source_state`, `people`,
`person_identities`, `context_items`, `context_item_versions`,
`context_chunks`, `context_participants`. Phase 1 ships schema + storage
APIs only; importers, edge writers, native chunk linkage, and the
`context` run stage land in later phases.

**Storage caveats / deviations from spec wording:**

1. `context_participants.source_role` is `NOT NULL DEFAULT ''` (spec used nullable). The unique constraint is `UNIQUE NULLS NOT DISTINCT (item_id, identity_id, person_id, role, source_role)` and includes `person_id` so person-only rows also dedup. A CHECK enforces `person_id IS NOT NULL OR identity_id IS NOT NULL`.
2. `ContextParticipantRecord.IsCurrent` is `*bool` so the column's `DEFAULT TRUE` applies when callers leave it unset. Pass `&falseVar` for explicit false.
3. Same-hash version reingest does not refresh item metadata inside `UpsertContextItemVersion`. Importers MUST call `UpsertContextItem` with fresh metadata before each `UpsertContextItemVersion` call. The version helper handles body lineage only.

## Workspaces And Storage Schemas

One Postgres database holds every workspace. Each workspace gets one **catalog** schema, and each member repository gets one **member** schema with the full repository table set described above. Registry format and commands: [`operations.md`](operations.md#workspaces).

| File | Owns |
|---|---|
| [`internal/workspace/registry.go`](../internal/workspace/registry.go) | Loading, path resolution, and validation of `configs/workspaces.yaml`; database URL precedence; old-format rejection. |
| [`internal/workspace/discover.go`](../internal/workspace/discover.go) | Member discovery below a `root`, and explicit `repos` entries. |
| [`internal/workspace/schema.go`](../internal/workspace/schema.go) | Schema naming and reserved slugs. |
| [`internal/workspace/sync.go`](../internal/workspace/sync.go) | `Sync`, `Migrate`, and `Prune`. |
| [`internal/workspace/runtime.go`](../internal/workspace/runtime.go) | Opening the catalog and per-member pools (`Runtime`, `MemberRuntime`). |
| [`internal/workspace/status.go`](../internal/workspace/status.go) | Member state, staleness, and the latest workspace run, shared by `lens status` and `index_status`. |
| [`internal/storage/db.go`](../internal/storage/db.go) | `ConnectScoped` and `MigrateInSchema`. |
| [`internal/storage/schema.go`](../internal/storage/schema.go) | `QuoteSchema`, `AssertSchemaExists`, identifier safety. |
| [`internal/storage/catalog.go`](../internal/storage/catalog.go) | `MigrateCatalog` and the catalog table queries. |

### Schema Naming

| Schema | Name | Example |
|---|---|---|
| Catalog | `ws_<w>` | `ws_projectlens` |
| Member | `ws_<w>__<r>` | `ws_projectlens__projectlens` |

`<w>` and `<r>` are the workspace and member slugs with `-` mapped to `_`. The `ws_` prefix guarantees a leading letter even for a slug that starts with a digit. Slugs may not contain `__`, so a catalog name can never equal a member name. Every name must pass `projects.ValidateStorageSchema`, be at most 63 bytes, and be unique across the registry (`a-b` and `a_b` collide and are rejected). A workspace or `repos` entry can set `storage_schema` to override the derived name; it is validated the same way. The repo slugs `mcp` and `workspace` are reserved: `mcp` would collide with the `/{ws}/mcp` endpoint, and `workspace` labels workspace-wide knowledge in MCP output.

### Catalog Tables

The catalog runs the full repository migration chain first (so it has `knowledge_entries`, `chunks`, `embeddings`, `edges`, `index_runs`, and the rest), then the catalog-only chain in `migrations/catalog/` (`c001_catalog.up.sql`, and `c002_http_links.up.sql` for the HTTP link tables, applied by `lens migrate`). The `c` prefix keeps the names distinct inside the catalog's own `schema_migrations`. The repository chain never reads `catalog/`, because `ReadMigrationFiles` skips subdirectories.

| Table | Contents |
|---|---|
| `repos` | Observed membership: `slug`, `path`, `storage_schema`, `status` (`active` or `missing`), `discovered_at`, `last_seen_at`, `missing_since`. `lens-mcp` mounts one endpoint per row. |
| `workspace_runs` | One row per workspace-wide CLI index run (no `--repo`): `command`, `started_at`, `completed_at`, `status` (`running`, then `completed` or `failed`), and `members` JSONB mapping each slug to `{outcome: succeeded\|failed\|skipped, reason, duration_ms}`. Single-member runs stay in that member's `index_runs`. |
| `http_link_runs` | Migration `c002`. One row per link step: `started_at`, `completed_at`, `trigger`, `status` (`completed`, `failed`), `summary` JSONB (the `lens index-links --json` object; a failed run's adds `error`). The latest 20 are kept. |
| `http_link_endpoints` | Migration `c002`. The workspace's endpoints, replaced by each link step: `identity` (`<member>\|<normalised route>\|<handler>`), `repo`, `language`, `methods`, `norm`, redacted `shown_template`/`shown_handler`, `handler_scip`, `file_path`, `line`, `facts_commit`. Migration `c003` adds the raw route `template`. |
| `http_link_calls` | Migration `c002`. One row per call: site, `outcome` (`matched`, `model_linked`, `possible`, `unresolved`, `external`), `endpoint_identity` or `external_host`, `provenance`, `confidence_class`, `confidence`, the deciding `model`/`model_digest`/`evidence`, `model_note`, `facts_commit`, `decided_at`. CHECKs tie the columns to the outcome (a linked call has an endpoint and both trust axes; an unresolved one has neither). It names endpoints by identity, never a row id. Migration `c003` adds `path_state`, `path_source`, `path_source_name`, `path_pattern` and `placed_repo` (all nullable; CHECKs on state and source) and a partial index on non-resolved states. Migration `c004` allows state `several`, replaces `path_pattern` with `path_patterns TEXT[]` and adds `path_values` and `path_open_reason` (CHECK over the six reasons). |
| `http_link_candidates` | Migration `c002`. Each call's shortlist: `(call_id, rank, endpoint_identity)`, deleted with the call. |
| `http_link_decisions` | Migration `c002`. The decision cache: `key`, `choice`, `score`, `model`, `model_digest`, `material`, `decided_at`, `used_at`. Upserted and pruned by the link step; not part of the link set. |
| `knowledge_member_anchors` | Anchors of workspace-wide knowledge entries: `(knowledge_id, repo, anchor_type, ref, raw_ref)`, deleted with the entry. `ref` is the canonical ref resolved in the member at save time (the SCIP id for a symbol); `raw_ref` is the ref as given. |

### Membership Lifecycle

| Step | What happens |
|---|---|
| Discovery | `Workspace.Members` walks `root` breadth-first up to `discover.max_depth` (default 3). A directory holding `.git` (a directory or a file, as in worktrees) is a member, and the walk does not go below it. Hidden directories, `node_modules`, and `vendor` are skipped; symlinked directories are not followed. `include`/`exclude` are doublestar globs on the path relative to `root`. Explicit `repos` entries are added after discovery, and one whose path matches a discovered repository overrides its slug, `config_path`, and `storage_schema`. |
| Sync | `workspace.Sync` inserts new members as `active`, reactivates a `missing` member that reappeared, marks members no longer discovered or declared as `missing`, and migrates the schemas of added and reactivated members. It never deletes. `lens migrate`, `lens workspace init`, `lens workspace sync`, and every workspace-wide index command run it. |
| Migrate | `workspace.Migrate` migrates the catalog (`MigrateCatalog`), runs Sync, then migrates every active member schema, or only `--repo`'s. |
| Prune | `workspace.Prune` locks the member's catalog row, refuses an active member, re-checks that the row's schema is the derived name or sits under `ws_<w>__`, drops the schema, and deletes the member's anchors and row, all in one transaction. |

A member that is `active` in the catalog but whose schema is absent, or whose pool cannot open, is reported `not_ready`. A member with no completed `code` run is `not_indexed`. Staleness is `indexed_commit != HEAD || dirty`, where `indexed_commit` is the latest completed `code` run's commit and `dirty` means `git status --porcelain` printed anything.

### Scoped Pools

`ConnectScoped(ctx, databaseURL, storageSchema, opts)` builds a `pgxpool` whose `AfterConnect` hook runs once per physical connection. It:

1. Asserts the schema exists (`information_schema.schemata` lookup). A missing member schema surfaces as `not_ready` with a `lens migrate --workspace <w>` hint; a missing catalog makes `lens-mcp` mount the 503 handler for that workspace.
2. Runs `SET search_path TO "<schema>",public`. The schema identifier is quoted via `pgx.Identifier{}.Sanitize()` (`QuoteSchema`) after passing `projects.ValidateStorageSchema`, which is the only safe way to splice an identifier into SQL.

pgxpool caches the connection, so every checkout inherits the search path and storage code runs unchanged. The `public` suffix lets schema-local tables resolve the `vector`/`halfvec` types: pgvector is created once at the database level.

`PoolOptions` sizes each pool. `workspace.Open` gives each member pool `MaxConns = 2` and the catalog `MaxConns = 4`, with idle connections closed after 60 s. A `lens` command that opens one member (`workspace.OpenMember` with `CLIMemberMaxConns`) caps that pool at 4, because the write lock pins one connection for the whole run. `Open` skips a catalog row whose schema name fails `CheckSchemaName` and marks that member `not_ready: invalid schema …`. A database URL that sets `pool_max_conns` overrides `MaxConns`. Small per-member pools keep every query function unchanged, and connections stay bounded: 20 members peak at 44.

`MigrateInSchema(ctx, migrations, storageSchema)` reads the chain from an `fs.FS`. The binaries pass `migrations.FS` (`migrations/embed.go`), which embeds `*.up.sql` and `catalog/*.up.sql` at build time, so no command reads SQL from the working directory or a member repo:

1. `CREATE EXTENSION IF NOT EXISTS vector` at the database scope, run by `(*DB).EnsureVectorExtension` under a transaction-scoped advisory lock so concurrent migrators on a fresh database do not race.
2. `CREATE SCHEMA IF NOT EXISTS "<schema>"`.
3. Acquires a connection, pins its `search_path`, and creates `schema_migrations` **inside that schema**, so tracking is per schema.
4. Runs each pending `*.up.sql` on the pinned connection, so tables and indexes land in that schema.

The writer lock is per member: its advisory lock id derives from the storage schema, so two members index concurrently while two writers on one member do not.

`storage.ConnectRoot` opens the unscoped root connection that migrations, sync and DDL use; it never reads project tables. No binary reads or writes the `public` schema's tables.

### Workspace Knowledge

`save_knowledge` with `scope: "workspace"` writes the entry, its chunk, and its embedding into the catalog with the same storage functions a member uses. Catalog `edges` cannot point at member rows, because ids belong to one schema, so each anchor is resolved in its member (`anchors[].repo`, default the entry's `repo` or the home member) and stored in `knowledge_member_anchors`. A repo-scoped entry whose anchors name another member is rejected with "anchors span repos a, b: save with scope workspace".

`search_knowledge` searches the selected members' own entries and the catalog's workspace entries, then merges them by score. On the catalog it combines vector search with a lookup in `knowledge_member_anchors`: an anchor query is resolved in each selected member first and matches either the canonical or the raw ref. The CLI's `lens knowledge search --scope workspace --anchor` matches the stored refs as given and does not resolve them in a member. Workspace knowledge is not yet surfaced in `get_symbol_context` text.

## MCP Query Flow

```mermaid
flowchart TD
    Tool["MCP tool call<br/>/{ws}/{repo}/mcp or /{ws}/mcp"] --> Validate["Request validation"]
    Validate --> Resolve["resolve repo<br/>home, a member slug, or *"]
    Resolve --> FanOut["fan-out per member<br/>up to 8 at once, skip ineligible"]
    FanOut --> Exact{"Exact lookup?"}
    Exact -->|symbol/table/package/history| Storage["storage package"]
    Exact -->|natural language| Router["retrieval router"]
    Router --> Lexical["lexical search"]
    Router --> Semantic["semantic search<br/>query embedding + pgvector"]
    Router --> Graph["graph expansion/rerank"]
    Lexical --> Evidence["evidence spans + scores"]
    Semantic --> Evidence
    Graph --> Evidence
    Storage --> Knowledge["related knowledge lookup"]
    Evidence --> Knowledge
    Knowledge --> Merge["merge members<br/>score order or home first; cap; scope report"]
    Merge --> Response["prose response + structuredContent"]
```

Each endpoint binds a **home**: the member in `/{ws}/{repo}/mcp`, or none for `/{ws}/mcp`. `mcpserver.Workspace` holds the members and the catalog; each `member` runs today's single-repository handler logic and sets `repo` on every payload and hit.

| Step | Rule |
|---|---|
| Resolve `repo` | Omitted: the home member, or every member with no home. A member slug: that member. `"*"`: every member, home first, then by slug. A slug not in the catalog is a tool error listing the members; a slug in the catalog but not served (added after start-up) asks for a `lens-mcp` restart. |
| Eligibility | Before a cross-member call, a member is skipped as `missing`, `not_ready` (no schema or pool), or `not_indexed` (no completed `code` run). A member named directly (home or slug) is queried even when `not_indexed`, as a single-repository server did. `search_knowledge` skips only `missing` and `not_ready`, since knowledge can exist before indexing. `index_status` lists every member with its state. |
| Fan-out | `fanOut` runs the member function with a semaphore of 8, inside the tool's 30-second deadline. A failed member goes into `scope.skipped` as `error: <msg>`; a panic is recovered the same way. A failure on a single resolved member stays a tool error. |
| Merge (scored) | `find_symbol`, `search_code`, `search_knowledge`: each member returns up to the requested count; lists merge by score, descending; ties go to the home member, then member slug, then the member's own order. |
| Merge (unscored) | `get_package_summary` packages and `index_status` members: home first, then by slug. |
| Cap and report | The cap is the requested count or the tool default. `scope.counts[repo]` is each member's match count before the cap, and `scope.truncated` is true when the merged list was cut. |
| Single-member tools | `get_symbol_context`, `get_change_history`, `get_coupling` with no home and no `repo`, or with `repo: "*"`, run on every eligible member and keep the payloads that are not `not_found`: one is returned as is; none returns `not_found` with `scope`; several return `AmbiguousMemberPayload` with the candidate members. |
| Data tools | `get_data_context` and `list_data_containers` default to every member, even with a home. Each member returns its nodes and lines; catalog nodes are mapped with every member's `data_catalog_values` (a member whose values cannot be read is reported in `scope.skipped`), then merged on `(kind, database, name)`. Without `database`, only a database the name definitely lives in (a migration or mapped table, or a non-ambiguous line) makes it ambiguous; ambiguous lines appear under each candidate database. |
| Query embedding | `memoEmbedder` wraps the workspace's Ollama client and is shared by every member's router. It caches query vectors by text (at most 256, cleared when full), shares one call between concurrent misses, and never caches errors, so a `repo: "*"` semantic search embeds once. |

Tool behavior:

| Tool | Internal path |
|---|---|
| `find_symbol` | Symbol lexical lookup, optional kind and language filters. |
| `search_code` | Retrieval router across indexed code (all languages) and available context, optional language filter. Identifier-only queries, including snake_case and dotted names, route to exact-symbol lookup; dotted file names (`main.go`, `index.yaml`) keep the semantic + lexical route. |
| `get_symbol_context` | Exact symbol lookup (`retrieval.ResolveSymbol`) plus callers and callees (`calls` edges, followed through [interface dispatch](#interface-dispatch)), implementors (any type with incoming `implements`), bases (outgoing `inherits`/`implements`), derived (incoming `inherits`), `data_access` (outgoing data edges, catalog values mapped across the workspace), and related knowledge. Edge-bearing hits carry `provenance` + `confidence_class`; payload includes top-level `Trust.worst_class`. |
| `get_package_summary` | Summary and exported symbol lookup (stored `exported` flag) for a Go package, C# namespace, or Python module, plus related knowledge. Exact match first, then last-segment match, within the optional language filter. |
| `get_data_context` | Data-node lookup by stored name or mapped catalog value (SQL tables by bare or schema-qualified name), then the `reads_table`/`writes_table`/`references_table` edges of every provenance, mapped tables joined with migration tables ([Model Tables Step](#model-tables-step)), merged per symbol (`both` for read and write), grouped by member, capped at 200 lines with full counts. Consumers that reach the container through another member's helper are joined in ([Cross-repository links](#cross-repository-links)) and count toward the caps; unresolved calls are returned beside `unresolved`. Payload includes `Trust.worst_class`. |
| `list_data_containers` | Every data node with distinct reader, writer and reference counts per (kind, database, name) across the members in scope, linked consumers included, and the workspace's unresolved-call count. |
| `index_status` | Per-member state, indexed commit vs HEAD, staleness, last run, stage freshness, and per-language results; the latest workspace run from the catalog; provider probes. |
| `get_change_history` | File history lookup, else exact symbol lookup (`retrieval.ResolveSymbol`) and that symbol's history. |
| `get_coupling` | Co-change file coupling lookup. Entries carry `provenance` + `confidence_class`; payload includes `Trust.worst_class`. |
| `save_knowledge` | Knowledge row, chunk, and anchor-edge write in the member schema (`scope: repo`), or in the catalog with `knowledge_member_anchors` (`scope: workspace`). |
| `search_knowledge` | Knowledge vector/metadata/anchor search over the selected members plus the catalog's workspace entries. |

`retrieval.ResolveSymbol` returns every matching definition, sorted by file path then line, and never picks one. It runs the lookup stages of the [`name` rules](operations.md#mcp) in order (`scip_symbol` alone; qualified `Q.N`; exact name; each case-sensitive before case-insensitive) as SQL against `symbols`, and stops at the first stage that returns rows. `file_path` filters that stage's rows and never falls through to a looser stage. A type plus only its own constructors (C# constructors share the type's name) collapses to the type. The handler answers one row normally and several as `ambiguous` with up to 20 `candidates`.

Handlers should return grounded prose and typed `structuredContent`; agents should prefer structured fields for automation and use prose for human display.

## TUI Job Execution

```mermaid
sequenceDiagram
    participant User
    participant App as TUI app
    participant Store as TUI store
    participant Runner as Job runner
    participant CLI as lens CLI
    participant DB as Postgres

    User->>App: action key, for example A
    App->>Store: run preflight query
    Store->>DB: count changed files/pending work
    DB-->>Store: preflight result
    Store-->>App: headline and cost/provider hint
    App-->>User: confirmation modal
    User->>App: confirm
    App->>Runner: start subprocess
    Runner->>CLI: lens index-all ...
    CLI->>DB: acquire writer lock
    CLI->>DB: write index state
    CLI-->>Runner: stdout/stderr + exit code
    Runner-->>App: live tail and terminal status
    App->>Store: refresh affected sections
```

The TUI does not reimplement indexing. It shells out to the real `lens` binary so operational behavior matches the CLI.

## Writer Lock

All mutating indexer commands take one Postgres advisory lock per member schema, with bookkeeping in that schema's `index_locks`. Read-only commands and the MCP server bypass it.

When another writer owns the lock, a single-member run (`--repo`) exits with code 75 and prints the line below. A workspace-wide run records that member as `failed` with reason `locked by …` and continues with the others.

```text
another writer holds the lock: pid=<n> host=<h> cmd="<c>" started=<RFC3339>
```

Auto-recovery reaps orphaned rows when the database session behind the advisory lock is gone. `lens unlock --force` terminates the holder's DB backend and should be treated as an operator escape hatch, not normal flow.

## Implementation Boundaries

| Boundary | Rule |
|---|---|
| Indexer | Mutates storage and records run state; target repo remains read-only. |
| Storage | Owns SQL and schema-shaped records. Keep callers off ad hoc SQL unless there is a strong reason. |
| Retrieval | Owns query routing, lexical/semantic search, and ranking. |
| MCP server | Thin handler layer over storage/retrieval with typed responses. |
| TUI | Read status through TUI store and launch CLI subprocess jobs; do not duplicate indexer logic. |
| Agent assets | `agent/skills` are canonical; vendor-specific directories adapt wiring only. |
