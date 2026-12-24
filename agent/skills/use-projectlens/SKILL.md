---
name: use-projectlens
description: MANDATORY — call the ProjectLens MCP tools BEFORE Read/Grep/Glob for any question about code structure, behavior, history, data flow, or impact. Applies to all agents (Claude, Cursor, Codex, etc.).
---

# Use ProjectLens First

This repo has a local intelligence service — **ProjectLens** — served by the
`projectlens` MCP server at `http://localhost:8484/<workspace>/<repo>/mcp`.
It has already parsed every Go, C#, and Python symbol, every database table,
every git commit, and every saved lesson into a searchable graph — for this
repository and for the other repositories in its **workspace**. **Querying it is faster, cheaper, and more accurate than re-discovering
the codebase with Read/Grep/Glob.**

## The rule

Before you open files, grep, or list directories to answer a question about
**what the code does, where it lives, who calls it, what it touches in the
database, how it has changed, or what depends on it** — call ProjectLens
first.

If a ProjectLens call answers the question fully, **stop**. Do not also grep
"to double-check". The index is the source of truth for structural facts.

## Decision flow

```
Question received
       │
       ▼
Is it about code structure / behavior / history / data flow / impact?
       │                                       │
      yes                                      no
       │                                       │
       ▼                                       ▼
Pick a ProjectLens tool                 Use Read/Edit/Bash normally
(table below)                           (file contents, edits, shell)
       │
       ▼
Got the answer?
       │           │
      yes          no (need a specific line, exact source)
       │           │
       ▼           ▼
   Done        Read only the 1–2 files ProjectLens pointed at
```

## Tool picker

| Question pattern | Tool |
|---|---|
| "Where is `<name>`?" / "Find symbol X" | `find_symbol` |
| "How does X work?" / "How is Y handled?" (natural language) | `search_code` |
| "What calls X? What does X call? Who implements interface I? What does class C extend, and what extends it?" | `get_symbol_context` |
| "What does package / namespace / module P do? What does it export?" | `get_package_summary` |
| "Which code reads/writes table or container T? What columns does T have?" | `get_data_context` |
| "What data does the workspace have? Which containers does each repo touch?" | `list_data_containers` |
| "Who calls this HTTP endpoint? Which services does repo R call, and who calls R?" | `get_http_links` |
| "When was X last changed? Who changes it? What's the recent history?" | `get_change_history` |
| "What files change together with X?" / "If I edit X, what else should I touch?" | `get_coupling` |
| "Is the index fresh? When did it last run?" | `index_status` |
| "What do we know about <topic>?" / "Any lessons on Y?" | `search_knowledge` |
| "Remember that …" / "Save this lesson" | `save_knowledge` |

Knowledge anchored to a symbol or package auto-surfaces inside
`get_symbol_context`, `get_package_summary`, and `search_code` — no
extra call needed.

## Naming one symbol

`get_symbol_context` and `get_change_history` answer for exactly one
symbol. They never guess between several.

- **Pass `scip_symbol`** when you have one. `find_symbol` hits,
  `search_code` symbol hits, callers, callees, and candidates carry it.
  When set, it is the only lookup.
- A unique `name` works on its own. Narrow a shared one with
  `Receiver.Name` or `package.Name` (`KnowledgeListFilters.Validate`);
  both tools also take `file_path`. Go spellings like `(*T).N` and `T.N()` work.
- **`ambiguous: true`** means the name matched several symbols:
  `candidates[]` (at most 20; `candidate_count` is the total), and no
  callers, callees, or history. Pick the candidate the question is about by
  its file and kind, and call again with its `scip_symbol` (plus `repo` from a
  workspace endpoint; if the candidates share one `scip_symbol`, pass `file_path`). If you cannot
  tell which one, ask or check each. Never report one candidate's answer as
  the answer for the name.

## Workspaces and the `repo` argument

This repository is the session's **home**: one member of a workspace of
repositories. Every tool takes an optional `repo` argument:

| `repo` | Searches |
|---|---|
| omitted | The home repository only. |
| a member slug, e.g. `"billing"` | That repository only. |
| `"*"` | Every repository in the workspace. |

- **Default to home.** Most questions are about this repository.
  Exception: `get_data_context` and `list_data_containers` default to every
  repository, since shared data is read and written across services.
- **Name a member** when the question is about another service ("how does
  billing compute tax?").
- **Use `"*"`** for "who else defines / uses / calls X" across services, or
  when the home repository has no match for something that should exist.
- Every hit carries `repo`; the text tags hits `[repo]`. Quote the
  repository with the location.
- **Read `scope`** on fan-out results: `scope.skipped[]` lists members that
  were not searched (`missing`, `not_indexed`, `not_ready`, `error: …`), and
  `scope.truncated: true` means the merged list was cut — `scope.counts`
  gives matches per member; narrow with `repo`. Never call an answer complete
  while members were skipped.
- **`ambiguous_repo: true`** (`AmbiguousMemberPayload`) means the name exists
  in several members (`candidate_repos[]`). Call again with `repo` set to one of
  them; do not guess.
- An unknown slug returns an error listing the members. "added after the
  server started" means the user must restart `lens-mcp`.
- **Before trusting a cross-repo answer**, call `index_status` with
  `repo: "*"` once and check each member's `state` and `stale`.

## Languages and trust labels

ProjectLens indexes **Go, C#, and Python**. Every tool works for all three.

- **Filter by language** when a name is likely shared across languages: pass
  `language: "go" | "csharp" | "python"` to `find_symbol`,
  `search_code`, or `get_package_summary`. Every symbol hit carries
  `language`.
- **"Package" means** a Go package, a C# namespace (`Acme.Billing`), or a
  Python dotted module (`billing.service`).
- **Qualify a shared member name** with its type or module: `find_symbol`
  with `Widget.Save` or `reports.service.build_rows` returns that member, not
  every `Save` or `build_rows`.
- **C#/Python kinds** include `class`, `record`, `enum`, `delegate`,
  `constructor`, `property`, `field`, `event`, and `module_var`, next to
  Go's `func`, `method`, `struct`, `interface`, `type`, `const`, `var`.

Go relationships come from the type checker and call graph (`provenance:
parser` / `callgraph`). C# and Python relationships are resolved from source
text, **best-effort**, and carry `provenance: syntax`. Read the
`confidence_class` on each hit:

| `confidence_class` | Meaning | What to do |
|---|---|---|
| `extracted` | Read directly from the code (Go parser, SQL scanner). | Trust it. |
| `inferred` | Exactly one candidate matched after narrowing (class → file → module/namespace → imports → project). | Trust it for discovery; it can still miss dynamic dispatch. |
| `ambiguous` | One of N same-named candidates (N ≤ 5 by default); every candidate is listed. | **Verify** by reading the call site before stating which one is called. |

Syntax edges never cross languages, projects, or repositories. A call with zero candidates,
or more candidates than the cap, stores **no** edge — so an empty `callers`
list for a C#/Python symbol means "none resolved", not "proven unused". Say
so when it matters.

In `get_symbol_context`, `callers` and `callees` are **call edges only**.
A hit with `dispatch` was reached through an interface or abstract class
(C#/Python): `through` is the interface method, `implementations` how many
types implement it. `inferred` means it is the only implementation in the
workspace; `ambiguous` means any of them may run, so open the call site or the
service registration before you name one. `dispatch_over_cap[]` names interface
methods with too many implementations to list: find them with `find_symbol` on
the method name and `repo: "*"`. `implementors` and `derived` show only types of
the same project, so an empty list there does not mean there are none. `reindex_needed[]`
names repositories whose index is too old for certain answers: tell the user.
Callers in other repositories are not listed.
Type hierarchy lives in `implementors` (types that implement this one),
`bases` (what this type extends or implements), and `derived` (types that
extend this one).

## Common workflows

These are the recurring shapes. Follow them — don't reinvent.

### Trace a behavior or symbol

> "Where is supplier funding approval implemented?"

1. `find_symbol` for the obvious name. If miss, `search_code` with the
   natural-language description. Still nothing, and it may live in another
   service: repeat with `repo: "*"`.
2. `get_symbol_context` with the hit's `scip_symbol` → callers, callees,
   implementors.
3. `get_package_summary` on its package → role in the system.
4. Open the top 1–2 files only to verify specifics.
5. Summarize: entry point → key steps → exit point.

### Investigate a failing or relevant test

> "Why is TestSupplierFundingApproval failing?"

1. `search_code` with the test name or behavior.
2. `get_symbol_context` on the production symbol under test → dependencies.
3. `get_package_summary` on the test's package.
4. Read the test file + the production file.
5. Explain: what the test expects vs what the production code does, and where
   they diverge.

### Estimate change impact

> "What breaks if I change `SupplierFunding.Approve()`?"

1. `find_symbol` to lock down the target and its `scip_symbol`.
2. `get_symbol_context` with that `scip_symbol` → all callers +
   implementors + derived types. For a
   C#/Python target, check each hit's `confidence_class`; read the call
   sites behind `ambiguous` hits before counting them.
3. `get_package_summary` for each affected package (cap at 5).
4. `get_coupling` on the file → other files that historically change with it.
5. For an HTTP handler, `get_http_links` `mode=callers` (below) → the other
   services that call it. For an exported or shared name, `find_symbol` with
   `repo: "*"` → other services that define or reference the same name.
   gRPC and queue calls are not linked, so treat that as a lead, not proof.
6. Summarize:
   - Direct callers that would break
   - Implementors and derived types that need updating
   - Packages that depend on this package
   - Confidence (high/medium/low) based on graph completeness and on how
     many hits are `ambiguous` or source-text-only (`provenance: syntax`)

### Map HTTP calls between services

> "What breaks if I change `GET /invoices/{id}`?" / "Which services does `storefront` call?"

1. **Before changing an endpoint's route, method, payload or behavior**, call
   `get_http_links` with `mode=callers`: `symbol` = the handler (a name or
   `scip_symbol`), or `repo` + `route` (+ `method`). A handler lookup without
   `repo` searches only the home repository; pass `repo: "*"` for every one.
   `ambiguous: true` lists `candidates[]`: call again with one's `scip_symbol`.
2. For service dependencies use `mode=dependencies` (what `repo` calls),
   `mode=dependents` (who calls `repo`) or `mode=map` (every pair). Note
   `dependents` leaves out a member's calls to its own endpoints (they are in
   `map.self`), while `dependencies` includes them.
3. Read each caller's `label`:

   | `label` | Meaning | What to do |
   |---|---|---|
   | `matched` | A rule matched the call to the endpoint. | Trust it (`inferred`). |
   | `model_linked` | The model chose it with a score at or above the measured cutoff (`evidence` shows what it saw). | Trust it for discovery; check `evidence` when the change is risky. |
   | `possible` | The model's best guess, below the cutoff or with none recorded (`ambiguous`). | **Verify** the call site before counting it. |
   | `unresolved` | No link. Listed under `unresolved` with its `rank` among the call's candidates. | These are candidates, not callers and not exclusions: **check them** before saying a change is safe. |
   | `external` | Host named by no member's config (`external_host`). | Not a workspace service. |

4. `unresolved_capped: true` means only 50 of `unresolved_total` are shown;
   pass `unresolved_repo` (a member, or `"*"`) for that member's full list.
   **The answer is not closed while `not_ruled_out` is non-empty.** That part
   lists calls whose URL path is not fully known (`path_state` `partial`,
   `unresolved` or `several`) and that the known part of the path does not rule out, plus
   model links elsewhere that list this endpoint as a candidate. Any of them
   may be a caller. Do not say a change is safe, or that an endpoint has no
   callers, before you have dealt with them:
   - Read `not_ruled_out_total` and `not_ruled_out_by_member`. If
     `not_ruled_out_capped` is true, only the first 50 are shown (most shared
     literal segments first).
   - Narrow with `unresolved_repo=<member>`: it lifts the cap for that member
     in both `unresolved` and `not_ruled_out`. Work through the members with
     the most plausible callers first.
   - For each call, open its `file` and `line` and follow `path_source` in the
     code: `parameter` (a parameter of the calling function, so look at its
     callers), `local` (a local variable), `field` (an attribute or property),
     `call_result` (the result of another call), `unknown` (no help).
     `path_source_name` names the variable or field. Rule the call in or out
     by what the path really is, then say which you ruled in, which out, and
     how many you did not check.
   - `host_map_declared: false` means the workspace has not told ProjectLens
     which host belongs to which member, so the list is longer than it needs
     to be; the user can narrow it by declaring `http_links.members`
     (`docs/operations.md`). `members_without_path_state` lists members whose
     facts predate path sources; their calls cannot be narrowed until they
     are re-indexed.
   - **`several` and `path_patterns`.** A call with `path_state: several`
     has a closed value set: its own member's code shows every value the path
     can take (`path_values` of them), listed in `path_patterns` (`*` is an
     unknown part). Read the patterns instead of following the code: if one
     can be this endpoint's route, the call may be a caller, and it is in
     `not_ruled_out`. A closed set is what that member's code shows, not a
     proof: a value can still arrive from outside it.
   - **`path_open_reason`** says why an open (`partial`/`unresolved`) call
     has no list: `unknown_binding` (loop variable, reassigned in place, a
     field set elsewhere: read the code), `no_call_site` (nothing in the
     member passes this parameter: look at other members and entry points),
     `library_call` (a library builds the value), `too_many_values` (more than
     16), `ambiguous_call`, `go` (Go members have no value sets). `no_value_sets`
     (the member is in `members_without_value_sets`) means its facts predate
     value sets: it needs a re-index, and its calls are never in `not_fit`.
   - **`not_fit_total` and `not_fit_by_member`** count calls whose visible
     values cannot reach this endpoint: by the member's own values they
     cannot call it, so they are not shown as callers. That is not proof of
     absence: another value may reach them from outside the member's code. When this endpoint's change could matter to a
     member's counted calls, call again with `not_fit_repo=<member>` (or
     `"*"`) and check the calls whose `path_patterns` look close. A call
     with a closed set can also appear in `unresolved` for an endpoint its
     values cannot reach; treat that as a shortlist candidate to check, as
     for any `unresolved` call.
   - Every caller has `path_state`; `resolved` means the path text is known
     from the code, starting at `/` or a host. A link on a resolved call can
     still be wrong (a lookalike route), so weigh `measured`.
   - `measured` on a linked caller is the label's **measured precision** on
     the public benchmark, with its 95% interval (`low`, `high`) and sample
     size `n`. `{"status": "not_measured"}` means fewer than 10 links were
     measured. It is not `confidence`: `confidence` is the decider's own score
     for this call and is unchanged. Use `measured` to decide how much
     checking a link needs, not to skip it.
5. **`members_without_facts` means unknown, not "no callers".** Those members
   have no stored HTTP facts (or are not ready to read); tell the user they
   need a re-index (`lens reindex`, which re-runs the link step itself; `lens
   migrate` first if `lens status` says the member is not ready). The same
   holds for a `link_run` that is missing (no run yet) or `failed` (the
   answer is the last completed run).
6. A symbol you already looked up with `get_symbol_context` carries an `http`
   block (`serves[]`, `calls[]`) when it is a handler or makes calls; it caps
   callers at 10, `get_http_links` lists all. Both read the same link set.
7. The link set is only as complete as the shortlist: a caller whose true
   endpoint was not among a call's candidates cannot show up as its caller,
   even as `unresolved`. For a risky change, also grep the route string.

### Map data flow

> "Which code writes to the `users` container?" / "Can I change the shape of `orders`?"

1. `get_data_context` with the container or table name → readers, writers
   and references across **every** repository of the workspace (the
   default, even from a member endpoint), plus columns for a SQL table.
   **Call it before changing shared data** (a container's document shape, a
   table's columns, a container name in a catalog), and before saying who
   uses it.
2. `ambiguous: true` means the name exists in several databases
   (`candidates[]`): call again with `database` (and `kind`), or with
   `repo` for a SQL table candidate that carries one (each repository's
   SQL tables are its own database). Do not merge or pick one
   yourself. `not_found` and `ambiguous` answers still carry
   `unresolved[]` when there are any.
3. Read the trust on each line: `extracted` is a direct access; `inferred`
   reaches the container through a helper (`via`, `hops`); `ambiguous`
   could not tell the database and lists `candidate_databases`, so read
   the call site before counting it. `reference_lines` name the container
   without reading or writing it. `unresolved[]` are accesses through a
   catalog member no indexed repository defines: they might be this
   container.
   A line with `via_repo` is a consumer in one repository reaching the
   container through a helper defined in **another** (`via` is the method
   that touches it, `calls` the library function the consumer calls when
   that differs, `hops` counts across the boundary). Read it as "may
   access": lines are flow-insensitive, so a helper that touches the
   container only under a flag still links every caller. Open the helper
   before saying the consumer needs a change.
   `unresolved_calls[]` (`unresolved_call_count` the total) are calls that
   several candidate helpers match, one of which reaches this container:
   none is attributed, so check each before saying who is safe. This is not
   `unresolved[]` (catalog members without a value). A consumer missing from
   the list may still reach the container through an untyped parameter or a
   second library, which are not linked. `through` on a line or an
   unresolved call is the interface method the call passes.
   **SQL tables of Django models and EF Core entities** (`provenance: orm`, `models[]` names the
   classes) read differently:
   - `extracted`: the code names the model, whose table name is stated.
     `inferred`: the table name is the framework's default, or the model is
     known through a variable, a loaded row, a type or a project method
     (`via`). `ambiguous`:
     the code allows several models, so the table itself is unsure and the
     line has no `candidate_databases`; read the call site.
   - `reference`: the code uses the table, but the direction is unknown (a
     project method that shows no read or write, an unknown extension
     method, or `raw()`). Before a schema
     change, treat it as a possible writer and open it.
   - `model_tables_missing[]` names repositories whose model tables are
     unknown until `lens reindex` runs there. A `not_found` or an empty
     answer proves nothing about them.
   - C#: a function that loads a row and changes it is a writer (`both`),
     with or without `SaveChanges`.
   - C#, `for_classes` on a line (`for OrderRepository` in the text): the
     symbol is a function of a generic base class (`Repository<T>`), and it
     touches this table for objects of those subclasses only. Callers
     through a subclass are not split by table: `get_symbol_context` on it
     lists the callers for every table, so keep those that use a class in
     `for_classes`.
   - C#: code that uses a generic repository by its entity
     (`IRepository<Order>` from the container, `new Repository<Order>(db)`)
     is a reader or writer itself, with the repository's function in `via`.
   - C#: a query that another member hands out is a `reference` there, and
     what its callers do with it is not listed. When `index_status` shows
     `generic_entity` in `unattached`, Grep for `<Order>` before saying
     that nothing uses the table.
   - Lines are the code that makes the access, never its callers: use
     `get_symbol_context` on a reader or writer for those.
   - Go lines (`sql_scanner`) are missing if `index-datastore` has not run
     since the last code run that changed the Go files.
4. `get_symbol_context` on the most relevant writer to confirm the path;
   its `data_access[]` lists everything that symbol touches, including
   containers it reaches through a helper in another repository (`via_repo`).
5. `get_change_history` on the main writer if "what changed" matters.

For an overview ("what containers exist, and who touches them?") call
`list_data_containers`, optionally with `kind` or `database`; its
`unresolved_call_count` counts unresolved calls across the workspace (not
`unresolved_count`: catalog members without a value). Containers are
recognised only when the workspace declares its data (`datastore.data`);
with no declaration only SQL tables appear, from `.sql` migrations and from
Django models and EF Core entities (kind `sql`; listed even when no code uses them).
`index_status` shows a `data` block per member when there is a declaration,
and always `model_tables`: `null` means unknown, re-index the member, not
"no tables". Its `models_without_table` and `unattached` counts are the known
gaps; when they are not 0, say that the list of readers and writers may be
incomplete. `accesses` and `unattached` are not parts of one total.

## Anti-patterns

These are the failure modes to avoid:

- **Grep-first.** `grep -r SupplierFunding` before any MCP call — you've just
  wasted tokens re-doing what the index already answers.
- **Read-then-confirm.** Reading a 500-line file to find one function when
  `find_symbol` returns the exact location.
- **Broad exploration.** `ls internal/` and opening files at random instead
  of `get_package_summary`.
- **Re-deriving history.** `git log --oneline file.go` when
  `get_change_history` already has it indexed and ranked.
- **Ignoring stale index.** If results look wrong or empty, call
  `index_status`. If stale, surface that to the user — don't silently fall
  back to grep and pretend the index is fine.

## When NOT to use ProjectLens

- Reading **full file contents** — use `Read`.
- **Editing** code — use `Edit` / `Write`.
- **Running** commands, tests, builds — use `Bash`.
- Questions about **languages other than Go, C#, and Python**, configs,
  prose docs, `.pyi` stubs, or notebooks — use Read/Grep.
- **Test code** (any language) — it is not indexed; Read/Grep it.
- **gRPC, queue and generated-client dependencies** and **imports** — not
  recorded; use `repo: "*"` to find same-named symbols, then Read/Grep the
  call sites. (HTTP calls between services: `get_http_links`.)
- **SQL strings in C#/Python and ORMs other than Django and EF Core** (EF6,
  Dapper, SQLAlchemy, cursors) — not recorded, so a table without such readers may
  still have them: Read/Grep. Covered: Django models, EF Core entities, SQL in Go, and declared
  document-database access from C#/Python. For both, tables reached
  through a relation, columns of a table with no `.sql` migration, and models
  defined in another repository are not covered.
- Questions about **the user's own intent or this conversation** — answer
  from context.

ProjectLens is for **discovery and context**, not for code manipulation.

## Proactive freshness check

Before any **high-impact** task — change-impact estimate, multi-file
refactor, data-flow audit, migration planning, deep debug of unfamiliar
code — call `index_status` once at the start of the turn (with `repo: "*"`
when the task spans repositories). One cheap MCP
call beats building a long answer on stale facts.

Skip the proactive check for:
- Quick lookups (`find_symbol`, single `get_symbol_context`).
- Questions that don't depend on the graph being fresh (definitions
  rarely move between hours).

Treat the index as stale and surface that to the user when, for a member
the question is about, any of:
- `members[].stale == true` (indexed commit differs from HEAD, or the tree
  is dirty) AND the question is about current state, OR
- `members[].state` is `not_indexed`, `not_ready`, or `missing`, OR
- `members[].stages.code.age_minutes` > 60, OR
- any `providers[].state` is `error` or `not_configured`, OR
- `members[].languages.<lang>.status` is `degraded` or `failed` for the
  language the question is about (the `reason` field says why).

Suggest `make reindex` (incremental) or `make index-all` (full) and
stop building on the stale answer.

## Writer-lock awareness

Mutating indexer commands (`bootstrap`, `reindex`, `index-datastore`,
`index-history`, `index-embed`, `index-summarize`, `index-all`) take a
Postgres advisory lock per repository. Read-only commands and the MCP
server bypass it.

If the user asks you to run a mutating command and it exits with code
**75** plus a line like:

```
another writer holds the lock: pid=<n> host=<h> cmd="<c>" started=<RFC3339>
```

1. Tell the user *who* holds the lock — quote the line verbatim (pid,
   host, cmd, started_at). The TUI Jobs section also surfaces a
   running indexer job.
2. **Default: wait** for the holder to finish, then retry. Auto-recovery
   reaps the row if the holder crashes.
3. `lens unlock --force` is a **last resort**, only when
   auto-recovery has clearly failed (holder PID is dead, row pinned
   for hours). It kills the holder's DB session and rolls back any
   in-flight transactions.

Never call `unlock --force` yourself without explicit user
confirmation.

## Stale index handling

If a query returns nothing for an obviously-present symbol, or returns a
deleted file:

1. If the symbol may live in another repository, retry with `repo: "*"`.
2. Call `index_status`. It returns a human-readable summary plus a typed
   `structuredContent` payload with this shape:

   ```json
   {
     "workspace": "shop",
     "home": "billing",
     "members": [
       {"repo":"billing","state":"ready","indexed_commit":"<sha>","head":"<sha>",
        "dirty":false,"stale":false,
        "last_run":{"stage":"embed","status":"completed"},
        "stages":{"code":{"status":"completed","age_minutes":12.3,"completed_at":"<ts>","metrics":{...}}},
        "languages":{"go":{"files":120,"symbols":900,"edges":2100,"status":"ok"}}}
     ],
     "workspace_run": {"id":7,"command":"index-all","status":"completed", ...},
     "providers": [
       {"role":"embedder","provider":"ollama","state":"reachable"}
     ],
     "scope": {"requested":"home","members":["billing"],"counts":{},"truncated":false}
   }
   ```

3. If a member is `stale`, not `ready`, its `stages.code.age_minutes` is
   large (e.g. > 60), or any `providers[].state` is `error` /
   `not_configured`, tell the user the index looks stale/degraded and
   suggest `make reindex` (or `index-all` for a full rebuild). Do not
   silently fall back to grep and pretend the answer is authoritative.

## Structured fields

Every tool returns both human-readable text and a typed `structuredContent`
payload (MCP `CallToolResult.structuredContent`). Prefer the structured
payload — text is for humans, fields are for you.

| Tool | Payload type | Notable fields |
|------|--------------|----------------|
| `find_symbol` | `FindSymbolPayload` | `hits[].repo`, `hits[].scip_symbol`, `hits[].evidence{file_path,line_start,line_end}`, `hits[].language`, `scope` |
| `search_code` | `SearchCodePayload` | `hits[].repo`, `hits[].scip_symbol`, `degradation{degraded,reason,fallback}`, `hits[].evidence`, `hits[].language`, `scope` |
| `get_symbol_context` | `SymbolContextPayload` | `repo`, `target.scip_symbol`, `target.evidence`, `callers[]`, `callees[]`, `implementors[]`, `bases[]`, `derived[]` (each with `scip_symbol`, `provenance`, `confidence_class`), `data_access[]` (`direction`, `kind`, `database`, `name`, `line`, `confidence_class`, `provenance`, `via`, `hops`, `via_scip`, `calls`, `via_repo`, `through`, `candidate_databases`, `for_classes`; absent when none; at most 200, `data_access_count` is the full number when cut), `dispatch{through,through_scip,through_repo,implementations}` on dispatched `callers[]`/`callees[]`, `dispatch_over_cap[]`, `reindex_needed[]`, `trust.worst_class`; or `ambiguous`, `candidates[]`, `candidate_count` |
| `get_package_summary` | `PackageSummaryListPayload` | `packages[]` (each: `repo`, `generated_at`, `age_minutes`, `stale`, `exported_symbols[]`), home first; `scope` |
| `get_data_context` | `DataContextPayload` | `name`, `kind`, `database`, `not_found`, `ambiguous` + `candidates[]` (`kind`, `database`, `repo` for SQL tables), `columns[]` (SQL tables from migrations), `models[]` (`repo`, `model`, `file_path`, `line`, `name_source`), `repos[]` (`repo`, `readers`, `writers`, `references` (full counts), `lines[]`, `reference_lines[]`: `direction` ∈ `read\|write\|both\|reference`, `symbol`, `kind`, `scip_symbol`, `file_path`, `line`, `confidence_class`, `provenance` ∈ `data_access\|sql_scanner\|orm`, `via`, `via_scip`, `calls`, `via_repo`, `hops`, `through`, `candidate_databases`, `for_classes`), `unresolved[]` + `unresolved_count`, `unresolved_calls[]` (`repo`, `symbol`, `file_path`, `line`, `name`, `candidates`, `through`) + `unresolved_call_count`, `reindex_needed[]`, `model_tables_missing[]`, `truncated` (lines capped at 200), `trust.worst_class`, `scope` |
| `list_data_containers` | `DataListPayload` | `databases[]` (`kind`, `database`, `containers[]`: `name`, `repo` (SQL tables only), `readers`, `writers`, `references`, `repos[]`), `unresolved_count`, `unresolved_call_count`, `reindex_needed[]`, `model_tables_missing[]`, `scope` |
| `get_http_links` | `HTTPCallersPayload` (callers), `HTTPDependenciesPayload`, `HTTPDependentsPayload`, `HTTPMapPayload` | `mode`, `endpoint{identity,repo,methods,route,handler,scip_symbol}`, `callers{matched,model_linked,possible}[]`, `unresolved[]`, `unresolved_total`, `unresolved_capped`, `ambiguous`, `candidates[]`, `not_found`; `not_ruled_out[]`, `not_ruled_out_total`, `not_ruled_out_by_member`, `not_ruled_out_capped`, `not_fit[]` (empty unless `not_fit_repo` is given), `not_fit_total`, `not_fit_by_member`, `host_map_declared`, `members_without_path_state[]`, `members_without_value_sets[]`; callers carry `label`, `provenance`, `confidence_class`, `confidence`, `endpoint`, `evidence`, `rank`, `external_host`, `path_state`, `path_source`, `path_source_name`, `path_values`, `path_patterns`, `path_open_reason`, `measured`; `members_without_facts[]`, `link_run` |
| `get_change_history` | `ChangeHistoryPayload` | `repo`, `target_kind` ∈ `file\|symbol`, `evidence` (set when symbol), `records[]`; or `ambiguous`, `candidates[]`, `candidate_count` |
| `get_coupling` | `CouplingPayload` | `repo`, `coupled[].strength`, `min_strength` |
| `index_status` | `IndexStatusPayload` | `workspace`, `home?`, `members[]` (`repo`, `state` ∈ `ready\|missing\|not_indexed\|not_ready`, `indexed_commit`, `head`, `dirty`, `stale` (ready only), `last_run`, `stages`, `languages`, `data?` (when the workspace declares data: `accesses`, `extracted`, `inferred`, `ambiguous`, `references`, `unresolved`; stage `metrics.data` also has `outbound_calls`, `reexports`), `model_tables` (`tables`, `models_without_table`, `accesses`, `unattached` by reason; `null` = re-index, absent = not indexed)), `data_declarations_unmatched?` (declared entries no member matched, judged over every member whatever the scope; `[]` when all match, absent when it cannot be judged), `workspace_run?`, `providers[].state` ∈ `reachable\|configured\|not_configured\|error`, `scope`; `repo: "*"` or no home lists every member |
| `save_knowledge` | `SaveKnowledgePayload` | `knowledge_scope`, `repo`, `id`, `embedded`, `deduped`, `anchors_resolved`, `anchors_unresolved[]` |
| `search_knowledge` | `SearchKnowledgePayload` | `entries[].knowledge_scope` ∈ `repo\|workspace`, `entries[].repo` (repo entries), `entries[].matched_via` ∈ `vector\|anchor\|both`, `scope` |

The three single-repository tools (`get_symbol_context`, `get_change_history`,
`get_coupling`) given `repo: "*"` return the one
member that has the target, `not_found` with `scope`, or
`AmbiguousMemberPayload` (`ambiguous_repo`, `candidate_repos[]`, `hint`).
`get_data_context` and `list_data_containers` instead merge every member into
one answer, grouped by `repos[]`.

**`degradation.degraded == true`** means the result is best-effort — a backend
was unavailable (e.g. the embedder). Either ask the user before acting on it
or re-issue the call once the missing backend is up.

**`evidence` spans** (`file_path:line_start-line_end`) point at the bytes a
hit was derived from. Before quoting or editing based on a hit, open the
cited span to confirm — the index can be stale relative to the working tree.

**`providers[].state`** in `index_status` is one of four values:
- `reachable` — probe ran and the provider responded.
- `configured` — credentials/endpoint set but no probe was run (the
  probe is too expensive to run on every status call, e.g. Anthropic).
- `not_configured` — no provider wired OR credentials missing. The
  `error` field carries a short reason; `provider` may be empty (no
  provider) or carry the intended name (e.g. `openai` when the key
  is missing).
- `error` — probe ran and failed; the `error` field carries the message.

**`save_knowledge` response flags** are informational, not errors — never
retry a save based on them (you would create a near-duplicate when your
second body differs even slightly).

- `embedded: false` — sync embed step skipped (no embedder wired, or
  transient failure). Entry + chunk are persisted; the next `index-embed`
  pass picks it up. Lexical and anchor search work immediately; semantic
  search lags by one indexer pass.
- `deduped: true` — server detected a recent identical save
  (same `source`+`title`+`body`+`category` within 60s) and returned the
  original entry's id. The reported `embedded` field reflects the
  original entry's true state, not the retry call. New resolvable anchors
  in the second call are merged into the original entry's edges.
- `anchors_unresolved: ["symbol:Foo (reason)"]` — each entry is formatted
  as `"type:ref (reason)"`. Reasons:
  - `not found` — ref doesn't match anything in the index. Re-check the
    name via `find_symbol` / `get_symbol_context`; if truly absent, drop
    the anchor and don't retry with the same ref.
  - `ambiguous: N matches — use SCIP id` — the short name is shared by
    multiple symbols. Look up the SCIP id (e.g.
    `go . core/funding . Match` or
    `csharp services/billing/Billing.csproj Acme.Billing . InvoiceService#Charge(Invoice).`) in
    `find_symbol`'s `hits[].scip_symbol` and re-anchor.
