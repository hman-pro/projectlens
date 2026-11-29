# Contract: Symbol Identifiers (`symbols.scip_symbol`)

These identifiers are agent-visible (`get_symbol_context.scip_symbol`) and anchor
knowledge entries (`internal/storage/knowledge.go`). They must be unique within a language
in a repo (among `roles = 1` rows), including across projects that reuse a namespace or
module path, and identical across full re-indexes of unchanged source (FR-011, SC-004).

General form, following SCIP descriptor style:
`<scheme> <manager> <package> <version> <descriptors>`, where `<version>` is always `.`.

**Manager slot.** For C# and Python it holds the file's project key, so two projects that
declare the same namespace or module path (`partial class Program` in two .csproj
projects, `app/main.py` in two Python projects) get distinct identifiers:

- C#: the `.csproj`'s repo-relative path (`services/billing/Billing.csproj`).
- Python: the project root directory (`services/reports`); a marker at the repo root has
  the key `""`.
- Spaces in the key are escaped as `%20`.
- Files in the implicit root project (no marker above them, key `""`) use `.`.

Go keeps `.` (one repo-wide project).

## Go (unchanged)

`go . <dir> . <Name>`, or `go . <dir> . <Recv>.<Name>()` for methods.

## C#

- **scheme:** `csharp`
- **package:** the enclosing namespace (`Acme.Billing`). `_` when there is none (global
  namespace).
- **descriptors:**
  - Type: `<Type>#`. Nested types chain: `<Outer>#<Inner>#`.
  - Generic arity is part of the name: `Repo`1#` for `Repo<T>`.
  - Method: `<Type>#<Name>(<p1>,<p2>).`, with parameter types as written, whitespace
    removed (`Save(Widget,CancellationToken).`).
  - Constructor: `<Type>#.ctor(<params>).`
  - Property, field, event: `<Type>#<Name>.`
  - Delegate: `<Name>#`, like a type.

Examples (`Billing.csproj` at `services/billing`; the last file has no .csproj above it):
- `csharp services/billing/Billing.csproj Acme.Billing . InvoiceService#Charge(Invoice,decimal).`
- `csharp services/billing/Billing.csproj Acme.Billing . InvoiceService#.ctor(IRepo).`
- `csharp . _ . Program#Main(string[]).`

## Python

- **scheme:** `python`
- **package:** the dotted module path relative to the project root, or to its `src/` when
  present (`billing.service`). `__init__.py` maps to the package path (`billing`).
- **descriptors:**
  - Class: `<Class>#`. Nested classes chain: `<Outer>#<Inner>#`.
  - Function: `<name>().`, and method: `<Class>#<name>().`. Parameters are not included,
    since Python has no overloads.
  - Nested function: `<outer>().<inner>().`
  - Module variable: `<name>.`

Examples (`pyproject.toml` at `services/billing`; the last file has no marker above it):
- `python services/billing billing.service . InvoiceService#charge().`
- `python services/billing billing.service . make_service().`
- `python . billing . DEFAULT_CURRENCY.`

## Collisions

If two declarations in one file would produce the same identifier (re-declared `def`,
`@x.setter`, `#if` branches), occurrences after the first, in source order, get `[2]`,
`[3]`, … appended (`…#value().[2]`).

C# partial-type parts share the canonical type's identifier. Only the canonical part has
`roles = 1` (see `data-model.md`).

## Stability

Identifiers are derived only from source text and the file's project or module location.
Adding, moving or removing a project marker therefore changes the identifiers of that
project's files; the indexer re-stores those files even when their checksum is unchanged
(FR-027).
They never use database IDs, timestamps, or traversal order beyond in-file source order.
