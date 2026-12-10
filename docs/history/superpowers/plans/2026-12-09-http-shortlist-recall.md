# HTTP Shortlist Recall Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Raise `lens eval-http` shortlist recall by completing paths: resolve caller path constants, extract the missing route forms, and compose router prefixes into endpoint templates.

**Architecture:** All work is in `internal/httpeval`. A per-member path-constant table feeds caller path resolution and shortlist scoring. Endpoint extraction gains new route forms and records the router each route is registered on; a corpus-wide pass then joins router prefixes (same file and across files) onto templates before redaction. `Shortlist` ranking itself is unchanged.

**Tech Stack:** Go, regexp over file text (no tree-sitter; `internal/httpeval` imports no cgo package).

**Spec:** `docs/history/superpowers/specs/2026-12-09-http-shortlist-recall-design.md`

## Global Constraints

- Never guess: a name with two different values, or a router reached by two different prefix chains, stays unresolved or uncomposed exactly as today.
- Only path-shaped constants count: a plain string literal whose value starts with `/`.
- No schema, storage, MCP, CLI flag or `eval-http` JSON key change. New struct fields that would reach output stay unexported.
- Tests use generic fixtures only (`items`, `orders`, `billing`): no employer or private repo names, paths or code.
- `internal/httpeval` stays free of cgo and tree-sitter imports.
- Every task ends with `make test` and `make vet` passing.
- Commit messages are one line, no trailer.

## Review Focus

1. A Python string constant that is not a path (`NAME = "items"`, `URL = "https://x"`) or an f-string must not enter the table.
2. A router included twice with different prefixes (mounted at `/` and at `/v1`) keeps only its own prefix.
3. A prefix chain that loops (`a.include_router(b)`, `b.include_router(a)`) terminates and composes nothing beyond the own prefix.
4. Joining must not produce `//` or drop a template's trailing parameter: `"/p/"` + `"/{id}"` is `/p/{id}`, `"/p"` + `""` is `/p`.
5. The smoke fixture (`make smoke`, `testdata/http-workspace`) keeps its expected outcomes; its `prefix` case is a Go mux mount, which this plan does not touch.

Each line has its test in the owning task.

---

### Task 1: Path constants on the caller side

**Files:**
- Create: `internal/httpeval/consts.go`
- Create: `internal/httpeval/consts_test.go`
- Modify: `internal/httpeval/types.go` (field on `Caller`)
- Modify: `internal/httpeval/paths.go` (`callerParts`)
- Modify: `internal/httpeval/shortlist.go` (`callerSegments`)
- Modify: `internal/httpeval/run.go` (`extractAll`)

**Interfaces:**
- Produces: `type pathConsts struct` (unexported); `func buildPathConsts(files []FileText) map[string]*pathConsts` keyed by member; `func (p *pathConsts) lookup(expr string) (string, bool)`; `func (p *pathConsts) refsIn(expr string) []string` (values of every constant named anywhere inside `expr`, in order of appearance); unexported field `consts *pathConsts` on `Caller`, set by `extractAll` for every caller from its member's table.

Table entries (keys → value):
- Python module level `NAME = "/x"` (optionally annotated, optional trailing comment) → `NAME`.
- Python class level (indented under `class C`) `NAME = "/x"` → `C.NAME` and `NAME`.
- Python `name = Anything(kw="/x", ...)` (multi-line call; uses `parseArgs`) → `name.kw` for each path-shaped keyword literal.
- Python `name = {"k": "/x", ...}` → `name["k"]` (single or double quotes in the lookup both match).
- C# `const string N = "/x"`, `static readonly string N = "/x"`, `string N { get; } = "/x"` (also `{ get; init; }`, `{ get; set; }`) inside `class C` → `C.N` and `N`.
- A key mapped to two different values is ambiguous: `lookup` reports false for it.

`lookup(expr)`: trim; strip one leading `self.`, `cls.` or `this.`; try the full text; then, for a dotted name of 2+ segments, its last two segments; then, for a single remaining segment, that bare name.

- [ ] **Step 1: Write the failing tests** in `consts_test.go`:
  - `TestBuildPathConstsPython`: one file with module `ITEMS = "/items"`, `NOT_PATH = "items"`, `ABS = "https://x/items"`, `F = f"/items/{x}"`, class `class Paths:` with `ORDERS = "/orders"`, `apis = SimpleNamespace(\n    list_items="/items",\n    host="x",\n)`, `ROUTES = {"get": "/items/get"}`. Assert `lookup` true for `ITEMS`, `Paths.ORDERS`, `self.ORDERS`, `apis.list_items`, `ROUTES["get"]`, `ROUTES['get']`; false for `NOT_PATH`, `ABS`, `F`, `apis.host`.
  - `TestBuildPathConstsCSharp`: `class Routes { public const string Health = "/health"; static readonly string Items = "/items"; public string Orders { get; } = "/orders"; }` → true for `Routes.Health`, `Health`, `Items`, `this.Orders`.
  - `TestPathConstsAmbiguous`: two files in one member define `ITEMS` as `/a` and `/b` → `lookup("ITEMS")` false; a second member's table is separate.
  - `TestPathConstsRefsIn`: `refsIn("self.get_url(path=apis.list_items)")` returns `["/items"]`.
  - In `shortlist_test.go`, `TestShortlistUsesPathConstants`: a caller with `URLExpr: "self.get_url(path=apis.list_items)"` and `consts` from a table holding `apis.list_items = "/items/active"` ranks endpoint `/items/active` first among `/items/{id}`, `/orders/active`, `/items/active`.
  - In `rules_test.go`, `TestRulesResolvesConstantPart`: `URLExpr: "BASE_URL + ITEMS"` with config `services.base.url = http://items-api` (key shape the existing tests use) and `ITEMS = "/items"` → Rules links to the `/items` endpoint.
- [ ] **Step 2: Run** `go test ./internal/httpeval/ -run 'PathConsts|UsesPathConstants|ResolvesConstantPart'`. Expected: FAIL (undefined `buildPathConsts`).
- [ ] **Step 3: Implement** `consts.go`; in `callerParts`, replace each opaque part whose `lookup` succeeds with a literal part (after wrapper substitution); in `callerSegments` (unresolved branch), add the literal segments of `refsIn` for every opaque part; in `extractAll`, build the tables once and set `consts` on each caller. A nil `consts` behaves as an empty table.
- [ ] **Step 4: Run** `make test && make vet`. Expected: PASS.
- [ ] **Step 5: Commit** `git commit -m "eval-http: resolve path constants in caller URLs"`

### Task 2: Extract the missing route forms

**Files:**
- Modify: `internal/httpeval/endpoints.go`
- Modify: `internal/httpeval/extract_test.go`

**Interfaces:**
- Produces: endpoints for the new forms, same `Endpoint` shape. Line is the line of the path argument.

Forms:
- Python `<recv>.add_api_route(path, ...)` on any receiver (`self.router`, `router`, `app`): path a plain literal or an f-string (holes kept as written, so `f"/{name}/poll"` gives template `/{name}/poll`); method from `methods=[...]` (one method → it; several or absent → empty, any method).
- Python route decorators whose path is the keyword `path=` instead of the first positional argument (`@router.get(path="/x")`, also `path=""`).
- C# `<recv>.MapHealthChecks("/p", ...)` → method `GET`; `<recv>.MapMethods("/p", new[] { "OPTIONS" }, ...)` (also `[...]` collection syntax and `HttpMethods.Options`) → the method when exactly one, else empty.

- [ ] **Step 1: Write the failing tests**: add cases to `TestExtractEndpoints`: `add_api_route` with literal path and `methods=["POST"]`; `add_api_route` with an f-string path and two methods; `@router.put(path="/{id}/pause")`; `@router.get(\n    path="",\n)` gives template `""`; C# `app.MapHealthChecks("/health/ready")`; C# `app.MapMethods("/check", new[] { "OPTIONS" }, h)`. Add to `TestExtractEndpointsNegativeAndMulti`: `add_api_route(some_var, ...)` (no literal) yields nothing.
- [ ] **Step 2: Run** `go test ./internal/httpeval/ -run TestExtractEndpoints`. Expected: FAIL on the new cases.
- [ ] **Step 3: Implement** in `pythonEndpoints` and `csharpEndpoints`, reusing `parseArgs`, `literal` and the existing method parsing.
- [ ] **Step 4: Run** `make test && make vet`. Expected: PASS.
- [ ] **Step 5: Commit** `git commit -m "eval-http: extract add_api_route, path= decorators, MapHealthChecks and MapMethods"`

### Task 3: Compose router prefixes

**Files:**
- Create: `internal/httpeval/prefixes.go`
- Create: `internal/httpeval/prefixes_test.go`
- Modify: `internal/httpeval/endpoints.go` (record the router)
- Modify: `internal/httpeval/types.go` (field on `Endpoint`)
- Modify: `internal/httpeval/run.go` (`extractAll`)

**Interfaces:**
- Consumes: `ExtractEndpoints` (Task 2 forms included).
- Produces: unexported field `router string` on `Endpoint`: the last name segment of the receiver a route was registered on (`config_router`, `router`, `g`); empty for Django `path()`. `func composePrefixes(files []FileText, eps []Endpoint) []Endpoint` returns the endpoints with prefixed `Template` and recomputed `Norm`; ids (member, file, line) never change. `func joinPrefix(prefix, tmpl string) string`. `extractAll` calls `composePrefixes` before it sets the redacted display forms.

Rules (per member; a node is (file, router name)):
- Own prefix, same file: Python `name = <Anything>Router(..., prefix="/p", ...)` or `<Anything>Blueprint(..., url_prefix="/p", ...)`, also `self.name = ...` and across lines; C# `var name = <recv>.MapGroup("p")` (chained `.MapGroup` calls concatenate; trailing calls such as `.HasApiVersion(1.0)` are ignored; when `<recv>` is itself a group variable in the file, its prefix comes first).
- Include edges: Python `parent.include_router(child, prefix="/p")` (prefix optional), Flask `parent.register_blueprint(child, url_prefix="/p")`. `child` resolves to a node: `mod.name` → the file in the member whose base name without extension is `mod` and that declares or registers routes on `name`; a bare `name` → the including file when it declares `name`, else the one file in the member declaring it. Django `path("p/", include("pkg.urls"))` → the file whose path ends with `pkg/urls.py`, node router `""`; the parent node is (the including file, `""`).
- Chain: full prefix of a node = full prefix of its parent + edge prefix + own prefix. With no edge into the node, it is the own prefix. When the edges into a node produce different full prefixes, or resolution of a child or parent is not unique, use the own prefix only. Depth cap 8 and a visited set stop cycles.
- `joinPrefix`: empty prefix → `tmpl`; empty or `/` tmpl → prefix; else `TrimRight(prefix, "/") + "/" + TrimLeft(tmpl, "/")`.

- [ ] **Step 1: Write the failing tests** in `prefixes_test.go` (several `ft` files per test, one member):
  - `TestJoinPrefix`: `("/p/", "/{id}")` → `/p/{id}`; `("/p", "")` → `/p`; `("", "/x")` → `/x`; `("api/orders", "/")` → `api/orders`; `("api/", "items/<int:id>/")` → `api/items/<int:id>/`.
  - `TestComposeSameFileFastAPI`: `items_router = APIRouter(\n    prefix="/items",\n    tags=["x"],\n)` + `@items_router.get("/{id}")` → template `/items/{id}`.
  - `TestComposeAcrossFiles`: `routes/items.py` with `router = APIRouter()` and `@router.get("/{id}")`; `routes/__init__.py` with `api = APIRouter(prefix="/api")` and `api.include_router(items.router, prefix="/items")` → `/api/items/{id}`.
  - `TestComposeAmbiguousIncludeKeepsOwnPrefix`: the same router included once without a prefix and once with `prefix="/v1"` → own prefix only.
  - `TestComposeCycleTerminates`: `a.include_router(b)` and `b.include_router(a)` across two files, both with own prefixes → each keeps its own prefix; the test finishes.
  - `TestComposeFlaskBlueprint`: `bp = Blueprint("items", __name__, url_prefix="/items")` + `@bp.route("/<int:id>")` → `/items/<int:id>`.
  - `TestComposeDjangoInclude`: root `urls.py` `path("api/", include("shop.urls"))`; `shop/urls.py` `path("items/<int:id>/", views.item)` → `api/items/<int:id>/`.
  - `TestComposeCSharpMapGroup`: `var api = app.MapGroup("api/orders").HasApiVersion(1.0);` + `api.MapGet("/{id:int}", h)` and `api.MapGet("/", h)` → `api/orders/{id:int}` and `api/orders`.
  - `TestComposeKeepsIDs`: endpoint ids before and after are equal.
- [ ] **Step 2: Run** `go test ./internal/httpeval/ -run 'Compose|JoinPrefix'`. Expected: FAIL (undefined).
- [ ] **Step 3: Implement**: record `router` in `goEndpoints` is not needed (Go is out of scope; leave empty); set it in `pythonEndpoints` (decorator receiver, `add_api_route` receiver) and `csharpEndpoints` (`Map<Verb>`, `MapHealthChecks`, `MapMethods` receiver); write `prefixes.go`; call it from `extractAll`.
- [ ] **Step 4: Run** `make test && make vet && make smoke`. Expected: PASS, smoke outcomes unchanged.
- [ ] **Step 5: Commit** `git commit -m "eval-http: compose router prefixes into endpoint templates"`

### Task 4: Document the extraction rules

**Files:**
- Modify: `docs/operations.md` (HTTP evaluation section)

- [ ] **Step 1:** Add one short paragraph after the `eval-http` bullets: what the extractor now resolves (path constants, the new route forms, router prefixes within a file and across files by module name), and that anything ambiguous is left as written. Link `specs/006-http-eval/research.md#r3-pattern-extraction-instead-of-tree-sitter` for the base forms.
- [ ] **Step 2: Run** `make test`. Expected: PASS.
- [ ] **Step 3: Commit** `git commit -m "Docs: eval-http path constants and router prefixes"`

### Task 5: Remaining caller-side gaps (found on the development set)

Added after Task 3, from the development set only (the held-out set was still unread): with Tasks 1-3 the
shortlist still missed 32 of 76 development links. These four gaps cover most of them. 5c and 5d feed
shortlist scoring only (`refsIn`/`callerSegments`), never `lookup` or `resolvePath`, so they cannot make the
Rules decider link anything.

**Files:**
- Modify: `internal/httpeval/consts.go`, `internal/httpeval/shortlist.go`
- Test: `internal/httpeval/consts_test.go`, `internal/httpeval/shortlist_test.go`

- 5a. Wrapper callers: when the path does not resolve, `callerSegments` scores the parts after wrapper substitution (`callerParts`), so a wrapper whose raw call is `requests.get(f"{url}/manage/state")` gives `manage`, `state` to every call site of the wrapper. Test `TestShortlistWrapperTailSegments`.
- 5b. Relative path constants: a plain literal with no whitespace and no `://`, containing `/` but not starting with it (`"user/me"`, C# relative URIs against a base address), also enters the table, unless its first segment is a media-type family (`application`, `text`, `image`, `audio`, `video`, `multipart`, `font`, `model`, `message`). Test: `const string ProbePath = "items/me";` resolves; `const string Json = "application/json";` does not.
- 5c. Partial constants, scoring only: a constant whose value is an interpolated string or a concatenation with at least one literal part holding `/` (Python f-string or `+`; C# `$"..."`, `+`, and the expression-bodied property `string Name { get => $"{Base}/items/result"; }` or `string Name => ...`) is kept as a partial entry. `refsIn` returns the literal parts' text for it (`/items/result`); `lookup` reports false. Ambiguity rules as for full entries.
- 5d. Local variables, scoring only: an opaque part that is a bare name, assigned exactly once in the caller's enclosing symbol on a line before the call (`name = expr`, `var name = expr`, `string name = expr`), contributes the literal segments of that expression's string literals plus `refsIn` of it. Zero or two-plus assignments contribute nothing. Test `TestShortlistLocalVariableSegments` (a C# `var url = $"{baseUrl}/items/ready";` then `client.GetAsync(url)` ranks `/items/ready` first; a variable assigned twice contributes nothing).

- [ ] Step 1: write the failing tests above; Step 2: run them and see them fail; Step 3: implement; Step 4: `make test && make vet`; Step 5: commit `eval-http: score wrapper tails, relative and partial constants, and local path variables`.

### Task 6: Show the resolved path to model deciders

Added after the measurement, at the user's request. With Tasks 1-5 the shortlist often ranks the right endpoint first, but the
model never sees the resolved path: the prompt shows only the raw URL expression (`connector_apis.config_save_license`), and
a handler with stacked alias routes (a deprecated `/save-license` above `/license`) shows the same handler name twice, so
the model picks by name. The question now carries the path the Rules decider would resolve, and the prompt shows it.

**Files:**
- Modify: `internal/httpeval/types.go` (Question gains an unexported `resolved string`), `internal/httpeval/run.go`
  (set it where questions are assembled), `internal/httpeval/prompt.go`, `internal/httpeval/qwen.go` (system text)
- Test: `internal/httpeval/prompt_test.go`, `internal/httpeval/run_test.go` or the existing assembly test file

- The path is the strict one: `resolvePath` with the same host set the Rules decider uses (config hosts plus the
  workspace's known hosts), computed once per question from the full config, before any input fitting, so fitting
  never changes it. Scoring-only signals (wrapper tails, partial constants, locals) never reach it.
- It goes through `Redactor.Excerpt` like every other prompt text.
- `PromptMaterial` prints `  resolved path: <path>` in the Caller section, after `url expression`, only when resolution
  succeeded; nothing when it did not. The qwen system text names it in one clause ("the resolved path, when shown, is
  the path the URL expression evaluates to"). No JSON key, CLI flag or report field changes.
- Tests: `TestPromptShowsResolvedPath` (a question with `resolved` set prints the line; one without prints no
  `resolved path` line); an assembly test where `connector.save_license` resolves through a namespace constant to
  `/config/license` and the question carries it; a caller whose path does not resolve carries none.

- [ ] Step 1: write the failing tests; Step 2: run them and see them fail; Step 3: implement; Step 4: `make test && make vet && make smoke`; Step 5: commit `eval-http: show the resolved path to model deciders`.

## Measurement (controller, not a subagent task)

- Two private case sets, both labelled blind and twice. The development set is the cases the rules were designed from. The held-out set is labelled separately and is not read by anyone writing or fixing rules: its labels stay unadjudicated until Task 3 is merged into the branch, and no rule is added after it is read.
- The controller runs both sets once before Task 1 is merged (baseline) and once after Task 3 (`nimble:9b`, real and `--oracle`), and reports recall, precision, the 0.9 calibration bucket and the stale count per set, in the private ledger only. If held-out recall is much lower than development recall, the rules are too narrow; that is reported, not patched.
- After Task 3 it also re-runs `bench/eval-http-oss` and updates its results.
