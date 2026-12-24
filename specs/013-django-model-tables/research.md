# Research: SQL Tables Through Django Models

## R1. Reading a chain whole

- **Decision:** three additive syntax facts, Python only.
  - `Call.Inner`: the call is the receiver of a further attribute or subscript that ends in a call.
    `Order.objects.filter(x).delete()` is one access, seen at its outermost call.
  - `Expr.Spine []SpineStep` (name, called): the full receiver chain, root first, set only on the
    root of an expression whose chain is deeper than `MaxExprDepth`. Otherwise the tree has it.
  - `Local.From *Expr` with `Local.FromKind` (`iter`, `first`): what a `for x in v` or comprehension
    target iterates, and the value whose first item `x, created = v` takes.
- **Rationale:** a long chain loses its root today, the root being the model. Raising the depth would
  change what spec 003, 004 and 011 see; a loop over a query set followed by `save()` is the most
  usual write, and loop targets carry no value today.
- **Constraint:** the existing readers of these structs ignore the new fields. Fixtures of specs 003,
  004, 011 and 012 must give the same answers.

## R2. Finding models

- **Decision:** resolve each class's base references with the recogniser's `names` (imports,
  re-exports) to qualified names, over all projects of the member. A class is a model when a chain of
  bases reaches `django.db.models.Model` (also `django.db.models.base.Model`, and
  `django.contrib.gis.db.models.Model`) or a built-in abstract model (`AbstractUser`,
  `AbstractBaseUser`, `PermissionsMixin`, `AbstractBaseSession`). `Meta` is the nested class of that
  name; its options are class-body fields and constants the extractor records already. A class in a
  `migrations` package or test file is never a model.
- One qualified name declared in several projects: the asking file's project wins, else every
  candidate counts (`ambiguous`).
- **Alternative rejected:** the stored `type_bases` of spec 012: they live in the database, and this
  step runs on the parse.

## R3. Table names

- **Decision:** `Meta.db_table` as a string literal, or a name or class constant that resolves to
  one; an f-string or call is unreadable. `Meta` inheritance follows Django: a class without its own
  `Meta` inherits its abstract parent's, one with `class Meta(Parent.Meta)` inherits the options it
  does not set; `abstract` never passes on.
- What the member does not show stays unreadable (FR-003): candidates of one written base, constant or
  `Meta` that disagree on an option; a name whose explicit import is not found in the member, even when
  a fallback binds it too; and a model without its own `Meta` whose first base with possible options is
  a class of an installed library (Django's own and the standard library's excepted).
- App label: `Meta.app_label`; else the `label`, else the last part of `name`, of the `AppConfig`
  subclass whose `name` is the longest dotted prefix of the model's module; else the last part of the
  package that holds the `models` module or package.
- Quotes Django accepts for a schema (`'"sales"."orders"'`) are dropped: `sales.orders`.
- Proxy: the concrete parent's table. Child of a concrete model: its own.
- Built-ins (`auth_user`, `auth_group`, `auth_permission`, `django_content_type`, `django_session`,
  `django_admin_log`, `django_site`) are a fixed list, a table only when the member accesses them.
  `get_user_model()` and `settings.AUTH_USER_MODEL` follow the literal `AUTH_USER_MODEL = "app.Model"`
  of the member; two different literals make it `ambiguous`; none means `auth.User`.

## R4. Managers and project methods

- **Decision:** a model's managers are its class-body fields, inherited ones included, whose value
  is a call of a class that reaches Django's `BaseManager`, `Manager` or `QuerySet`, with
  `Manager.from_queryset(Q)()` and `Q.as_manager()`; a model that declares none has `objects`.
  `_default_manager` and `_base_manager` count too.
- A step whose name is not Django's is looked up on the manager class and its query-set class, then
  their bases. Its direction is a memoised scan of its body: chains rooted at `self`, `self.model`,
  `super()` and the model itself, following further project methods to depth 5; a cycle adds nothing.
  Write if any write, `readwrite` if it also reads, read if only reads, reference if none.
- An instance method (`self.save()` in its body) follows the same scan, on the model's classes. A
  class-body alias (`update = update`) follows the imported function; its first parameter is `self`.
- A manager method that only reads and whose caller then calls `delete()` or `update()` on its result
  is a write: the last deciding step wins over the method.

## R5. What an instance is

- **Decision:** a name holds an instance of model M when every binding in the function agrees: a
  call of M; a chain on M's manager that ends in a step returning a row (`get`, `first`, `last`,
  `create`, `earliest`, `latest`, or a project method whose body returns such a row); `iter` over a
  chain that returns rows (not `values`, `values_list`, `aggregate`, `count`, `exists`, `dates`,
  `datetimes`, `in_bulk`); `first` of `get_or_create` or `update_or_create`; a parameter or local
  whose declared type is M; `self` in a method of a concrete model, `super().save()` and
  `super().delete()` there included. A variable of an enclosing function counts when the inner
  function does not bind the name. Bindings to different models make the access `ambiguous`; one
  unknown binding makes it unattached.
- A project manager or query-set method is judged by its return statements, None aside. When one
  shows something else (another model's row, a relation, a plain value, a literal), or nobody can
  read it, the result is no instance, and `save()` and `delete()` on it are counted as
  `unknown_instance`. The exception is an override of a Django method (`get`, `first`, `create`)
  whose body nobody can read: it keeps Django's return kind, `inferred`, because an override keeps
  its base's contract unless it shows otherwise. A number or string a variable starts with says
  nothing when another binding shows a row, and a list or tuple is no evidence against a Django
  method that gives a pair or a list (`get_or_create`, `bulk_create`).
- **Alternative rejected:** module-wide or cross-function tracking of instances: a guess.

## R6. Trust and edges

- `extracted`, confidence 1.0; `inferred`, 0.8; `ambiguous`, 1/n. Edge properties: `line`, and `via`,
  `via_scip` for an access that goes through a project method. One edge per (source, table, edge type),
  the most certain first, then the smallest line, as `dataEdges` does.
- New provenance `orm`, so that re-indexing replaces only these edges, and helper links across
  members (spec 004) can leave them out by provenance (FR-013).

## R7. Storing tables

- **Decision:** `datastore_tables.origin` gains `model`. Rows of kind `sql`, database `''`. Separate
  from `code`, whose rows are deleted when no edge names them (FR-004) and when the declaration goes.
  `model_tables_meta` marks the member as having facts and holds the counts.
- Runs at the points of `dispatchStep`: after the edges, on the no-change path when the facts version
  is missing or old, and with empty facts when there is no source.

## R8. Joining the two sources

- **Decision:** at answer time in the member: a `model` row whose name equals a `migration` row's
  takes that row's kind and name. Else it takes those of the only `migration` row with its name
  without the schema, provided the `migration` and `model` rows together give that name at most one
  schema (so `sales.orders` and a model's `hr.orders` keep a plain `orders` model apart). Case
  matters. Lines into either belong to one table. `kind` filters after the join, accepting both
  kinds. The same function serves the three tools.
- **Rationale:** the code stage runs before `index-datastore`, and either can run alone.
- `list_data_containers` counts migration tables by stored name (existing P3 row); a joined table
  counts both rows' lines, so both tools agree for it.

## R9. Measurement (SC-001 to SC-004, SC-007)

- Oracles are Python `ast` scripts over the Sentry checkout, kept in the session scratchpad: table
  names from its migrations, manager chains and `save`/`delete` calls from the source text. Samples
  use a fixed seed and are drawn before the feature runs. Index time: three runs each, `main` in a
  separate worktree, no embedding or summaries.
