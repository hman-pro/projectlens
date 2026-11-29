# Contract: Symbol Identifiers (`symbols.scip_symbol`)

These identifiers are agent-visible (`get_symbol_context.scip_symbol`) and anchor
knowledge entries (`internal/storage/knowledge.go`). They must be unique within a language
in a repo (among `roles = 1` rows) and identical across full re-indexes of unchanged source
(FR-011, SC-004).

General form, following SCIP descriptor style: `<scheme> . <package> . <descriptors>`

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

Examples:
- `csharp . Acme.Billing . InvoiceService#Charge(Invoice,decimal).`
- `csharp . Acme.Billing . InvoiceService#.ctor(IRepo).`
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

Examples:
- `python . billing.service . InvoiceService#charge().`
- `python . billing.service . make_service().`
- `python . billing . DEFAULT_CURRENCY.`

## Collisions

If two declarations in one file would produce the same identifier (re-declared `def`,
`@x.setter`, `#if` branches), occurrences after the first, in source order, get `[2]`,
`[3]`, … appended (`…#value().[2]`).

C# partial-type parts share the canonical type's identifier. Only the canonical part has
`roles = 1` (see `data-model.md`).

## Stability

Identifiers are derived only from source text and the file's project or module location.
They never use database IDs, timestamps, or traversal order beyond in-file source order.
