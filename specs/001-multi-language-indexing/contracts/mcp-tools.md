# Contract: MCP Tools (additive changes)

Authoritative list: `internal/mcpserver/tools.go`. All changes are additive (constitution
VIII, FR-023). No tool is renamed or removed, no field is removed, and no field changes
type. Each new or changed payload shape is pinned by a key-set test in
`internal/mcpserver/types_test.go`.

## find_symbol

| | Before | After |
|---|---|---|
| Description | "Find a Go symbol by name…" | "Find a symbol (Go, C#, or Python) by name…" |
| `name` | required string | unchanged |
| `kind` enum | func, method, struct, interface, const, var | adds `type`, `class`, `record`, `enum`, `delegate`, `constructor`, `property`, `field`, `event`, `module_var` |
| `language` | n/a | **new**, optional enum: `go`, `csharp`, `python` |

Payload `FindSymbolPayload` gains `language,omitempty` (echoes the filter).

## search_go_context

The name stays the same so existing agents keep working.

| | Before | After |
|---|---|---|
| Description | "Search for Go code…" | "Search code (Go, C#, Python) by natural language query…" |
| `language` | n/a | **new**, optional enum: `go`, `csharp`, `python` |

Payload `SearchGoContextPayload` gains `language,omitempty`.

Router change: the exact-symbol query class also matches snake_case and dotted identifiers
(`save_widget`, `Widget.Save`). An identifier-only query still routes to exact-symbol
lookup in every language. A dotted query whose last segment is a common file extension
(`go`, `cs`, `py`, `pyi`, `yaml`, `yml`, `json`, `md`, `sql`, `toml`, `txt`, `mod`, `sum`,
`csproj`, `sln`) is a file name (`main.go`, `index.yaml`) and keeps the semantic + lexical
route.

## SymbolHit (shared by find_symbol and search_go_context)

New field `language` (string, `omitempty`; always set for indexed symbols). Field set after
the change:

`kind, name, signature?, package_name?, language?, score, doc_comment?, evidence, provenance?, confidence_class?`

## get_symbol_context

| Field | Change |
|---|---|
| `callers`, `callees` | Now return only `calls` edges. Previously any symbol→symbol edge type was included, so `implements` and `imports` rows leaked in. The shape is unchanged. |
| `implementors` | Returned for any type kind with incoming `implements` edges, not only `kind == "interface"`. |
| `bases` | **New**, `[]SymbolHit`, `omitempty`: targets of outgoing `inherits` + `implements` edges. |
| `derived` | **New**, `[]SymbolHit`, `omitempty`: sources of incoming `inherits` edges. |

Each relationship hit carries `provenance` (`syntax` for C#/Python) and `confidence_class`
(`inferred` | `ambiguous`). `trust.worst_class` also considers `bases` and `derived`.

## get_package_summary

| | Before | After |
|---|---|---|
| Description | "…of a Go package…" | "…of a package (Go package, C# namespace, or Python module)…" |
| `package_name` | required | accepts a Go package, C# namespace (`Acme.Billing`), or Python dotted module (`billing.service`) |
| `language` | n/a | **new**, optional enum; disambiguates when the same name exists in more than one language |

`exported_symbols` uses the stored `symbols.exported` flag. Resolution order is exact
match, then last-segment match (`/` for Go, `.` for C# and Python), within the language
filter when one is given.

Payload `PackageSummaryPayload` gains `language,omitempty`.

## index_status

Payload gains top-level `languages,omitempty`, a map keyed by language. It is read from the
latest `code` stage run's `metrics.languages`:

```json
"languages": {
  "go":     {"files": 120, "symbols": 900, "edges": 400, "status": "ok"},
  "csharp": {"files": 40,  "symbols": 610, "edges": 220, "status": "ok"},
  "python": {"files": 0,   "symbols": 0,   "edges": 0,   "status": "degraded", "reason": "…"}
}
```

`LanguageStatus` fields: `files`, `symbols`, `edges`, `status` (`ok` | `degraded` |
`failed`), `reason,omitempty`, `dropped_edges,omitempty` (C#/Python edges skipped because
an endpoint's SCIP id is declared by more than one file; additive, present only when
nonzero). Languages with zero files are omitted.

## Unchanged

`get_table_context` (description loses "Go" → "code"), `get_change_history`,
`get_coupling`, `save_knowledge`, and `search_knowledge` keep their parameters and
payloads. They work for C# and Python paths and symbols through the existing path- and
`scip_symbol`-based lookups.

## CLI and report

- `lens report --format json`: the code stage `metrics` includes `languages` (same shape as
  above). The markdown report adds a per-language line under the code stage.
- The `lens status` JSON shape is unchanged.
- The TUI runs panel shows metrics generically, so the new keys appear without a TUI change.
