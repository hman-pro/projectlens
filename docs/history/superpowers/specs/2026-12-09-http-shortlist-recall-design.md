# HTTP shortlist recall: design

Status: proposed, 2026-12-09. Task row: `docs/tasks.md` P1 "Raise HTTP shortlist recall".

## Intent

The eval-http decider (`nimble:9b`) links a caller correctly almost every time the right endpoint is
on its 20-candidate shortlist. The shortlist is the limit: on the private 11-repo kit, recall is
0.45 with the real shortlist and 0.91 with the right endpoint placed on it. Retrieval loses links
because the extractor sees an incomplete path on one side or the other, or does not see the route
at all. This work makes the paths complete, so the shortlist's segment ranking has something to
match. The same extraction then becomes the starting point of the HTTP resolver spec.

## Goals

- Recall with the real shortlist within 0.10 of the oracle recall, measured with `nimble:9b` on the
  private kit, on both its development and held-out sets (see Measurement).
- `nimble:9b` links scored 0.9 or more correct at least 90% of the time with the real shortlist.
- Fewer stale cases (routes the extractor misses: 19 today).
- Each extraction rule lands with a unit test on generic fixtures.

## Non-goals

- TypeScript callers. Indexing TypeScript is its own Spec Kit spec, later.
- Ranking changes (file or handler names as evidence, embeddings). Revisit only if the gap stays
  above 0.10 after this work.
- The P3 precision follow-ups (comments scanned as code, Django `tests.py`, outside-API links),
  except where a fix here touches the same code.
- Persisting anything: no schema, storage, MCP or CLI contract change. The `eval-http` report keys
  stay as they are.

## Anti-goals

- A guessed path. When a name resolves to two different values, or a prefix chain is ambiguous,
  leave the path as it is today. A wrong complete path is worse than an incomplete one, because the
  exact-match flag would then rank a wrong endpoint first.
- Employer code, names or results in the repo. Tests use generic fixtures; private results stay in
  chat and the kit.

## Approaches considered

- **A. Complete the paths with rules (picked).** Resolve path constants on the caller side; compose
  router prefixes and extract the missing route forms on the endpoint side. Fixes the cause, and
  the resolver spec needs complete paths anyway. Costs a few rules per framework.
- **B. Ranking evidence from file and handler names.** About half a day and language-agnostic, but
  the paths stay wrong, the resolver still needs A, and it adds lookalikes.
- **C. Embedding retrieval** unioned with the rule shortlist. The most general, but it adds an
  embedding pass and latency, and its ranking is hard to explain. B tests the same idea for less.

## Design

Work in `internal/httpeval`, in order of cases lost on the private kit. Measure after each step.

### 1. Caller side: path constants (about 24 lost links)

Build a per-member table of path constants from the corpus files:

- Python: a module or class assignment `NAME = "/path"`; keyword arguments of a namespace-like call
  assigned to a name, `apis = SimpleNamespace(items="/items")` → `apis.items`; dict literals
  `apis = {"items": "/items"}` → `apis["items"]`.
- C#: `const string Name = "/path"`, `static readonly string Name = "/path"`, and a property or
  field initialiser `Name { get; } = "/path"`, keyed by `Class.Name` and `Name`.
- Only path-shaped values: a string literal starting with `/`. Absolute URLs stay config's job.

In `parseExpr` results, an opaque part whose dotted name matches a table entry becomes a literal
part, at any position (leading, middle, or bound through a wrapper parameter). Matching is on the
full dotted name first, then on the last two segments; a name with two different values in the
member stays unresolved. This lets `self.get_url(path=apis.items)` through a wrapper resolve to
`/items`.

A path parameter passed two calls up (a wrapper of a wrapper) is out of scope unless measurement
shows it matters.

### 2. Endpoint side: missing routes (17 stale cases)

- FastAPI `add_api_route(path, ...)` on any receiver, path from a literal or an f-string (holes
  become `{}`), method from `methods=[...]`.
- Route decorators with the path as a keyword: `@router.get(path="/x")`.
- ASP.NET `MapHealthChecks("/path")` (GET) and `MapMethods("/path", [...])`.

### 3. Endpoint side: router prefixes (6 lost links, and the dev-fake lookalikes)

- Same file: `name = <Anything>Router(..., prefix="/p", ...)`, also across lines; Flask
  `Blueprint(..., url_prefix="/p")`; ASP.NET `var g = x.MapGroup("/p")` (and chained `MapGroup`).
  A route registered on `name` gets the prefix joined on.
- Across files, by name: `parent.include_router(child, prefix="/p")` where `child` is `mod.router`
  (the file `mod.py` in the same member that defines `router`) or a bare name defined by exactly one
  file in the member. Compose parent prefixes recursively, with a cycle guard and a depth cap.
  Django `path("p/", include("pkg.urls"))` maps the dotted module to its file the same way.
- Ambiguous parents (two files define the name) leave the template uncomposed.

Ranking in `Shortlist` stays as it is: complete templates raise the shared-segment score and let
the exact-match flag fire.

### 4. Model deciders see the resolved path (added after measurement)

The first measurement showed the model picking a deprecated alias route of the right handler although the shortlist
ranked the right route first: the prompt showed only the raw URL expression. The question now carries the strict
resolved path (the one the Rules decider uses; never a scoring-only signal), redacted like all prompt text, and the
prompt shows it when there is one. Added at the user's request after the held-out set was read, so the held-out
numbers for this change are not blind.

## Measurement

- Two private sets. The development set is the 124 round-2 cases the rules were designed from. The held-out set
  is a new round of more than 100 labelled callers, labelled blind and twice, and read by no one writing rules
  until the rules are done; it is scored once at the end. Lower recall there than on the development set means
  the rules are too narrow.
- Both sets run before the work and after it (`nimble:9b`, real and `--oracle`), reported in chat only.
  Stale cases that become visible are scored from then on; each run reports its scored set's size.
- `bench/eval-http-oss` runs once at the end as a regression check, and its results replace
  `RESULTS.md`.

## Left to the builder

- Where the constants table and prefix composition live (new files in `internal/httpeval` are fine).
- Exact regexes and the depth cap.
- Whether the two-segment name fallback needs a same-file preference to stay unambiguous.
