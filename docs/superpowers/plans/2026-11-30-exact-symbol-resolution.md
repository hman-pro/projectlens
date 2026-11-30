# Exact Symbol Resolution Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `get_symbol_context` and `get_change_history` resolve a symbol exactly (by `scip_symbol`, qualified name, or exact name), or answer `ambiguous` with the candidates. They never silently pick one.

**Architecture:** `internal/retrieval` gains `ResolveSymbol`, which returns every candidate for a reference. `SearchResult` and `SymbolHit` gain `ScipSymbol`. The two MCP handlers in `internal/mcpserver` call the resolver and answer found, not found, or ambiguous. The tool definitions, `docs/operations.md` and the use-projectlens skill change with them.

**Tech Stack:** Go 1.26, pgx, mcp-go, Postgres integration tests (`//go:build integration`), smoke tests (`//go:build smoke`).

**Spec:** `docs/superpowers/specs/2026-11-30-exact-symbol-resolution-design.md`

## Global Constraints

- Branch `fix/exact-symbol-resolution`. Commit messages are one concise line, with no body and no attribution trailer.
- No schema or migration change.
- Contracts may break (pre-v1). A break updates `docs/operations.md` and `agent/skills/use-projectlens/SKILL.md` in the same PR.
- `find_symbol` and `search_code` ranking is unchanged. Only their hits gain `scip_symbol`.
- `lens-mcp` and `lens-tui` stay `CGO_ENABLED=0`, so add no cgo import to `internal/retrieval` or `internal/mcpserver`.
- Errors are wrapped as `fmt.Errorf("context: %w", err)`. Storage SQL stays parameterized.

## Review Focus

1. **Several Go methods share a name in one package** (`*KnowledgeEntry.Validate`, `*KnowledgeListFilters.Validate`): bare `Validate` with `file_path` set to that file is still ambiguous, and the qualified name or `scip_symbol` resolves it. Covered in Tasks 1 and 2.
2. **A name differs only in case from another** (`Validate` vs `validate`): exact case wins when it exists. Covered in Task 1.
3. **A name exists in more than one member**: the workspace "ambiguous repo" answer is unchanged. Covered by the existing workspace smoke test, which must still pass.
4. **A C# or Python symbol** resolves the same way (its SCIP id carries the project key). Covered in Task 1's fixture if the existing helpers make it cheap. Otherwise the existing multi-language integration test must still pass.
5. **An unknown `scip_symbol`** gives not found, not an error. Covered in Task 2.

---

### Task 1: Retrieval resolver and SCIP ids on results

**Files:**
- Modify: `internal/retrieval/lexical.go` (`SearchResult`, `lexicalSelect`, row scan), `internal/retrieval/graph.go`, `internal/retrieval/semantic.go`: select and fill `scip_symbol` wherever the row is a symbol.
- Create: `internal/retrieval/resolve.go`
- Test: `internal/retrieval/resolve_integration_test.go` (follow the package's existing integration-test DB helpers)

**Interfaces:**
- Produces: `SearchResult.ScipSymbol string` with JSON tag `scip_symbol,omitempty`.
- Produces: `type SymbolRef struct{ Name, FilePath, Scip string }` and `func ResolveSymbol(ctx context.Context, db *storage.DB, ref SymbolRef) ([]SearchResult, error)`.
  - It returns every candidate, sorted by file path then line start, with no cap.
  - It covers definition rows only (`roles <> 0`).
  - It errors when both `Name` and `Scip` are empty.

- [ ] **Step 1: Write the failing integration test** `TestResolveSymbol`. Seed a member schema with Go definitions:
  - `storage.*KnowledgeEntry.Validate()` and `storage.*KnowledgeListFilters.Validate()` in `internal/storage/knowledge.go`;
  - `agentsetup.*Manifest.validate()` in `internal/agentsetup/manifest.go`;
  - a unique `NewWidget`.

  Assert by returned SCIP ids:
  - `{Name:"Validate"}` → the two storage methods (case-sensitive; not `validate`).
  - `{Name:"validate"}` → `*Manifest.validate()` only.
  - `{Name:"VALIDATE"}` → all three (case-insensitive fallback, since nothing matches exactly).
  - `{Name:"Validate", FilePath:"internal/storage/knowledge.go"}` → both storage methods.
  - `{Name:"KnowledgeListFilters.Validate"}` → that one method.
  - `{Name:"storage.Validate"}` → both storage methods (package qualifier).
  - `{Scip:"go . internal/storage . *KnowledgeListFilters.Validate()"}` → that one.
  - `{Scip:"go . nope . X"}` → empty, no error.
  - `{Name:"Validate", FilePath:"nope.go"}` → empty.
  - `{}` → error.

  Also assert that `LexicalSearch(ctx, db, "NewWidget", "", 5)[0].ScipSymbol` is non-empty.

- [ ] **Step 2: Run** `go test -tags integration ./internal/retrieval -run TestResolveSymbol -count=1` and expect FAIL (undefined).

- [ ] **Step 3: Implement.**
  - Add `s.scip_symbol` to `lexicalSelect` and to the symbol selects in `graph.go` and `semantic.go`, and scan it, NULL → `""`.
  - Write `ResolveSymbol` in this order: `Scip` exact; else a qualified name, using `splitQualified` and the receiver/package rule of `lexicalQualifiedMatch` (try case-sensitive first, then case-insensitive); else exact-case name; else case-insensitive name.
  - Apply the `FilePath` filter to the stage's results, and stop at the first stage that returns rows. A stage whose rows the file filter then empties does not fall through to the next stage.

- [ ] **Step 4: Run** `go test ./internal/retrieval` and the integration test above, and expect PASS.

- [ ] **Step 5: Commit** `feat(retrieval): resolve a symbol reference to all exact candidates`

---

### Task 2: MCP tools answer found, not found, or ambiguous

**Files:**
- Modify: `internal/mcpserver/tools.go` (`get_symbol_context`, `get_change_history`), `internal/mcpserver/workspace.go` (the two handlers' argument parsing), `internal/mcpserver/handlers.go` (`symbolContext`, `changeHistory`), `internal/mcpserver/types.go` (`SymbolHit`, `toSymbolHit`, `SymbolContextPayload`, `ChangeHistoryPayload`)
- Test: `internal/mcpserver/handlers_integration_test.go` (or the file the existing get_symbol_context integration tests live in), `internal/smoketest/smoke_test.go`

**Interfaces:**
- Consumes: `retrieval.ResolveSymbol`, `retrieval.SymbolRef`, and `SearchResult.ScipSymbol` from Task 1.
- Produces:
  - `SymbolHit.ScipSymbol string` (`json:"scip_symbol,omitempty"`), set in `toSymbolHit`.
  - `SymbolContextPayload` loses its top-level `ScipSymbol` and gains `Ambiguous bool` (`json:"ambiguous,omitempty"`), `Candidates []SymbolHit` (`json:"candidates,omitempty"`) and `CandidateCount int` (`json:"candidate_count,omitempty"`).
  - `ChangeHistoryPayload` gains the same three fields.
  - Both tools take `scip_symbol` (string, optional). `name` is no longer `mcp.Required()`. The handler errors with "missing required argument 'name' or 'scip_symbol'" when both are empty.

- [ ] **Step 1: Write the failing integration tests.**
  - `TestGetSymbolContext_Ambiguous`: on a fixture with two same-named methods, `name` alone returns `Ambiguous` true. `CandidateCount` is 2, each candidate has a non-empty `ScipSymbol`, and `Callers` is empty. The text contains `scip_symbol`.
  - `TestGetSymbolContext_ByScip`: passing one candidate's `ScipSymbol` returns that target, with its real callers.
  - `TestGetSymbolContext_UnknownScip`: returns `NotFound`.
  - `TestGetChangeHistory_Ambiguous`: the same name returns `Ambiguous` with candidates. A file path still returns `TargetKind == "file"`.
  - Cap: more than 20 candidates returns 20 in `Candidates` and the true total in `CandidateCount`. Assert this only if the fixture makes it cheap; otherwise unit-test the cap helper.

- [ ] **Step 2: Run** the new tests (`go test -tags integration ./internal/mcpserver -run 'Ambiguous|ByScip|UnknownScip' -count=1`) and expect FAIL.

- [ ] **Step 3: Implement.**
  - Both member methods call `ResolveSymbol`: 0 → not found; 1 → current behavior on that target; more → ambiguous.
  - Candidates are capped at 20 (`const maxSymbolCandidates = 20`).
  - The ambiguous text lists `scip_symbol  kind  file:line` per candidate, then "call again with scip_symbol".
  - Remove the `GetSymbolByName` loop in `symbolContext`, since the target carries `scip_symbol`.
  - `changeHistory` keeps its file-path-first branch.
  - Tool descriptions:
    - `scip_symbol`: "Exact symbol id (from find_symbol or a candidates list); overrides name".
    - `name`: "Symbol name, or Receiver.Name / package.Name; ambiguous names return candidates".

- [ ] **Step 4: Update the smoke test.** Keep the `NewWidget` assertion. Add an assertion that its `Target.ScipSymbol` is non-empty, and that `find_symbol` hits carry `scip_symbol`. Fix any existing smoke or integration assertion that read the removed top-level `SymbolContextPayload.ScipSymbol`.

- [ ] **Step 5: Run** `make test`, `go test -tags integration ./internal/mcpserver ./internal/retrieval -count=1` and `make smoke`. Expect PASS, including the workspace smoke test's cross-member and `reflect.DeepEqual` checks.

- [ ] **Step 6: Commit** `feat(mcp): resolve symbols exactly and answer ambiguous with candidates`

---

### Task 3: Docs, skill, gate, live check

**Files:**
- Modify: `docs/operations.md` (MCP tools section: arguments and payload of the two tools, `scip_symbol` on hits, and a changes-table row following the existing "Behavior correction" precedent)
- Modify: `agent/skills/use-projectlens/SKILL.md` (workflow: `find_symbol`, then pass `scip_symbol` to `get_symbol_context` / `get_change_history`; on `ambiguous`, pick a candidate's `scip_symbol` and call again, never guess)
- Modify: `docs/tasks.md` (add a done entry linking the design)

- [ ] **Step 1: Update the three docs**, matching each file's existing style. `operations.md` owns the contract. The skill says only what an agent must do. `tasks.md` links rather than repeats.

- [ ] **Step 2: Run the gate.** All must pass:
  - `gofmt -l .` prints nothing;
  - `make build test vet`;
  - `go vet -tags integration ./... && go vet -tags smoke ./...`;
  - `CGO_ENABLED=0 go build ./cmd/lens-mcp ./cmd/lens-tui`;
  - `make smoke`.

- [ ] **Step 3: Live check on ProjectLens.** The workspace `projectlens` is already indexed. Its registry is `configs/workspaces.yaml` (gitignored), and Ollama runs locally with the embedding model.
  1. Start `./bin/lens-mcp` and call `get_symbol_context` on `/projectlens/projectlens/mcp` with `name=Validate`. Expect `ambiguous` with candidates.
  2. Call again with the `*KnowledgeListFilters.Validate()` candidate's `scip_symbol`. Expect `ListKnowledgeEntries` among its callers.
  3. Call `name=KnowledgeListFilters.Validate`. Expect the same target.

  Record the three outputs, briefly, in the report, then stop `lens-mcp`. No reindex is needed: no new data is stored.

- [ ] **Step 4: Commit** `docs: document exact symbol resolution and the ambiguous answer`
