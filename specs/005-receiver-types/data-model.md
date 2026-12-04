# Data Model: Receiver Types from Declarations

Changes only; everything else is as in specs 001 and 004.

## Extractor facts (`internal/syntax/syntax.go`)

| Fact | Change | Set by |
|---|---|---|
| `Local.Type string` | **new**: the single declared type of a parameter or declared local, normalised (research R1); "" when untyped or a union (`Union` holds those). | Python typed parameters, annotated locals and module-level names; C# parameters (incl. primary constructors and typed lambdas), typed local declarations. |
| `Local.Declared` | now also set for a Python annotated local *with* a value and an annotated module-level name. | Python |
| `Field.Type string` | now also set when the field has no `Value` (a declaration only); for Python the single annotation type. | C# field/property declarators without initializer; Python class-body and `self.x` annotations. |
| `Field.Value` | unchanged; a `Field` may now have neither `Value` nor `Union` when it has `Type`. | both |

Validation: `Type` is a dotted identifier chain (or `System.Array` / `System.ValueTuple`); never
a type parameter, `object`, `dynamic`, `Any` or `type[...]`.

## Symbols (`internal/parser.Symbol`, table `symbols`)

| Field / column | Change |
|---|---|
| `Abstract bool` / `symbols.abstract BOOLEAN NOT NULL DEFAULT false` | **new**: the member has no body to dispatch to (research R6): C# interface members and `abstract` members; Python `@abstractmethod` methods and bodiless methods of `Protocol`/`ABC` classes. Go symbols: always false. |
| `Extension bool` (in memory, no column) | **new**: a C# extension method (static, first parameter `this`), set by the C# extractor for the resolver's FR-008 keep rule (research R6). Never stored. |

## Outbound calls (`resolve.Outbound`, table `outbound_calls`)

| Field / column | Change |
|---|---|
| `Declared bool` / `outbound_calls.declared BOOLEAN NOT NULL DEFAULT false` | **new**: a qualified row typed by a declaration (research R7). The join drops it, and it pins nothing, when every definition it matches is abstract; its fallback row at the same site then decides. |

## Binder (`internal/syntax/resolve/bindings.go`, in memory)

- `boundType` gains `origin` (`declared` | `ctor`).
- `bound` gains `decl []boundType` (declarations) and `vals []boundType` (a typed parameter or
  local assigned to a field: a value of its type, not a declaration); `effective()` returns the
  types a call uses (research R2: the value types when every value is a constructor, a typed
  name or a literal and one is not a literal, else declared types, else today's).
- Primary-constructor parameters: `Local`s whose `FromSymbol` is a type are visible to every
  member of that type (looked up after the member's own locals).
- Outside bases: per (language, project), the simple names of base references that resolved to
  no project type (research R5).

## Resolver statistics (`resolve.Stats`, in memory, logged)

Per (language, project): `Typed`, `TypedOutside`, `Kept`, `ByName`, `NoEdge` (research R8). Each
call reference with a source symbol counts once.

## Migration 014 (`migrations/014_receiver_types.{up,down}.sql`)

```sql
-- up
ALTER TABLE symbols        ADD COLUMN abstract BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE outbound_calls ADD COLUMN declared BOOLEAN NOT NULL DEFAULT false;
-- down
ALTER TABLE outbound_calls DROP COLUMN declared;
ALTER TABLE symbols        DROP COLUMN abstract;
```

Existing rows default to false, which is today's behaviour; the next code run of a member
writes the real values (a re-index is needed for typed answers, as for any resolver change).

## Requirement trace

| Rule | Where |
|---|---|
| FR-001, FR-002, FR-003 | R1 extractor facts |
| FR-004 | R2 `effective()` |
| FR-005, FR-006 | R3, R4 |
| FR-007 | R7 linker + `outbound_calls.declared` |
| FR-008 | R5, R6, R7 (`symbols.abstract`) |
| FR-009, FR-010, FR-011 | unchanged paths; same edge labels; sorted inputs as today |
| FR-012 | `binder.receiver` accepts only a name, `self.x`/`this.x`, a bare C# field (as today) |
| FR-013 | R8 `Stats` |
