# Symbol-taking tools resolve exactly or say "ambiguous"

## Problem

`get_symbol_context` and the symbol branch of `get_change_history` (`internal/mcpserver/handlers.go`)
run `retrieval.LexicalSearch` and take the top hit. Exact matches are case-insensitive and tie on
score, and ties sort by file path. On ProjectLens itself, `name: "Validate"` returns
`agentsetup.*Manifest.validate`. `file_path` only filters within the top 10 hits, so it cannot reach
`*KnowledgeListFilters.Validate` in `internal/storage/knowledge.go`, because `*KnowledgeEntry.Validate`
sorts first. The agent is never told that other matches exist. This is the read-side twin of the Go
`matchSymbol` bug fixed in PR #12.

`find_symbol` hits carry no SCIP id, so an agent has no exact handle to pass back.

## Decision (approach A, chosen 2026-11-30)

There is one resolver. It returns exactly one symbol, or nothing, or the list of candidates. It
never picks among several. Breaking the contract is fine before v1.

- **Exact handle.** Both tools take an optional `scip_symbol` argument. When it is set, it is the
  only lookup: a definition row whose `scip_symbol` equals it, or not found. Then `name` is
  optional; one of the two is required.
- **Name lookup order:**
  1. A dotted `Q.N` is a qualified name: `N`, with `Q` as the receiver (`*` ignored) or as the
     package (last path or namespace segment).
  2. Otherwise, definitions named exactly `N`, case-sensitive.
  3. If none matched in step 1 or 2, the same rule case-insensitively.
- **`file_path`** keeps only candidates declared in that repo-relative file. If none remain, the
  answer is not found.
- **One candidate** gives the normal answer. **Several** give `ambiguous: true` with `candidates`
  (each a `SymbolHit` with its `scip_symbol`, sorted by path then line, capped at 20, with
  `candidate_count` for the total) and no callers or history. The text tells the agent to call
  again with `scip_symbol`.
- **`SymbolHit` gains `scip_symbol`**, filled wherever the row is known: `find_symbol`,
  `search_code`, the context target, and callers, callees and the other graph lists. The
  context payload's separate top-level `scip_symbol` field is dropped, because the target carries
  it.
- **`get_change_history`** still tries `name` as a file path first, then resolves a symbol as above.
- **Workspace fan-out is unchanged.** An ambiguous answer counts as found, so several members
  that each match still produce the existing "ambiguous repo" answer.

## Acceptance

- On ProjectLens, `get_symbol_context name=Validate` returns `ambiguous` and lists the candidates,
  including both storage `Validate` methods. Lowercase `*Manifest.validate` is not listed: an
  exact-case match exists, so the case-insensitive stage is never reached. The
  `*KnowledgeListFilters.Validate()` SCIP id from that list resolves it, with
  `ListKnowledgeEntries` among its callers.
- `KnowledgeListFilters.Validate` (qualified) resolves to that one method without `scip_symbol`.
- A unique name (the smoke test's `NewWidget`) behaves as before.
- `docs/operations.md` and `agent/skills/use-projectlens/SKILL.md` describe `scip_symbol`, the
  ambiguous answer, and the find → resolve workflow.
- `make test`, the touched integration tests, and `make smoke` pass.

## Not changing

There is no schema or migration change. `find_symbol` and `search_code` ranking is unchanged:
they are search tools and are meant to return many hits. The cross-member fan-out rules are
unchanged.
