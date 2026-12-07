# ProjectLens Tasks

Date: 2026-12-01
Status: canonical project task list

This file owns the current task queue. Older dated priority notes and parked
backlogs should be folded here instead of creating another competing list.

## Priority Rules

- `P0`: correctness, data integrity, security, or agent-contract blocker.
- `P1`: active product priority.
- `P2`: important follow-up, not next.
- `P3`: parked idea or deliberate non-priority.

## Status Values

- `Active`: in design or implementation now.
- `Next`: ready to pick after active work.
- `Planned`: accepted direction, needs design/spec before coding.
- `Parked`: useful later, intentionally not near-term.
- `Done`: shipped and verified.

## Active Tasks

| Priority | Task | Status | Next Action | Done When |
|---|---|---|---|---|
| — | None. Spec 005 shipped; next is spec 006 (interface dispatch). | — | — | — |

## Next Tasks

| Priority | Task | Status | Next Action | Done When |
|---|---|---|---|---|
| — | None. Spec 006 (interface dispatch) is next. | — | — | — |

## Planned Tasks

| Priority | Task | Status | Next Action | Done When |
|---|---|---|---|---|
| `P1` | Interface and abstract-base dispatch, and inherited library helpers — spec 006 | Planned | Write the Spec Kit spec after 005. A call on an interface or abstract method reaches its single implementation in the workspace (several: unresolved); `self`/`this` in a subclass of a library class reaches the inherited helper. C# consumers that inject interfaces mostly link only after this. | A C# service calling an injected `IStore` method is listed as a consumer of the container its single implementation reaches. |
| `P2` | Receiver types from function return types (`db = get_db()`, `var s = Factory.Create()`) | Planned | Follow-on of spec 005, which types a receiver only from declarations and constructor values. Use a project function's declared return type (C# return type, Python return annotation), through the same lookup as declared types; an unannotated return stays untyped. | A call on a name assigned from a project function with a declared return type resolves to that type's method. |
| `P2` | Element types of collections and generics (`for u in users` with `users: list[User]`, `List<User>`) | Planned | Follow-on of spec 005, which treats a collection receiver as its outside collection type. Type a loop variable or an indexer result from the declared element type. | A call on a loop variable over a declared `list[User]` / `List<User>` resolves to `User`'s method. |
| `P2` | Receiver typing through attribute chains (`self.repo.session.query()`, `this._h.Bar.Baz()`) | Planned | Spec 005 types one level (`self.x`, `this.x`, a bare field). Longer chains stay untyped; in C# their empty qualifier still takes the enclosing-class step, a guess (`this._h.Bar.Baz()` can reach the enclosing class's own `Baz`). Type each link from field declarations, and stop guessing on an untyped chain. | A two-level chain over declared fields resolves to the last field type's method; an untyped C# chain gets no enclosing-class edge. |
| `P2` | Bindings spec 005 still does not collect | Planned | Cross-project object initializers, `for self.x in` / `with ... as self.x`, C# tuple deconstruction into fields, `setattr`, Python `global` rebinding (each errs toward a missed link), and a field assigned through another object (`obj.db = ...`), which leaves every same-named undeclared field untyped. Also where edges and links disagree: a typed module-level name imported into another file (`from app.state import store`) stays untyped in the resolver while the linker types it, and a field holding both a constructor value and a typed parameter is typed by the resolver but gets only the untyped way-5 row from the linker. | Each form types its field or name, or stays untyped with a test pinning why; resolver and linker agree on both cases. |
| `P2` | Import-bound names in base lists and library constructors still resolve project-wide | Planned | Found in spec 005 review. A base reference whose name an import or `using` binds falls to the project-wide step: a library `IRepo` base lands on an unrelated project `IRepo` (wrong `inherits` edge), and spec 005's outside-base rule then misses it. The linker still looks up constructor values project-wide (R7 kept spec 004's rows), so a library `Session()` with a same-named project class gets neither an edge nor a data link. Resolve both through the import, as declared types are. | A library base or constructor with a same-named project type resolves to the library: no project edge, an outbound row for the constructor. |
| `P2` | C# extension methods called on a typed receiver | Planned | In-project, spec 005 keeps today's by-name answer (counted `kept`) when every name candidate is an extension method, without checking the extension's `this` parameter type, so an extension on an unrelated type still wins. Across projects, a typed parameter or local whose method is a library extension (`store.SaveCopy()`) gets a declared row that matches nothing and counts as unresolved; the same call on a field still links through its way-5 fallback. Match the `this` parameter type through the declared-type lookup in both places. | `p.SaveTwice()` is `typed` to the extension whose `this` type is `p`'s type, an extension on another type gives no edge, and `store.SaveCopy()` on a typed parameter links to the library's extension method. |
| `P2` | Spec 005's outside-base rule also catches builtins | Planned | Found in spec 005 final review. A project `class Color(str, Enum)` makes every `s: str` receiver keep today's by-name answer (`s.upper()` keeps a wrong edge to a project `upper`); the same for `dict`, `list`, `Exception` and C# `Exception`/`List`. Leave builtin and predefined types out of the outside bases. | `s.upper()` on `s: str` gives no edge even when a project class subclasses `str`. |
| `P3` | C# same-file type lookup sees sibling namespace blocks | Planned | Found in spec 005 final review. In a file with `namespace A { class Session }` and `namespace B { using Lib; ... Session s ... }`, the declared-type lookup finds `A.Session` where the compiler binds `Lib.Session`, so the call is `typed` to the wrong class (main gave the same edge by name). Restrict the file step to the enclosing namespace and its parents. | The call in `B` resolves through `Lib` (outside, no edge). |
| `P3` | Declared fields of a type wholly outside the workspace keep the way-5 data-link fallback | Planned | Found in spec 005 final review. `self.session: requests.Session; self.session.get()` still lets the way-5 row link to any workspace helper named `get`, though the declaration proves the receiver is no workspace type. Dropping the fallback when the type is undefined in the workspace would also drop links for third-party interfaces implemented in a workspace library (FR-008's reason). Decide and record. | A decision row here, with a test pinning the chosen behaviour. |
| `P2` | Residue census: size a model-assisted resolution stage | Planned | Run the spec 005 `syntax resolution` counts (`typed`, `typed_outside`, `kept`, `by_name`, `no_edge`) on a real workspace, per language and project, and sample the `by_name` and `no_edge` calls by cause. Input to whether a model-assisted stage (a model choosing among statically listed candidates, under its own provenance) is worth a spec. | A census table with counts and sampled causes is recorded, and the decision is a row here. |
| `P2` | Data-access chains through a second library (consumer → library A helper → library B helper) | Planned | Follow-on of spec 004, which crosses one project boundary only. | A consumer reaching a container through two libraries is listed, `inferred`, within the hop budget. |
| `P1` | SQL and ORM data access from C#/Python onto the same data nodes | Planned | Write the Spec Kit spec. Raised from P2 because relational stores are the common case: recognise SQL strings and ORM entity mappings in C#/Python and attach `reads_table`/`writes_table` edges to the existing `datastore_tables` nodes, with trust labels, as spec 003 did for document containers. | `get_data_context` on a migration table lists C#/Python readers and writers beside the Go SQL scanner's. |
| `P1` | Evaluate a local open-weight model for cross-service HTTP dependency discovery | Planned | On one real workspace, use Ollama at query time to propose caller → endpoint links from source retrieved with the existing index: client calls and wrappers, service configuration, and route registrations. Cite the file and lines supporting each link, leave ambiguous or unsupported cases unresolved, and keep suggestions out of the stored graph. Keep compiler- and parser-backed resolution for explicit relationships. | Against a simple HTTP method-and-route matcher, report correct, missed, and false links and query latency on the same hand-verified cases, including lookalike routes and missing config. Use the results to decide whether model-assisted discovery belongs in the HTTP resolver spec. |
| `P1` | Cross-service dependency edges (HTTP/REST first; then gRPC/`.proto`, queues, generated clients) | Planned | Use the HTTP evaluation above to inform the Spec Kit spec. It builds on 001 (C#/Python symbols) and 002 (workspaces: the services are members of one workspace, so an edge can link a caller in one member schema to an endpoint in another); it may split by transport. Any persisted model-suggested links need distinct provenance and supporting source evidence. | Agents can see which service calls which endpoint, RPC, or queue across the members of a workspace, in C#, Python, and Go, with trust labels. |
| `P2` | TypeScript/JavaScript indexing | Planned | Add a tree-sitter extractor and resolver rules for TS/JS following spec 001 (symbols, calls, data-access facts), keeping cgo inside `lens`. | TS/JS symbols and calls index with `syntax` provenance and trust labels, and work in every MCP tool. |
| `P2` | Argument-sensitive data access | Planned | A helper that touches a container only under a flag argument still links every caller, because linked lines are flow-insensitive ("may access"). Link only the callers whose argument can reach the access. | A caller passing the flag value that skips the access is not listed. |
| `P2` | Python wildcard imports in consumers | Planned | `from m import *` in a consumer does not bind bare names for outbound calls. | A bare call to a name a wildcard import binds links to the library helper. |
| `P3` | C# resolver gaps: `global using`, keyword arguments, registration code | Planned | The in-project C# resolver ignores `global using`; a `container_arg` declared by position misses keyword-argument calls; C# composition code that only builds objects holding lambdas is counted as a data access at registration. | `global using` names resolve; keyword-argument calls read their container; registration code is not listed as a reader. |
| `P2` | Python project roots inside a monorepo | Planned | Today a Python root is the nearest `pyproject.toml`/`setup.py`/`setup.cfg`; packages under source roots without a marker get wrong module paths, so imports and catalogs do not resolve. Let the config declare source roots. | Module paths, imports and catalog classes resolve for packages under declared source roots. |
| `P2` | Go import edges are not stored (their endpoint is a package, not a symbol) | Planned | Since exact Go edge matching, the indexer skips every `imports` edge (logged as `imports_skipped`). Resolve them to packages, or keep them out on purpose; confirm with a test on ProjectLens itself. | Go `imports` edges either resolve correctly or are deliberately not produced, with docs matching. |
| `P2` | Re-anchor knowledge edges to new symbol ids by `scip_symbol` after reindex (anchors dangle when a file changes) | Planned | Design how a reindex re-points `knowledge_about` edges whose symbol row was replaced; orphan-edge cleanup currently keeps them dangling on purpose. | A knowledge entry anchored to a symbol still resolves after its file is edited and reindexed. |
| `P2` | Surface workspace-scoped knowledge in `get_symbol_context` (and `get_package_summary`) text | Planned | Look up `knowledge_member_anchors` for the resolved symbol/package in the catalog next to the member's own related-knowledge block (research R11). | A workspace entry anchored to a member symbol appears in that symbol's context without a `search_knowledge` call. |
| `P2` | Decide whether a failed history or datastore stage fails a member in a workspace-wide `index-all` | Planned | Today those stages log a warning and the member counts as `succeeded`; pick fail, warn, or a `partial` outcome, with a test. | The member outcome in `workspace_runs` and the CLI summary match the decision, and `docs/operations.md` says it. |
| `P2` | Record a failed `index_runs` row when a member fails before its code run starts (lock busy, schema missing, config error) | Planned | Write the row from the workspace runner's failure path, or document why the `workspace_runs` entry is enough. | `index_status` and `lens status` show that member's last run as failed, with the reason. |
| `P2` | Validate the registry per workspace, so one broken workspace does not stop the others | Planned | Today `LoadRegistry` runs discovery and config loading for every workspace; a missing root or broken member `config_path` fails every `lens` command and all of `lens-mcp`. Validate per workspace and mount `NotReadyHandler` for the broken one. | A broken workspace returns a not-ready error with its reason while the other workspaces serve and index normally. |
| `P2` | Duplicate Go SCIP ids (several `func init`, stringer `_`) resolve as one symbol | Planned | Add an `[n]` disambiguator in `goScip` like C#/Python have, so each definition gets its own id (follow-up of the [exact-resolution design](2026-11-30-exact-symbol-resolution-design.md); today `ambiguousText` can only say to narrow with `file_path`). | Two `func init` in one package have distinct `scip_symbol`s and `get_symbol_context` resolves each by id. |
| `P2` | Bound the symbol resolver queries and index case-insensitive name lookup | Planned | Add `LIMIT` plus `COUNT(*) OVER ()` for `candidate_count` in `ResolveSymbol`, and an index on `LOWER(name)` (new migration). | A very common name stays fast, and `candidate_count` is still the true total. |
| `P3` | `lens workspace init` outside the checkout writes `./configs/workspaces.yaml` in the current directory | Planned | Append to the registry `FindRegistry` would find (env, then baked checkout) when no `--registry` is given, or refuse inside a member repo. | `lens workspace init` never creates a registry inside a target repository by accident. |
| `P3` | Credit calls made inside Go closures to the enclosing function (`ssa.Function.Parent`) | Planned | Today a call made inside a closure (`Run$1`) stores no edge, because the closure has no symbol row. Walk `Parent()` to the declared function, with a test. | A call made inside a closure is stored as a `calls` edge from the function that declares the closure. |
| `P3` | In-TUI workspace and member picker | Parked | Today `lens-tui` picks one member at start-up from `WORKSPACE`/`REPO` or the current directory (research R21). | The TUI can switch workspace and member without a restart. |
| `P3` | Narrow staleness to changes in indexed files | Parked | Today any uncommitted change marks a member stale (research R13); limit `dirty` to files the classifier would index. | Editing an unindexed file (docs, configs) no longer marks a member stale. |
| `P3` | Reload workspace membership in `lens-mcp` without a restart | Parked | Today endpoints are mounted at start-up from the catalog (FR-021); watch the catalog or add a reload signal. | A member added by `lens workspace sync` is served without restarting `lens-mcp`. |
| `P3` | Accept multi-segment `pkg.Recv.Name` qualified names in `ResolveSymbol` | Planned | Extend the qualified split beyond one `Q.N` pair. | `storage.KnowledgeListFilters.Validate` resolves to that one method. |
| `P3` | Move `search_code`'s dependency-trace route and `lens inspect-symbol` onto `ResolveSymbol` | Planned | `internal/retrieval/router.go` ("who calls X") takes `lexResults[0]` and `cmd/lens/main.go` `inspect-symbol` picks a top hit; both should report ambiguity instead. | Neither picks among several same-named symbols silently. |
| `P3` | Data containers in `lens export graph` and as knowledge anchors | Planned | Both read only `origin = 'migration'` rows of `datastore_tables` today (spec 003 research R4). Export code nodes with kind, database and mapped catalog value, and accept a container as a knowledge anchor. | A container appears in the graph export with its access edges, and `save_knowledge` can anchor to one. |
| `P3` | Blob containers as data nodes | Planned | Model object-storage containers (and path prefixes inside them) as data nodes with their own store kind defaults. | `get_data_context` answers for a blob container like a document container. |
| `P3` | API contracts from design documents linked to code | Planned | Ingest endpoint contracts from design documents and link them to the implementing and calling code as typed document edges (never a flat text store). | An agent asking about an endpoint gets its documented contract and the code that implements it. |
| `P3` | Honour `.gitignore` in the census | Planned | The census skips hidden directories and configured excludes only, so ignored build output or local copies can be indexed. | Files git ignores are not indexed (or this is configurable), with a test. |
| `P3` | `list_data_containers` does no schema-suffix matching of migration tables | Planned | `get_data_context` matches a bare table name to a schema-qualified one; `list_data_containers` counts per stored name, so its counts for schema-qualified tables can differ from `get_data_context`'s. | Both tools give the same counts for every table. |
| `P3` | A data-step failure on the no-op code path records no failed run | Planned | When nothing changed, `dataStep` errors return before any `index_runs` row is written, so `index_status` keeps the previous run as latest. Record a failed code run there. | A data-step failure on an up-to-date member shows as a failed code run with its reason. |
| `P3` | Make `SymbolContextPayload.Target` a pointer, and add SCIP ids to the callers/callees text | Planned | Ambiguous and not-found payloads then omit `target`; the text lines list `scip_symbol` so a name can be pinned from them. | Ambiguous and not-found JSON has no `target` key; callers/callees text shows ids. |
| `P3` | `symbol_history` is never populated, so `get_change_history` for a symbol without a repository path returns no records | Planned | No indexer stage writes `symbol_history` (`internal/mcpserver/handlers.go` notes the fallback). Populate it in the history stage, or drop the table and the fallback path. | `get_change_history` on a symbol returns its records, or the table and fallback no longer exist. |
| `P3` | TUI pipeline summarize card hints "missing summaries → press S" from packages considered, not missing summaries | Planned | The hint keys off `metrics.packages`; have the summarize stage record a missing-count metric and key the hint off it. | The hint shows only when summaries are actually missing. |
| `P3` | Run embeddings and summarization on a remote GPU Ollama host | Planned | Document the setup in `docs/operations.md`: native Ollama on the GPU host (WSL2/Docker add a network layer for no gain; vLLM would need a new provider), `OLLAMA_HOST=0.0.0.0:11434`, and access over an encrypted private network such as Tailscale with port 11434 open only there (Ollama has no auth and serves plain HTTP). With 32 GB VRAM, use `qwen3-coder:30b` for summaries. Consequences: keep the same embedding model (another model or dimension means a `halfvec(1024)` change and a full re-embed); existing summaries keep the old model's text until re-summarized; indexing fails at the embed step if the host sleeps (unset the env var to fall back to local); source code leaves the machine, so the egress boundary in `docs/2026-05-21-privacy-egress-and-redaction-lessons.md` becomes the private network. | `lens index` with the env var pointed at the GPU host embeds and summarizes there (GPU load visible), and `docs/operations.md` describes the setup and its risks. |

## Recently Done

| Priority | Task | Status | Evidence |
|---|---|---|---|
| `P1` | Receiver types from declarations: a call on a typed parameter, local, module-level name, field or property, or a constructor-built local, resolves to that type's method; a call on a library type gets no project edge; declared types feed spec 004's data links (spec 005) | Done | [`specs/005-receiver-types/`](../specs/005-receiver-types/); migration 014 (`symbols.abstract`, `outbound_calls.declared`), extractors in `internal/syntax/{csharp,python}`, binder and typed step in `internal/syntax/resolve/bindings.go`, `stats.go` (`syntax resolution` log line), declared rows in `outbound.go`, join rules in `internal/datalink/link.go`; `TestReceiverTypesFixture` (`internal/syntax/resolve/testdata/receiver-types/`: 44 fixture lines all wrong on `main`, all right now; 7 library-type calls with a wrong project edge on `main`, none now), `TestFixtureDeclaredWaysIn` and new `testdata/data-workspace` consumers (`make smoke`); `BenchmarkExtractAndResolve3000Facts` 5.24 s vs 5.69 s on `main` (limit +10%), `TestDataLinksPerf` declared +5.1%, undeclared +1.3%; [internals](internals.md#typed-receivers), [operations](operations.md#data-containers) |
| `P1` | Consumers that reach a declared data container only through a helper defined in another repository of the workspace (spec 004; `get_data_context`, `list_data_containers` and `get_symbol_context` link them at query time) | Done | [`specs/004-cross-repo-data-consumers/`](../specs/004-cross-repo-data-consumers/); migration 013, `internal/datalink/`, `internal/mcpserver/datalinks.go`, `testdata/data-workspace/` (`shop-lib`, `records-lib` libraries, `orders-svc`, `billing-svc` consumers); `TestSmoke_DataContainers` cross-repository scenario in `internal/smoketest/data_smoke_test.go` (`make smoke`); `TestDataLinksPerf` (`go test -tags 'integration perf' -count=1 -timeout 30m -run TestDataLinksPerf -v ./internal/indexer/`) on 5 repositories x 500 functions: index time +3.9% declared, +2.5% undeclared (limit 10%), `get_data_context` ~11 ms, `list_data_containers` ~34 ms; [`operations.md`](operations.md#data-containers) |
| `P1` | TUI job runner lost the last output lines: it called `cmd.Wait()`, which closes the pipes, before the scanners finished reading (red `main` CI) | Done | `internal/tui/jobs/runner.go` reads both pipes to EOF before `Wait`; `TestRunner_KeepsLastLinesUnderOneCPU` (failed on every few runs under one CPU before the fix) |
| `P1` | Shared data containers: who reads and writes a declared data container or SQL table across a workspace (spec 003; `get_table_context` replaced by `get_data_context`) | Done | [`specs/003-shared-data-containers/`](../specs/003-shared-data-containers/); migration 011, `internal/config/data.go`, `internal/dataaccess/`, `internal/indexer/data.go`, `get_data_context`/`list_data_containers` in `internal/mcpserver/data.go`, `testdata/data-workspace/`, `make smoke` data scenario, [`operations.md`](operations.md#data-containers) |
| `P1` | `get_symbol_context` and `get_change_history` resolve a symbol exactly (`scip_symbol`, `Receiver.Name`) and answer `ambiguous` with candidates instead of taking the top lexical hit | Done | [design](2026-11-30-exact-symbol-resolution-design.md); `retrieval.ResolveSymbol` in `internal/retrieval/resolve.go`, `internal/mcpserver/handlers.go`; contract in [`operations.md`](operations.md#mcp) |
| `P0` | Go edges match their symbols by exact SCIP id; the first-same-name fallback (`matchSymbol`) is gone | Done | [design](history/superpowers/specs/2026-11-30-go-edge-exact-match-design.md); endpoint identity in `internal/graph`, `goScip` in `internal/indexer/indexer.go`; edge counts in [§5](history/2026-12-01-tasks-shipped.md#5-exact-go-edge-matching) |
| `P1` | Workspaces: index a group of repositories as one workspace and query across them (spec 002, breaking `v0.1.0-alpha`) | Done | [`specs/002-workspaces/`](../specs/002-workspaces/); `internal/workspace/`, `migrations/catalog/`, `internal/mcpserver/workspace.go` + `fanout.go`, `lens workspace init/sync/list/prune`, `/{ws}/{repo}/mcp` endpoints, `make smoke` three-repository scenario, `docs/operations.md#workspaces` |

## Parked / Non-Priorities

These are valuable, but not immediate:

- One-command local binary install.
- Snapshot distribution.
- Confluence ingestion. See `docs/2026-05-21-jira-confluence-ingestion-lessons.md` for future-spec guidance.
- Slack ingestion.
- PR / review-context ingestion: pull-request descriptions and review comments as
  history context, so agents can answer why a change was made (commit messages
  alone often do not say). Needs schema and privacy design.
- `P3` Index test code as labelled symbols, for all languages (Go, C#, Python).
  Today test files are skipped everywhere; spec 001 kept that on purpose.

Additional future-spec inputs:

- `docs/2026-05-21-document-retrieval-quality-lessons.md`
- `docs/2026-05-21-privacy-egress-and-redaction-lessons.md`

## Suggested Sequence

1. Now: receiver typing (spec 005), then interface dispatch (006) and SQL/ORM
   data access from C#/Python. Evaluate local model-assisted HTTP discovery
   before specifying cross-service dependency edges (REST first).
2. Revisit Confluence only if external document/context ingestion becomes
   a product priority again.

Shipped steps and older Done rows are in
[`history/2026-12-01-tasks-shipped.md`](history/2026-12-01-tasks-shipped.md).

## Planning Boundary

This file is a priority tracker, not a full implementation plan. Each `P1`
task should get its own design/spec or implementation plan before coding starts
when it touches schema, auth, API pagination, privacy, storage, retrieval, or
agent-facing contracts.
