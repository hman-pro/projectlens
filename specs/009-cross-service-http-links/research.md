# Research: Cross-Service HTTP Links

Each item: Decision, Rationale, Alternatives considered. "Ruling" marks a call made under the
maintainer's standing rule (reported in the PR).

## R1. Where facts are extracted: indexer step 9c over the member alone

**Decision**: a new step in `indexer.Run`, after the Go graph and the C#/Python resolver (step 9)
and the data step (9b): `httpFactsStep`. It calls `httpeval.LoadCorpus` with one
`MemberSource{Slug: "", Root: repoPath, DB: idx.db}` (the same reader `lens eval-http` uses:
indexed non-test, non-generated Go/C#/Python files from the working tree, checksum-checked;
config from `git ls-files`-tracked files only), then `httpeval.ExtractFacts` (R2), then
`storage.ReplaceHTTPFacts` in one transaction. The whole member is re-extracted every code run:
path constants, router prefixes and wrappers are member-wide, so per-file increments would be
wrong; the scan is lexical and cheap. The no-op path ("nothing to do") also runs it when
`http_facts_meta` is missing or its `extractor_version` differs from the binary's, so a plain
`reindex` fills a member indexed before this feature.

A facts-step failure is logged, recorded as a failed `http_facts` stage run, and does not fail the
code run; the member keeps its previous facts and their commit (FR-015).

**Rationale**: wrappers need the member's stored call edges (`CallSitesInto`), which exist only
after step 9; reusing `LoadCorpus` keeps evaluation and production on one reader (FR-027).

**Alternatives**: extract in the link step from checkouts (rejected in the brainstorm: silent
drift); extract per file during parsing (wrong for member-wide constants and prefixes).

## R2. What is stored per call: a prepared, member-local resolution

**Decision**: `httpeval.Caller` gains an exported `Res Resolution` computed once in extraction
against the caller member's own config values:

- `Full` — the joined URL before normalisation (config base, constants substituted, `{}` holes),
  empty when it does not resolve with the host check off;
- `Host` — the lower-cased absolute host in `Full`, if any;
- `Segments` — the literal segments `callerSegments` scores with;
- `Tail` — `pathTail`'s result (empty when none).

`resolvePath(c, cfg, hosts)` becomes "use `c.Res` when prepared, else compute": the host check
(`hosts` = every member's config hosts) applies at decision time on `Res.Host`, so the workspace
part stays out of member facts. `Shortlist`, `Rules`, `Assemble` and `PromptMaterial` read `Res`.
An equivalence test runs every caller of `testdata/http-workspace` and the unit-test corpora
through both paths and requires identical shortlists, rules answers and prompt material.

**Rationale**: the unexported state a caller is resolved with (path constants, scopes, locals)
is member-wide and not storable as is; everything downstream needs only its results, and those
depend only on the member's own config (Rules' `q.Config` is always the caller member's).

**Alternatives**: serialise `pathConsts`/scopes (large, couples storage to internals); store file
texts and re-extract in the link step (the drift the brainstorm rejected, and heavy).

## R3. Identities (FR-004, FR-012)

**Decision**:

- **Endpoint identity**: `<member>|<normalised route>|<handler text>`, with the route normalised
  by `httpeval.Normalize` (case-folded for C#). Methods are an attribute (a sorted list; empty =
  any), so a route registered under two methods with one handler is one endpoint that matches each
  (spec Edge Cases). Extracted endpoints with the same identity fold into one (methods unioned,
  first file/line kept; the fold count is a facts metric). Internally the per-method `Endpoint`
  records stay as extracted, so `Shortlist` and `Rules` are unchanged; a candidate list is
  deduplicated by identity, keeping the best rank. Line and file are display fields.
- **Handler symbol**: resolved in the facts step: the innermost symbol whose span holds the route
  line when the route is an attribute/decorator on the handler (C#, Python decorators, FastAPI),
  else the unique same-member symbol whose name is the handler text's last segment; else empty
  (the endpoint is still reachable by route). Stored as the symbol's `scip_symbol`.
- **Caller symbol**: the `scip_symbol` of the caller's enclosing symbol (`SymbolSpan` gains
  `Scip`); empty for top-level code, which is named `<top-level>` with its file.

**Rationale**: survives line moves and full re-indexes (new row ids), as the spec requires.

## R4. Comments are not extracted (FR-003)

**Decision**: `ExtractCalls` (and `ExtractEndpoints`, for consistency) scan comment-blanked text
(`blankCComments` for Go/C#, `blankPyComments` for Python, already in `consts.go`), keeping
offsets and line numbers. The bench and fixture expectations are re-run; any change is recorded
in `bench/eval-http-oss/RESULTS.md`.

## R5. Outcome rules in the link step (FR-005–FR-008)

**Decision**, per call, in this order:

1. **external** — `Res.Host` non-empty and not among the workspace hosts (every member's config
   values, `configHosts`). Provenance `http_rule`, class `inferred`, `external_host` set.
2. **matched** — `Rules.Decide` (with the workspace hosts) picks one candidate. Provenance
   `http_rule`, class `inferred`, confidence 1.0.
3. **model** — model step enabled and available: `Autotrust.Decide`. A candidate choice with score
   (its probability) ≥ the cutoff for (model, digest) → **model_linked** (`http_model`,
   `inferred`); below, or no cutoff recorded → **possible** (`http_model`, `ambiguous`); `none`
   → **unresolved** with `model_note = 'none'` and the score; an error → **unresolved** with the
   printable reason (`httpeval.ErrorReason`) counted under errors.
4. Otherwise **unresolved** (`model_note` empty, or `model_unavailable` / `model_off`).

Every non-external call keeps its full candidate list in `http_link_candidates` (rank order), so
"who calls this endpoint" can list unresolved callers by rank (FR-019) and SC-003 can be checked.

## R6. Decision cache (FR-011, SC-004)

**Decision**: `http_link_decisions` in the catalog, keyed by
`sha256(cache_version, prompt version, model, digest, caller material, candidates in rank order)`,
each candidate its identity plus its sorted methods (the prompt shows the method), the prompt
version being `httpeval.DeciderPromptVersion` (bumped when the decider prompt changes),
where *caller material* is `PromptMaterial`'s caller, wrapper and config sections (everything
before the candidate list) and `cache_version` combines `httpeval.ExtractorVersion` and
`httpeval.RedactorVersion` (constants bumped when either changes). The value is the chosen
endpoint identity or `none`, the score, and the sent material. Rows not used by the latest
successful link run are deleted at its end. Errors are never cached.

**Rationale**: candidate identities, not `member:file:line`, so an endpoint moving lines in
another member does not invalidate a decision (SC-004); the caller's own material includes its
lines, so a change in that member re-asks only what moved.

## R7. Cutoff (FR-009, SC-002)

**Decision**: a compiled table in `internal/httplink/cutoff.go`: `{model, digest, cutoff (or none),
n, measured_on}`. Method, run during implementation after the extraction changes (R4) land:

1. Run `lens eval-http --deciders autotrust --autotrust-model nimble:9b --json` (real shortlist)
   on the dev half of the maintainer's private labelled set and on the public bench.
2. For each distinct score s, precision of choices with score ≥ s (correct = expected endpoint).
3. Cutoff = the lowest s with dev precision ≥ 0.90 (point estimate) and at least 20 choices at or
   above it (**Ruling**: n ≥ 20, so a cutoff never rests on a handful of cases).
4. Confirm on the held-out half: precision ≥ 0.90 at that cutoff, else **no cutoff** (**Ruling**:
   a dev-only pass is not "measured precision"). Report all three sets (point, Wilson 95%
   interval, n) per label.
5. Record the digest from `/api/tags` of the host the run used.

Publicly recorded: the cutoff, n, the method and the public-set numbers. Private-set results stay
with the maintainer (the PR is public), as aggregate numbers with no repository names
(projectlens-stays-generic).

**Expected outcome**: today's data puts 0.9-score precision at ~0.78–0.83, so "no cutoff" (an
empty model-linked label) is the likely result; the code path for a cutoff is still tested with
a fake table entry.

## R8. Atomic replace and one link step at a time (FR-014)

**Decision**: the link step takes `pg_advisory_lock(hashtext(<catalog schema> || ':http_links'))`
on a dedicated catalog connection (a second step waits), computes everything in memory (model
calls happen before any write), then in one transaction deletes and re-inserts
`http_link_endpoints`, `http_link_calls` and `http_link_candidates`, upserts used decisions, and
inserts the `http_link_runs` row. MVCC gives readers the old or new set, never a mix. Runs older
than the latest 20 are deleted.

## R9. When the step runs (FR-013)

**Decision**: `cmd/lens/links.go` wraps the RunE of `bootstrap`, `reindex` and `index-all` only:
after the index body returns (success or member failures), it opens the workspace and runs the
link step, printing a one-line summary to stderr; a link-step error is printed and logged but the
command returns the index body's own result. `reindex --dry-run` skips it. Removed (`missing`)
members contribute nothing; members with a failed latest run contribute their stored facts with
their `http_facts_meta.commit_sha`; members without meta are listed under `no_facts`.

**Alternatives**: hooking `runIndexAll` (serves every write-locked command, e.g. `index-history`;
rejected by the cold review).

## R10. Standalone command (FR-022)

**Decision**: `lens index-links [--json]`, workspace-scoped (`--repo` is refused: the step is
workspace-wide). Exit 0 when a summary is produced (model unavailable included), 1 when the
workspace cannot be opened, the catalog is unmigrated, or the write fails. The `--json` summary is
the same shape stored in `http_link_runs` (contracts/cli.md).

## R11. Reading links (FR-018–FR-022a)

**Decision**: MCP answers come from the catalog only (`w.catalog`), one consistent snapshot:

- `get_http_links` with `mode` = `callers` | `dependencies` | `dependents` | `map`
  (contracts/mcp-tools.md). An endpoint is named by `symbol` (SCIP id or name, resolved against
  `http_link_endpoints.handler_scip`/handler name in `repo`) or by `repo` + `method` + `route`;
  the route is normalised and segment-matched like a call (template or concrete path, FR-020).
- `get_symbol_context` adds an `http` block from the catalog: served endpoints with callers
  counted by label (first 10 listed), and the calls the symbol makes with their outcomes.
- `index_status` and `lens status --json` add `http_links`: the last run's time, status, counts,
  model availability, and each member's facts commit or `no_facts`.
- Every answer that covers a member without facts lists it in `members_without_facts`
  (FR-016a).

## R12. Privacy amendment (FR-025)

**Decision**: principle II becomes "Egress only to operator-chosen models": defaults run on the
operator's own model service (Ollama), the model step and summarization may be on by default;
code may be sent only to an open-weight model on an endpoint the operator configures or to a
coding agent the operator already uses on that code, after the redactor; nothing else receives
code; credentials stay in the keyring. Constitution 1.3.0 → 2.0.0 (redefinition). `AGENTS.md`'s
"Local-first defaults" line and the privacy design doc get the same rule. The summarization
default (`docs/tasks.md` row) stays its own task.

## R13. Configuration (FR-024)

**Decision**: a workspace-config block

```yaml
http_links:
  decider:
    enabled: true
    endpoint: http://localhost:11434
    model: nimble:9b
    timeout_seconds: 120
```

with `PROJECTLENS_HTTP_DECIDER_ENDPOINT` overriding `endpoint` (separate from
`PROJECTLENS_OLLAMA_ENDPOINT`). Defaults apply when the block is absent. Availability: the step
first GETs `/api/tags`; unreachable or the model absent → unavailable for the run. During the run,
3 consecutive timeouts or connection errors → unavailable for the rest (FR-016).
