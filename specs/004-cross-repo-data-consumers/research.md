# Research: Cross-Repository Data Consumers

Decisions behind [plan.md](plan.md). Spec: [spec.md](spec.md). Builds on spec 003's
[research](../003-shared-data-containers/research.md) (R6 query-time catalog mapping, R8 helper
hops).

## R1. Link at query time

- **Decision:** each member stores only its own facts: its helpers' data-access edges (already
  stored by spec 003), the calls it could not resolve inside its own project (*outbound calls*,
  R2), and its Python package re-exports (R3). `get_data_context`, `list_data_containers` and
  `get_symbol_context` join them across the workspace's members when they answer (R5).
- **Rationale:** FR-017 and FR-018. A consumer row names its target by qualified name only, so a
  library re-index changes every consumer's answer at once, and no member reads another's schema
  while indexing. The same rule as spec 003 R6, one code path.
- **Alternatives:** resolve while indexing the consumer against the library's schema (stale after
  the library changes; index order matters); a workspace post-pass that rebuilds links after
  every member run (fresh, but a new stage and workspace-wide work on every single-member run).
  The user picked the query-time join (approach A) during brainstorming.

## R2. Outbound calls: what the consumer records

- **Decision:** while resolving a project's calls, the resolver also returns an *outbound call*
  for each call it leaves external and whose target could be in another project. One row per
  call site (caller, line), with a *mode* and candidate *targets*:
  1. **qualified** — the target's module/namespace is pinned:
     - a bare name bound by a Python `from m import x [as y]` or `import` alias, or a qualifier
       bound by an import alias or C# `using` alias (`boundPaths`), where the bound module is not
       defined in the caller's project: target `m:x` (function) or `m:T` + name (method of `T`);
     - a C# `Type.Method(...)` whose `Type` is not found in the project: one target per `using`
       namespace of the file (`global using` included), `N:Type`;
     - a bare C# call `Method(...)` not found in the project, in a file with `using static
       N.Type;`: target `N:Type` per such directive;
     - a fully qualified `A.B.Type.Method(...)` that matches nothing in the project: target
       `A.B:Type` (and `A.B.Type:` for a module-level function, Python);
     - **constructor local** (way 3): the qualifier is a local (or module-level name) whose
       `Assign` in the same function or file is a constructor call (`T(...)`, `new T(...)`,
       target-typed `T x = new(...)`), and `T` resolves through the file's imports outside the
       project: target `m:T`. Every binding of the name in that function (or, for a
       module-level name, at module level) counts, wherever it sits, so a receiver bound to
       several types gets one target per type (T027): each constructor assigned, each branch of
       a conditional (`A() if c else B()`, `c ? new A() : new B()`) and each member of a Python
       union annotation (`x: A | B`, `Union[A, B]`, `Optional[A | B]`); None and null bind no
       type. Every bound type is a candidate, whether or not it defines the method (T027 fix
       round 1): when a type inherits it, sits on an unindexed base, lies outside the workspace
       or is the consumer's own type, the call is not linkable, and it is unresolved with
       `candidates` = the bound type count (`bound_types`) when any candidate reaches a
       container. `bound_types` only blocks a link, never makes one. A single
       declared type (`x: Base = A()`, `IStore s = new A()`) is not what the name holds. One
       binding of unknown type (a parameter, a loop or with target, a factory call), a type
       that resolves to no library target, or an annotation alone leaves the receiver without
       a type: neither linked nor counted. A C# field the function assigns keeps the values set
       elsewhere: way 5.
  2. **member** (way 5) — an untyped receiver whose in-project file, module and import steps
     found nothing, in a file that imports at least one module/namespace the project does not
     define: targets are those external imported modules (`m:*`; Python also `m.x:*` for
     `from m import x`, as `imported()` does in member mode). `local_candidates` records the
     project's same-named methods (the project-step candidate count), for member mode only.
     The receiver must get its value outside the function, so that the file's imports bound
     what it can be: a field or a `self.x` / `this.x` attribute (one attribute, not
     `self.x.y`), a module-level name of the file (not shadowed by a local of the function), or
     a name imported from one of the project's own modules that is no module itself
     (`from .deps import db; db.m()`: a module-level name of `deps`, not a call into a
     submodule `deps.db`; its `local_candidates` counts the project's same-named methods). A
     name imported from another project one segment past its module (`from shop_lib import
     main_db`, `from shop_lib.db import MainDb`) may be a submodule, a type or an object the
     module binds, which the consumer cannot tell: the resolver records the qualified row above
     and, at the same call site, a member-mode fallback over the binding module (`shop_lib:*`,
     `shop_lib.main_db:*`, with `local_candidates`). The link side uses the fallback only when
     the qualified row is not pinned: it matches no definition and names no module or type a
     member defines (an object). The fallback is never counted as unmatched (R7).
     A way-5 receiver's bindings block a link the same way (T027): a field's bindings across
     its whole class, the class's indexed bases and its subtypes (class-body `x = v` /
     `x: A | B`, `self.x = v` / `this.x = v` in any method, a C# field or property initializer,
     a member's `x = v`, an object initializer's `new T { X = v }`), a module-level name's
     bindings at module level (if/else branches included) and an own-module name's bindings in
     its module. A field assigned a parameter takes the parameter's annotation: every member of
     a union (`db: A | B`, `Union[A, B]`, `Optional[A | B]`), no type for a single type or no
     annotation (declaration typing is spec 005's). An assignment through another object
     (`x.f = v`, `self.a.f = v`, a `with` or untyped initializer) adds an unknown value to every
     field so named in the project. Two or more distinct types set `bound_types`;
     an unknown value beside known types counts as one more unless a union annotation bounds
     it. The row stays member mode; the join treats it as having `bound_types` candidates.
     Parameters and function-local names without a constructor are neither linked nor counted
     as unresolved: spec 005 types them. Parameters, loop, `with` / `using` and `catch`
     targets and assigned names are function-local: they shadow a module-level name, an
     import or a field of the same name. A run on a real workspace found that an untyped local
     (`form = make_form(); form.add_error(...)`) in a file importing any library name made an
     unindexed third-party method look like the library's only method of that name, a link on a
     guess.
- In-project edges follow the existing resolution order (FR-019), and constructor-local typing
  of a single type is used for outbound calls only (typing in-project receivers is spec 005).
  A receiver bound to two or more types is never linked to one of them on a guess, in any
  workspace (the "inferred or ambiguous, never guessed" rule of spec 001): the call targets
  each bound type's method found through its bases (step `class`); one target is an inferred
  edge, several an ambiguous edge, and a bound type outside the project or without the method
  gives no edge. The extractors collect the binding facts (assignments, locals, fields) in every
  run, so these edges are the same with or without a data declaration; only call and constant
  facts wait for a declaration (spec 003 SC-005).
- Calls into the C# builtin types, and Python calls with no import binding and no qualifier, are
  never outbound.
- C# overloads that reach different (container, direction) sets count as one candidate per
  overload (FR-005), so such a call is unresolved with `candidates` = the number of overloads.
- **Rationale:** the five ways in of the spec. Recording targets rather than a resolved symbol
  keeps the row valid when the library changes (R1).
- **Known limitation:** in member mode, when the project step finds one local candidate, the
  in-project edge is still emitted (today's behaviour) even if a library candidate also exists.
  The link side treats such a call as unresolved (local + library candidates > 1), so no
  cross-project line is attached to it; the in-project edge stays a spec 001 `inferred` edge.

## R3. Python re-exports

- **Decision:** every Python module's module-level `from … import …` is a re-export of the
  module: `from .store import UserStore` in `pkg/__init__.py` → (`pkg`, `UserStore`) →
  (`pkg.store`, `UserStore`); the same line in `pkg/main_db.py` → (`pkg.main_db`, `UserStore`) →
  (`pkg.store`, `UserStore`); `from .store import *` → (`pkg`, `*`) → (`pkg.store`, `*`). A literal
  `__all__` limits which wildcard names count (the extractor already tracks it). At query time a
  target is rewritten through the re-export table, recursively, with a visited set (FR-004) and a
  depth cap of 8. Member-mode targets `m:*` also match the names `m` re-exports.
- **In-project too:** spec 003's recogniser resolves catalog and access-class names through the
  same re-export chains inside a project (a catalog imported from a module that only imported it
  is the declared catalog). Without this, helpers that import their catalog through a sibling
  module record no access at all, and nothing downstream can link to them.
- Python makes every imported name importable from the importing module, and real libraries
  re-export through plain modules as well as packages, so `__init__.py` alone is too narrow. The
  table is one row per module-level from-import of the library: small next to `symbols`.
- **Alternatives:** resolving re-exports in the consumer while indexing (stale after the library
  changes, violates R1); `__init__.py` only (misses module-level re-exports, which a private
  acceptance run showed are common).

## R4. Definitions and exclusions at query time

- **Decision:** link targets come from each member's `symbols` rows of C#/Python, matched by
  (language, package, receiver chain, name). A new `symbols.data_excluded` column marks
  definitions that spec 003's `exclude` (paths, modules, classes) or a catalog file removes from
  data recognition; the data step sets it. Excluded definitions are never link targets and pass
  nothing on as callers (FR-006). This is how a vendored copy inside a consumer stops counting
  as a second definition.
- One qualified name defined in two members, or in two files of one member (two projects of
  one repository; storage records no project), is two candidates → unresolved (FR-002).
  Same-named C# overloads of one type in one file are one *definition group*; the group links
  only when its overloads reach the same (container, direction) set (FR-005). Overloads split
  across the files of a partial class are separate candidates, so such a call is unresolved
  (a lost link, never a wrong one).
- **Alternatives:** a copy of every definition in a link table (duplicates `symbols`); loading
  each member's `exclude` config into `lens-mcp` (the server does not read index configs today).

## R5. The join

- **Decision:** a new pure-Go package `internal/datalink` (no cgo; `lens-mcp` imports it) takes
  the members' facts and returns linked lines and unresolved calls. For a container answer:
  1. Existing fan-out: each member's lines into the container (spec 003).
  2. *Helpers*: symbol sources of `reads_table`/`writes_table` lines with class `extracted` or
     `inferred` and `hops < 3`, not excluded (FR-007, FR-008, FR-010).
  3. Fan-out: each member's outbound calls whose name is a helper name (index on
     `(language, name)`), and each member's re-exports.
  4. Fan-out: each member's non-excluded definitions with those names, plus the set of
     packages each member defines (for "defined in the workspace", FR-015).
  5. Per outbound call: expand targets through re-exports, collect definition groups across
     members (qualified: exact `package:receiver` + name; member: name under the module or a
     submodule's type). Add `local_candidates`. Exactly one group → linked to that group's
     helper(s); more → unresolved when any group reaches the container; zero → counted only for
     a qualified call whose module the workspace defines.
  6. Fan-out to the consumer members with linked calls: walk `calls` edges with
     `confidence_class = 'inferred'` backwards from the caller, up to `3 - helperHops - 1`
     levels, skipping excluded callers (FR-009). Each reached symbol gets a line at the line of
     its call into the next symbol: syntax `calls` edges gain a `line` property (the first call
     site of that caller→callee pair; additive), else the symbol's first line for edges stored
     before this feature.
  7. Merge with the stored lines per (repo, source, direction): stored wins over linked when
     ranked higher by spec 003's `Preferred` (extracted, ambiguous, then smallest line, then
     fewest hops) (FR-011).
- `list_data_containers` runs the same join for every helper in scope (step 2 without a
  container filter). `get_symbol_context` runs it forward (R8).
- **Rationale:** four bounded fan-outs, each an indexed lookup; the per-container answer is
  dominated by the number of helpers, not repository size.

## R6. Hops, `via` and the called function

- **Decision:** total hops = the helper line's hops (0 when extracted) + 1 for the boundary + the
  consumer level `k` (0 for the calling symbol). `via` / `via_scip` name the method that
  touches the container: the helper line's own `via` when it is inferred, else the helper
  itself. A new `calls` field names the library function the consumer calls, set only when it
  differs from `via`. A new `via_repo` names the member that defines the helper.
- Matches the spec's acceptance scenarios 1.1, 1.4 and 1.5 and spec 003's meaning of `via`.

## R7. Unresolved calls in answers

- **Decision:** `get_data_context` gains `unresolved_calls` (capped at 20, like `unresolved`)
  and `unresolved_call_count`: outbound calls with more than one candidate group (counting
  `local_candidates`) where at least one group reaches the answer's container. Each lists repo,
  calling symbol, file, line, the called name and `candidates`. `list_data_containers` gains
  `unresolved_call_count`: those calls across every container, plus qualified calls that match
  no definition although some member defines what they name: the type of a method target
  (`m:T`), or the module of a module-level function target (`m:`). A type the workspace does
  not define in a namespace it does (`Console.WriteLine` in a file with `using Records.Users;`)
  is not counted. A call that matches nothing reaches no container, so a kind or database filter
  leaves it out, as it leaves out the several-helpers calls whose candidates reach no listed
  container. Member-mode calls with no match are never counted (they are calls on objects that
  are not the workspace's own).
- Kept apart from the existing `unresolved` (catalog members without a value): a different
  question with different fields.

## R8. Symbol answers

- **Decision:** `get_symbol_context` on a consumer symbol walks its own `calls` edges forward
  (inferred, up to 2 levels) to collect the outbound calls it reaches, links them (R5 steps 3–5),
  and adds a data-access hit per container the linked helpers reach, with `hops`, `via`,
  `via_scip`, `calls` and `via_repo`. A container the symbol already accesses directly keeps its
  direct hit (FR-011, story 2 scenario 2).
- A helper's own symbol answer is unchanged (clarification 3).

## R9. When the indexer records outbound calls

- **Decision:** only when the workspace has a data declaration (the data step runs). Without one,
  no outbound rows or re-exports are written and earlier ones are cleared, as spec 003 clears
  data access. The rows are replaced on every code run, right after the data
  access rows. `metrics.data` gains `outbound_calls` and `reexports`.
- **Rationale:** no cost for workspaces that ask no data questions; SC-004 is measured on a
  declared workspace.

## R10. Speed check (SC-004, SC-005)

- **Decision:** an integration test behind a `perf` build tag generates a workspace of 5
  repositories × 500 functions (one Python library with helpers over a declared catalog, four
  consumers calling them through each way in) in a temp directory, indexes it with and without
  the outbound step, and asserts ≤10% index-time growth and a `get_data_context` under 1 s.
  Nothing generated is committed. It follows the existing `workspace_perf_integration_test.go`
  pattern.

## R11. Fixture

- **Decision:** extend `testdata/data-workspace` with: shop-lib helpers that are not declared
  access methods, a re-exporting `shop_lib/__init__.py` and a nested re-export package; a new C#
  library member (its own repository) with a helper class over the declared C# access class; and
  consumer code in `orders-svc` (Python) and `billing-svc` (C#) for every way in, the hop cases,
  overloads, a two-candidate untyped call, a call into the vendored copy, and calls into an
  external module. Each seeded line keeps the `expect:` comment convention, extended with
  `via=… calls=… hops=… repo=…` for linked lines and `expect: unresolved <n>` for unresolved
  calls. `make smoke` gains the cross-repository scenario.
