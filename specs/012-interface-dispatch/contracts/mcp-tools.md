# Contract: MCP tool answers

All additions are new optional keys.

## `get_symbol_context`

A hit in `callers` or `callees` reached through dispatch carries:

```json
"dispatch": {"through": "IStore.Save", "through_scip": "...", "through_repo": "shop", "implementations": 1}
```

- `confidence_class` is `inferred` for a certain dispatch, else `ambiguous`; `provenance` is `syntax`.
- `callees` hits may have another member's `repo`. `callers` hits never do.
- A direct hit has no `dispatch` key. A symbol reached both ways appears once, direct.

New top-level keys, omitted when empty:

```json
"dispatch_over_cap": [{"through": "IHandler.Handle", "through_scip": "...", "through_repo": "shop", "implementations": 14}],
"reindex_needed": ["shop"]
```

`dispatch_over_cap` lists each abstract method with more implementations than
`resolution.ambiguity_cap`, for the symbol's own calls and for the symbol as one of the
implementations.

`data_access` lines reached through dispatch carry `through` (the abstract method's display name).

## `get_data_context`, `list_data_containers`

- A reader or writer reached through a certain dispatch is a normal `inferred` line with `through`.
- `unresolved_calls` includes calls whose dispatch is not certain, with `candidates` (the number of
  implementations, at least 2 when uncertainty comes from an unseen one) and `through`.
- `reindex_needed` as above.

## Text form

Each new key has a line in the text answer: `(via IStore.Save)` after a dispatched hit,
`IHandler.Handle has 14 implementations; none listed`, and
`Re-index needed for certain dispatch: shop`.

## Unchanged

`lens` CLI and search routing read stored edges: they show the call to the interface method and no
implementation.

## Log line

`syntax resolution` gains `dispatch=<n>` after `kept`: calls resolved to a declared abstract method.
