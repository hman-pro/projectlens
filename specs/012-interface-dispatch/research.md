# Research: Interface and Abstract-Base Dispatch

Code references are to `main` at 6e0aa7b.

## R1. Where dispatch is computed

- **Decision**: at query time in `lens-mcp`, from facts each member stores. A new cgo-free package
  `internal/dispatch` holds the logic over plain inputs; `internal/mcpserver` fetches the inputs.
- **Rationale**: "exactly one implementation" is a claim about every member. An index run sees one
  member, and a stored result would go stale when another member is re-indexed. Spec 004 joins the
  same way.
- **Alternatives**: rewriting the edge at index time (sees one project, wrong "one"); a catalog
  table written by a workspace step (stale until the step runs again, and one more step to run).

## R2. The type hierarchy is loaded whole and cached

- **Decision**: `lens-mcp` reads each member's types and base references once and keeps them in the
  `Workspace` until the member's `dispatch_meta.token` changes. The merged hierarchy is cached by
  the tuple of tokens. Each request costs one one-row query per member.
- **Rationale**: a hierarchy walk needs types below and above; doing it with one fan-out per level
  would dominate the answer time (SC-006). The largest public member has about 10k types.
- **Alternatives**: a level-by-level SQL walk (many round trips); a recursive query (cannot cross
  members).

## R3. The call fact

- **Decision**: a row in `dispatch_calls` per call reference whose receiver's effective types (spec
  005 R2) include (a) a project interface whose hierarchy declares the method, or a project type
  whose nearest definition of it is abstract, or (b) a type outside the project. `self` / `this` and
  unqualified C# calls that resolve to an abstract member of the enclosing hierarchy are (a) with the
  enclosing class as declared type; `super()` and `base` never are. Rows are stored in every
  workspace.
- For (a) the resolver also emits the `calls` edges to the abstract method, one per overload, all
  `inferred` when they belong to one declared type (`narrowed_by = "declared"`). Interface lookup
  collects the overloads of every level, because C# merges the method sets of inherited interfaces;
  a class lookup takes the nearest level, as today.
- For (b) nothing can be decided in the index run: the type may be concrete, abstract or not in the
  workspace. The row keeps the possible targets. Concrete types stay the business of
  `outbound_calls`; a type no member defines falls back to R5.
- A receiver with several effective types records how many; its dispatch is always `ambiguous`.
- A project type whose hierarchy lacks the method and has a base that may lie outside the project
  (`IUserRepository : IRepository<User, Guid>`, the base in another project) is (a) with no edge: the
  row names the declared type, and the reader finds the method above it. Found on Bitwarden, where
  the name match gave three unrelated interfaces. When no member defines the method, the name match
  stands (R5).
- An interface receiver whose hierarchy has no such method and no outside base keeps today's answer
  (extension methods).
- When a name match and a dispatched call of one caller reach the same method, the stored edge is
  the declared one.

## R4. Targets of a type outside the project

- **Decision**: `declTargets` (imports, `using`, global usings, aliases, dotted paths), plus, for C#,
  the enclosing namespace and its parents: C# sees a type of the same namespace in another project
  without a `using`, and layered solutions rely on it. The same function gives base references their
  targets.
- A set of targets is resolved at query time against the types of every member, Python re-exports
  followed. One matching type is certain; several are all possible and make the result `ambiguous`;
  none means a third-party type.
- Python re-exports are now stored in every workspace, not only with a data declaration. With a
  declaration, the data step still drops re-exports in excluded files.

## R5. Today's candidates are kept beside the new fact

- **Decision**: `dispatch_calls.name_candidates` holds the symbols today's name match gives for the
  call (empty above the ambiguity cap). Three readers use it:
  1. The value index (`resolve.go` `vi.record`) keeps recording today's candidates, in memory, so
     value sets do not change.
  2. `storage.CallSitesInto`, read by HTTP wrapper callers in the indexer and in `lens eval-http`,
     returns them beside the stored edges, with today's class.
  3. For an outside type that a project type derives from (`outsideBase`) and that no member
     defines, the query-time walk uses them as today's edges. No `calls` edge is stored for this
     case, because the index run cannot tell it from an interface another member defines (FR-004).
- **Rationale**: HTTP answers must not lose a caller or claim a closed set wrongly (FR-017). Reading
  the same candidates as today is the only change-free way; a dispatch-based replacement could be a
  later improvement.
- **Consequence**: `lens` CLI and search routing, which read stored edges only, no longer show the
  third-party name match. Documented with FR-018.

## R6. Values passed through dispatch from another project

- A value set must not be closed while a dispatched call passes another value (FR-017). A type whose
  base is outside its project already opens the sets of its methods (`libraryAbove`), and any call of
  the name in another project of the member opens them too (`paramOpen`). What remained is a call in
  the same project whose name match was narrowed past the implementation, such as one a class inherits
  from a base that does not name the interface; `main` closes the set there. **Decision**: the value
  index keeps every dispatched call, and `runThrough` opens the parameters of a method that such a
  call can run without being one of its recorded sites.

## R7. Finding implementations

Input: declared type T, method name N. Over the merged hierarchy:

1. Collect the abstract methods named N on T and above (all levels for an interface, the nearest for
   a class). None: not a dispatch.
2. Walk down from T. For each type D below (interfaces only when they give N a body), the method D
   runs is the nearest definition of N from D up through its classes, then interface default bodies.
   Abstract: D is no implementation. Not found and D has an unresolved base: D may implement N
   unseen, which makes the result uncertain.
3. A default body found in step 1 is itself a candidate.
4. Group by owning type. Within a type, an explicit implementation (R8) of the interface wins over a
   method of the same name. Overloads whose parameter count matches no abstract overload are dropped
   unless that leaves none.
5. The result is certain when there is exactly one group, T is certain and single, every base link on
   some path from T to the group's type is certain, no uncertain link leads to another group, no
   step-2 uncertainty exists, T is not a Python `Protocol`, and no asked member lacks facts (R10).

A base link is certain when the project gives one candidate by the class, file, module or import
step, or when its targets match exactly one type in the workspace. It is uncertain when only the
project-wide name step found it, when it is ambiguous or above the cap, or when nothing resolves it
and it has no target at all (it is then linked by simple name).

## R8. Explicit C# implementations

- The extractor ignores `explicit_interface_specifier`, so `void IStore.Save()` is a method `Save`.
  **Decision**: store the interface's simple name in `symbols.explicit_interface`. The name, SCIP id
  and edges do not change; only step 4 of R7 reads it.

## R9. Data answers

- **Decision**: `datalink.Callers` becomes a walk that crosses members: a step to a caller is an
  `inferred` in-member call edge or a certain dispatch. Seeds are the stored helper lines (first
  step by dispatch only, since the index run already walked the edges) and the lines `Link` returns.
  An uncertain dispatch of a reached symbol adds an unresolved call and ends the path. The budget and
  `Preferred` stay.
- Dispatch at every level is needed because layered code crosses an interface per layer
  (controller → service interface → repository interface).
- `Forward` (symbol context) follows certain dispatches too and adds the reached implementations'
  own stored lines.
- `Link`: an all-abstract declared row pins its site when its dispatch found at least one
  implementation, so the name-only fallback no longer decides. With none, today's fallback stays.
- Excluded definitions are removed before implementations are counted in data answers.
- The index-time hop walk skips `declared` edges, so a default body cannot pass access to callers.

## R10. Members without facts

- `dispatch_meta` has one row once a code run stored the facts, with a version. A member with C# or
  Python symbols and no row, or another version, is listed in `reindex_needed`, and no dispatch is
  certain. A member with neither language needs none. The no-change index path stores the facts when
  the row is missing or old, as it does for HTTP facts, so a plain `lens index` is enough.

## R11. Performance

- Symbol context runs one query per frontier symbol today (`retrieval/graph.go` `bfsTraverse`). The
  new two-level walk batches each level, which pays for the added lookups.
- The linker now runs in every workspace for targets and re-exports. Outbound rows are still built
  only with a data declaration.
