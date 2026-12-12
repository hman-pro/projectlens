# Data Model: Caller Value Sets

## Syntax facts (`internal/syntax`, in memory only)

| Type | Change |
|---|---|
| `Expr` | new kind `ExprConcat`: `Args` are the ordered parts (R4) |
| `Call` | `ArgPos []Pos` (line, byte column of each argument's value); C# `base(...)`/`this(...)` initializers recorded as calls named `base`/`this` |
| `Assign` | `Aug bool` (augmented assignment) |
| `Field` | `Aug bool` |
| `Local` | `Param int` (-1 when not a parameter), `Default *Expr`, `Variadic bool` |
| `Return` (new) | `FromSymbol int`, `Value Expr`, `Line int`; `FileResult.Returns` |
| `FileContext.Facts` | removed: Calls and Constants are collected in every run |

## Value set (`internal/syntax/resolve`, in memory)

```text
ValueQuery { File string; Arg Pos; Bind map[string]ArgRef }   // Bind: wrapper parameter -> call-site argument
ArgRef     { File string; Pos Pos }
ValueSet   { Closed bool; Reason string; Values []Value; Form, FormName string; OwnLocal bool }
Value      { Parts []Part }
Part       { Lit string | Leaf string | Opaque }
```

Rules: research R6. `Reason` ∈ open reasons below; set only when `Closed` is false.

## Hand-off (`internal/httpeval`, cgo-free)

`httpeval` defines `ValueQuery`, `ValueSet`, `Value`, `Part` with the same fields and a
`ValueSource` interface (`Values([]ValueQuery) []ValueSet`); `internal/indexer` adapts the `resolve`
result to it. `ExtractFacts(c, src ValueSource)` accepts `nil` (Go members, the evaluation command's
`--reextract`): every call is then open as today.

## `Resolution` (member facts JSONB, `http_calls.caller.res`)

New fields (all `omitempty`):

| Field | JSON | Meaning |
|---|---|---|
| `Closed` | `closed` | the value set is closed |
| `Values` | `values` | per value: `full`, `host`, `segments`, `tail`, `pattern` |
| `Patterns` | `patterns` | sorted, deduplicated, redacted patterns of a closed set |
| `OpenReason` | `open_reason` | `unknown_binding`, `library_call`, `no_call_site`, `too_many_values`, `ambiguous_call`, `go` |
| `OwnLocal` | `own_local` | every value comes from literals, leaves and own-function locals |
| `ValueSets` | `value_sets` | the facts were built with value sets (false for `--reextract` and version 2) |

`State` gains `several`. `Source`/`SourceName` hold the first form followed for a closed set.
`ExtractorVersion` "3".

### Path state transitions (per call, per extraction)

```text
value set closed, 1 value, fully literal, own_local  -> resolved
value set closed, otherwise                          -> several
value set open / no value set                        -> partial | unresolved (spec 010 text rules)
```

## Catalog `http_link_calls` (migration `c004_http_value_sets`)

| Column | Change |
|---|---|
| `path_state` | CHECK re-created: `resolved`, `several`, `partial`, `unresolved` |
| `path_pattern TEXT` | dropped |
| `path_patterns TEXT[] NULL` | new: one pattern for an open or single-value call, every pattern of a closed set |
| `path_values INT NULL` | new: value count of a closed set; NULL when open |
| `path_open_reason TEXT NULL` | new, CHECK over the six open reasons; NULL when closed, resolved, or the member's facts predate value sets (the reader then shows `no_value_sets` for an open call of a member listed in `members_without_value_sets`) |

Rows are replaced on every link run; no backfill. Down migration restores `path_pattern` from
`path_patterns[1]` and the old CHECK (rows with `several` become `partial`).

## Callers answer parts (per endpoint, query time)

A call is in at most one part, checked in order: `callers` (linked here) → `unresolved` (lists this
endpoint) → `not_ruled_out` (spec 010 rules, any pattern may reach) → `not_fit` (every rule but
`MayReach` passes, the set is closed, no pattern may reach) → none.

## Status counts (per member)

`path_states` gains `several`; new `open_reasons` map (each reason, zero included); new `value_sets`
bool (false: facts predate value sets, the member is named in `members_without_value_sets`).
