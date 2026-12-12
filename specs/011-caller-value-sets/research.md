# Research: Caller Value Sets for HTTP Callers

Decisions made while planning spec 011. Each names what was chosen, why, and what was rejected.

## R1. Where value sets are computed

**Decision**: In `internal/syntax/resolve`, in a new `values.go`, reusing the spec 005 binder's
indexes (assignments by file and symbol, locals by file, symbol and name, field bindings by type,
`hierarchy`, `outside`, constructor scopes) and the resolver's call candidates. The indexer runs it
inside the HTTP facts step and hands the result to `httpeval` through a cgo-free interface that
`httpeval` defines.

**Rationale**: The binder already answers "every binding of this name in this scope" for receiver
typing; value sets ask the same question for string values. `resolve` imports no tree-sitter, but
`httpeval` must not depend on `syntax` types either (it is imported by `mcpserver` and the
evaluation command), so the hand-off types live in `httpeval` and `internal/indexer` adapts.

**Alternatives**: extend the text regexes in `httpeval` (approach A of the brainstorm: rejected by
the user, cannot know when every value is seen); a new package beside `resolve` (would have to
export the binder's internals).

## R2. Hand-off key between the text extractor and the syntax side

**Decision**: Match by file plus the line and byte column of the URL argument's first byte. The
syntax extractors record, for each `Call`, the start position of each argument's value expression
(`Call.ArgPos`, 1-based line, 0-based byte column; for a keyword argument the value, not the
keyword). `httpeval` computes the same position for the URL argument of a raw call (`callAt`
already has its offset) and for the argument a wrapper call site binds (`boundArgument` already
parses argument offsets). A query that matches no syntax argument, or more than one, gets an open
set with reason `ambiguous_call`.

**Rationale**: `RawCall.Line` is the line the call starts on, `syntax.Call.Line` the line of the
called name, and `URLExpr` is collapsed and redacted, so line plus text cannot be matched reliably.
A column within a line survives `\r\n` line endings, which byte offsets into the joined text would
not.

**Alternatives**: byte offsets (break on CRLF files); line plus callee name plus argument index (two
calls of one name on a line collide, and C# fluent chains put the name on another line).

## R3. Value representation

**Decision**: A value is an ordered list of parts: a literal text, a *leaf* (an expression the
member's bindings do not explain, rendered with `syntax.Expr.String()`, for example
`settings.API_URL` or `Routes.Users`), or opaque (`*`). The syntax side follows names, fields,
parameters and call results; `httpeval` resolves each leaf exactly as it resolves an operand today
(path constants, config base URLs) and turns any other leaf into `*`.

**Rationale**: Config values and member-wide path constants are read by `httpeval` (tracked config,
redaction); keeping their rules in one place avoids two resolvers drifting. The syntax side only
decides which expressions a name can hold.

**Alternatives**: move config resolution into `resolve` (duplicates `ReadConfig` and the redactor);
return finished strings (loses the leaf/config distinction FR-009 needs).

## R4. String-building expressions

**Decision**: New `syntax.Expr` kind `ExprConcat` ("concat") with `Args` as ordered parts: Python
f-strings and `+`, C# interpolated strings, `+` and verbatim/raw strings. Each part is an `Expr`
(`ExprString` for literal text). Format specs (`{x:>8}`) are dropped; `%` formatting stays
`ExprOther`. `.format(...)` and `string.Format(...)` are already `ExprCall` with an `ExprString`
receiver or first argument and are interpreted by the value evaluator. A concat with no literal
operand (`a + b`) stays `ExprOther`.

The binder treats `ExprConcat` exactly as `ExprLiteral` ("holds no library type", spec 004 way 5,
spec 005): one switch arm, pinned by a test that binds a receiver to an f-string and expects no
library type.

**Rationale**: FR-006 building blocks need the parts; reusing `ExprLiteral` would lose them.

## R5. New extractor facts

| Fact | Shape | Why |
|---|---|---|
| `Return` | `{FromSymbol, Value Expr, Line}` per `return v` (bare `return` and `return None` record `ExprNull`) | FR-005 call results |
| `Assign.Aug` | `true` for `x += v` (and `-=`, ...) to a simple name; Python `self.x += v` and C# `this.x += v` become a `Field` with `Aug` | FR-007 open on augmented assignment |
| `Local.Param` | parameter position (0-based), `-1` for other locals; `Local.Default *Expr`; `Local.Variadic` for `*args`, `**kwargs`, C# `params` | FR-004 call-site binding, defaults, open on variadics |
| C# constructor initializer | a `Call` with `Expr.Text` `base` or `this`, `FromSymbol` the constructor | FR-007 open when a base-constructor argument feeds a field |
| `Call.ArgPos` | position per argument (R2) | hand-off |

Calls and Constants are collected in every run: `FileContext.Facts` is removed (Complexity
Tracking). `Return` and `Assign.Aug` are collected in every run too.

## R6. Evaluation rules

- Entry: the syntax `Call` whose argument starts at the query position, its argument `Expr`, and the
  call's `FromSymbol` as scope.
- **Name** in a function: every `Assign` to it in that scope (order ignored), plus `Local` facts:
  a parameter → parameter rule; a `Declared` local with no assignment adds nothing; any other
  `Local` (loop, with, tuple, out) → open `unknown_binding`. Not a local → module-level name
  (Python) / field (C# bare name) / leaf.
- **Field** (`self.x`, `this.x`, bare C# field): `binder.field`-style walk over `hierarchy(k)`
  collecting string values instead of types; `outside` or any `Aug` binding → open
  `unknown_binding`; no binding at all → open `unknown_binding` (empty set, FR-007). A value naming a
  parameter of the binding symbol (constructor) follows the parameter rule from that symbol.
- **Parameter**: call sites from the resolver's per-reference candidates, reversed (R7), each
  argument bound by keyword or position, the default when omitted; hop count +1, limit 3; no call
  site → open `no_call_site`; a variadic parameter, or a constructor parameter of a type reached by a
  `base(...)`/`this(...)` initializer → open `unknown_binding`. Hop 1 of a wrapper caller is bound by
  the query (R8), so fan-out stays in `httpeval`.
- **Call result**: candidates of the call's reference (resolver, typed receivers included); every
  `Return` of every candidate, with parameters bound to the call's arguments (one hop); no project
  candidate → the call is a leaf if it is `.format`/`string.Format` (interpreted) or open
  `library_call` when the call is the whole value, `*` when it is one part.
- **Cond**: both branches. **Null**: adds no path (a `return None`). **Literal/Other** as a part:
  `*`; as the whole value: open `unknown_binding`.
- **Concat**: product of the parts' sets (cartesian), each part capped; the result capped at 16
  values, else open `too_many_values`.
- Cycles (a name reached again on the evaluation stack) → open `unknown_binding`. Results are
  memoised per (file, symbol, name) and per (call reference) within one run.
- Form: the first form followed from the URL expression (`local`, `field`, `parameter`,
  `call_result`) and its name, as today's `path_source`.
- `own_local`: true when every value comes only from literals, leaves and assignments to locals of
  the call's own function (no field, parameter or call result followed). A wrapper caller is its call
  site (R8), so the argument the query binds at hop 1 counts as the caller's own expression; hops 2
  and 3 are parameters.

## R7. Call sites for parameters and candidates for call results

**Decision**: `resolve` exposes a run that, besides edges, keeps per call reference its resolved
candidate symbols (`[]*entry`, already computed when emitting edges). The value index reverses them
into callee → call sites. The indexer keeps the result of the run that resolved this run's syntax
edges; on the no-op path it runs `resolve.Resolve` only when the HTTP facts are stale (the step
runs then anyway).

**Rationale**: the stored `calls` edges keep only the first call-site line per caller/callee pair,
and `httpeval`'s `CallSite` list covers only wrapper symbols; parameters need every site.
Reusing the in-memory resolution keeps SC-005's 10% budget.

## R8. Wrapper callers (hop 1)

**Decision**: `httpeval` keeps `BuildCallers` fan-out. For a wrapper caller the query carries the
raw call's URL argument position plus, for the wrapper's parameter, the position of the call-site
argument; the evaluator binds that parameter to the call-site argument's set (hops 2 and 3 follow
from the call site's function). A call site whose argument `boundArgument` cannot find no longer
drops the caller: it yields a caller with an open set, reason `no_call_site`.

## R9. State, linking and shortlist in `httpeval`

- `Resolution` gains `Values` (per value: `Full`, `Host`, `Segments`, `Tail`, `Pattern`),
  `Closed`, `OpenReason`, `OwnLocal`, `Patterns` (sorted, deduplicated, redacted).
- State: closed, one value, fully literal path, `OwnLocal` → `resolved` (Full from that value);
  any other closed set → `several`; open → today's state and pattern from the text rules.
- Rules decider: `several` links `matched` only when `OwnLocal`, every value resolves and all reach
  one endpoint (FR-010); otherwise no rule match.
- Shortlist: score per endpoint = best score over values; for a closed set, endpoints some pattern
  `MayReach` first, then the rest by today's order (FR-012).
- Host: a `several` call is placed by the host map or matched only when every value has the same
  host (FR-013).
- A field the text rules resolve today through a config key name (`self.base_url` matching `base_url`) now gets a closed set from its assignments; when that set is not own-local it is `several` and no longer matched by rules (FR-009). This is intended (closed = "what the member's code shows"); the benchmark reports the matched count before and after.
- The model prompt template is unchanged (FR-014); the `resolved` hint it already carries is
  computed from `Res.Full`, which a `resolved` value set now fills.

## R10. Storage

- Member: no migration. `Caller.Res` (JSONB) gains the R9 fields; `ExtractorVersion` "2" → "3", so
  every member re-extracts once (FR-020). Facts of version 2 read as today (no value sets).
- Catalog `c004_http_value_sets`: replace `path_pattern TEXT` with `path_patterns TEXT[]`, add
  `path_values INT NULL`, `path_open_reason TEXT NULL CHECK (...)`, and re-create the `path_state`
  CHECK with `several`. Rows are replaced on every link run (spec 010), so no backfill.

## R11. Callers answer and the counted part

- `httpeval.CannotRuleOut` becomes `httpeval.Classify(call, endpoint) Part` returning `PartNone`,
  `PartNotRuledOut` or `PartNotFit`. `PartNotFit`: every spec 010 rule passes except `MayReach`, and
  the call's set is closed; it is checked last (FR-015). A closed call is `PartNotRuledOut` when any
  pattern may reach the route. `CannotRuleOut` stays as a thin wrapper for existing tests.
- The SQL pre-filter `NotRuledOutCandidates` already returns every call that is not `resolved`, so
  `several` rows reach the Go filter without change.
- Payload keys: `not_fit_total`, `not_fit_by_member`, `not_fit` (listed only with the new follow-up
  parameter `not_fit_repo`, one member or `*`, uncapped like `unresolved_repo`). `not_fit` is an
  empty list otherwise.

## R12. Evaluation command reads stored facts

**Decision**: `lens eval-http` reads each member's stored caller facts (prepared callers with value
sets) when their facts version matches the current one; it falls back to text re-extraction only
with `--reextract` (today's behaviour), which skips value sets and says so in the report. It
reports counts by path state and open reason (FR-022).

**Rationale**: value sets need the syntax parse, which only the `lens index` run has; facts in the
member are what the link step reads, so scoring them measures what ships (constitution III).

## R13. Held-out set first

The fresh blind private held-out set is labelled in the maintainer's private kit before any rule is
written (SC-003), by two blind labeller subagents per group, adjudicated after the rules are in.
Nothing of it enters the repository. Build order after it: field, local, call result, parameter
(the development sets' miss mix).
