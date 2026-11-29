# Contract: MCP endpoints and tools (breaking, v0.1.0-alpha)

This is a deliberate break (FR-027, FR-028, constitution VIII). `internal/mcpserver/tools.go` and
`knowledge_tools.go` are authoritative. Every payload shape below is pinned by a key-set test in
`internal/mcpserver/types_test.go`.

## Endpoints

| URL | Home | Default scope |
|---|---|---|
| `http://localhost:<port>/<ws>/<repo>/mcp` | `<repo>` | the home member |
| `http://localhost:<port>/<ws>/mcp` | none | all members |

`/mcp` and `/<slug>/mcp` are gone. One endpoint is mounted per member listed in the catalog's
`repos` table (active or missing) when `lens-mcp` starts. A workspace whose catalog cannot be opened
mounts `NotReadyHandler`, which returns 503 with the hint `lens migrate --workspace <ws>`. The
server reports version `0.1.0-alpha`.

## The `repo` argument (every tool)

Optional string:

- omitted: the home member, or all members when the endpoint has no home;
- a member slug: that member only;
- `"*"`: every member.

| Error case | Result |
|---|---|
| slug is not in the catalog | tool error: `unknown repo "x"; members: a, b, c` |
| slug is in the catalog but not served (added after start-up) | tool error: `repo "x" was added after the server started; restart lens-mcp` |

## Shared shapes

```text
SymbolHit     += repo                      (always set)
ScopeReport    = {requested, members[], counts{repo:int}, skipped[{repo, reason}]?, truncated}
                 requested: "home" | "<slug>" | "*"
                 reason: "missing" | "not_indexed" | "not_ready" | "error: <msg>"
AmbiguousMemberPayload = {query, ambiguous_repo: true, candidates[], hint}
```

## Fan-out tools

These take `repo` and return `scope: ScopeReport`. Merge and cap rules are in research R8.

| Tool | Change |
|---|---|
| `find_symbol` | payload += `scope`; each hit carries `repo` |
| `search_code` | **renamed from `search_go_context`**. Payload type `SearchCodePayload` (was `SearchGoContextPayload`), += `scope`. `degradation` stays, and a degraded member's reason is prefixed with its slug. |
| `get_package_summary` | payload becomes `{package_name, language?, packages[PackageSummary], scope}`. `PackageSummary` is today's `PackageSummaryPayload` plus `repo`. Packages are ordered home first, then by slug. |
| `search_knowledge` | default scope is home + workspace-wide; a slug gives that member + workspace-wide; `"*"` gives everything. Each `KnowledgeHit` adds `knowledge_scope` (`repo` or `workspace`) and `repo` (omitted for workspace entries). Payload += `scope`. |
| `index_status` | payload becomes `{workspace, home?, members[MemberStatus], workspace_run?, providers, scope}`. `MemberStatus` is defined in data-model.md. `workspace_run` is `{id, command, status, started_at, completed_at?, members{slug:{outcome, reason?}}}`. The default scope (home) gives one member; `"*"` lists every member, including missing and not-indexed ones (FR-022). |

## Single-member tools

`get_symbol_context`, `get_change_history`, `get_coupling` and `get_table_context`:

- **Arguments:** `repo` is added; the other arguments are unchanged.
- **Payload:** `repo` is added. Results equal a home session on that member (FR-017).
- **No home and no `repo`, or `repo: "*"`:** the member function runs on every eligible member
  (research R9):
  - one member found the target: that member's payload;
  - none: `not_found: true` and `scope`;
  - several: `AmbiguousMemberPayload`.

## save_knowledge

| Argument | Change |
|---|---|
| `scope` | **new**: `repo` (default) or `workspace` |
| `repo` | the member that owns a repo-scoped entry (default home). Required when the endpoint has no home and `scope` is `repo`. `"*"` is rejected. |
| `anchors[].repo` | **new**, optional: the member the anchor resolves in (default: the entry's repo or home) |

**Rules (FR-024):**

- A repo-scoped entry whose anchors name a different member is rejected with: "anchors span repos
  a, b: save with scope workspace".
- Workspace entries go to the catalog. Their anchors are stored in `knowledge_member_anchors`.

**Payload:** adds `knowledge_scope` and `repo` (omitted for workspace entries).

## Unchanged

Tool annotations, the `language` and `kind` enums, evidence spans, trust fields, `degradation`,
and the dedup behavior of `save_knowledge`.
