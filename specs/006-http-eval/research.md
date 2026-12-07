# Research: HTTP Cross-Service Evaluation

All decisions below resolve the Technical Context of [plan.md](plan.md). Rulings from the
brainstorm and the two cold reviews are recorded as decisions with their reason.

## R1. Where the evaluation lives

- **Decision**: New cgo-free package `internal/httpeval`, plus a hidden `lens eval-http` command
  with a `candidates` subcommand in `cmd/lens/evalhttp.go`.
- **Rationale**: The deciders, their prompt material and the scoring are what the HTTP resolver
  will keep; they belong in the codebase with tests (maintainer's pick).
- **Alternatives**: private scripts against the database (nothing carries over); tree-sitter
  extraction stored by the indexer (that is the resolver itself and needs its own spec).

## R2. Input layer: index for the file list, checkout for the text

- **Decision**: For each member, list files from `files` (skip `is_test`, `is_generated`) and
  symbol spans from `symbols` (name, signature, line range); read text from
  `<member path>/<files.path>`. Compare `sha256(content)` with `files.checksum` (the census stores
  the hex SHA-256 of the raw file, `internal/census/census.go`); a mismatch or a missing file is
  skipped and counted.
- **Rationale**: `chunks` exist only for symbols, so top-level code (C# minimal APIs in
  `Program.cs`, a typed client's `BaseAddress`, Python module-level `add_url_rule`) would be
  invisible, and chunk text is doc comment + signature + body rather than raw source. The checksum
  guard keeps index line numbers valid.
- **Alternatives**: chunks only (misses top-level code); walking the checkout (ignores the index's
  exclusions and test/generated classification).

## R3. Pattern extraction instead of tree-sitter

- **Decision**: Regular expressions over the whole file text (multi-line aware), offsets mapped to
  lines. Endpoints: Python `@<obj>.route("/p", methods=[...])`, `@<obj>.<verb>("/p")`, Django
  `path("p", view)` / `re_path` skipped; C# `[Http<Verb>("p")]` combined with the class
  `[Route("p")]` (`[controller]` → class name minus `Controller`; `[action]` → method name),
  `<app>.Map<Verb>("/p", ...)`; Go `http.HandleFunc`, `<mux>.Handle(Func)`, Go 1.22
  `"<VERB> /p"`, chi `<r>.<Verb>("/p", ...)`, gorilla `.HandleFunc("/p", h).Methods("VERB")`.
  Callers: Python `requests|httpx.<verb>(`, `<x>.<verb>(` where `<x>` names a session/client;
  C# `<x>.(Get|Post|Put|Patch|Delete)Async(`, `GetFromJsonAsync`, `PostAsJsonAsync`,
  `PutAsJsonAsync`, `new HttpRequestMessage(HttpMethod.<Verb>, ...)`, and the bare synchronous
  `<x>.(Get|Post|Put|Patch|Delete)(` only when `<x>` is HTTP-like: its last name segment (split on
  `_`, digits and camel case) is `http`, `client`, `api` or `rest`, or any segment is `http`
  (`_httpClient`, `billingApi`, `_httpService`; not `rapidCache`, `_apiRepository`,
  `restoreStore`). The bare verbs are common cache, repository and config methods
  (`_cache.Get<T>("k")`, `_repo.Delete(id)`). Go `http.(Get|Post|Head)(`,
  `http.NewRequest(WithContext)?(`. In C# and Python a call whose URL argument is a plain string
  literal (no interpolation or concatenation) holding no `/` is not a caller:
  `session.get("user_id")`, `redis_client.get("k")`, `_config.Get("Billing:Url")`,
  `_cache.GetAsync("k")`. C# exempts what is HTTP anyway, where such a literal is a relative URL
  against the client's base address: an HTTP-like receiver (`client.GetAsync("health")`), the
  HttpClient-only `*JsonAsync` extensions, and `new HttpRequestMessage(…, "health")`. The price:
  a Python `session.get("health")` against a base URL is dropped.
- **Rationale**: Extraction is the part the resolver spec will redo with tree-sitter; misses hit
  every decider equally, so the comparison stays fair. Keeps cgo out (`internal/httpeval` is only
  linked into `lens`, but stays cgo-free on principle).
- **Alternatives**: reuse the tree-sitter extractors (cgo, and they drop decorator arguments).

## R4. Wrappers one hop up

- **Decision**: A raw call whose URL expression contains an identifier equal to a parameter name
  of its enclosing symbol is a wrapper site. Its callers come from a new read method
  `storage.(*DB).CallSitesInto(ctx, ids []int64) ([]CallEdgeRow, error)`: every `calls` edge into
  the ids, any provenance and confidence class (Go `callgraph`, C#/Python `syntax` `inferred` and
  `ambiguous`). `properties.line` is the first call site; when 0, the first `name(` inside the
  caller's span is used. The argument bound to the parameter (positional index or `name=`) becomes
  the caller's URL expression. Parameter names come from `symbols.signature`.
- **Rationale**: The real path lives at the wrapper's call sites (maintainer's pick). The existing
  `CallersOf` is limited to syntax/inferred, which would drop Go and ambiguous callers.
- **Alternatives**: several expected endpoints per raw call (changes the case format and scoring;
  rejected); expected miss (drops the most common real pattern).
- **Limits**: one hop; edges exist only inside one member, so a wrapper in another member is an
  expected miss (`wrapper-cross-repo`); spec 004's outbound rows could close that later.

## R5. Configuration values and secrets

- **Decision**: Run `git ls-files -z` in the member path through `internal/gitenv.Command`
  (scrubbed environment, read-only). Keep tracked files named `appsettings*.json`, `*.yaml`,
  `*.yml`, `*.toml`, never `.env*`, outside hidden, `vendor`, `node_modules`, `bin`, `obj`
  directories. Flatten to key paths; keep string values whose key path's last segment (array
  indexes removed) is, case-insensitively, one of `url(s)`, `uri(s)`, `host(s)`, `hostname(s)`,
  `endpoint(s)`, `base(s)`, `baseurl`, `base_url`, `baseaddress`, `base_address`, `address(es)`,
  `server`, or ends in `_` or `-` plus `url`, `uri`, `host`, `endpoint`, `address` or `base`
  (`orders_url`, `api_base`), or ends in a camel-case `Url`, `Uri`, `Host`, `Endpoint`, `Address`
  or `Base` (`OrdersUrl`, `ApiBase`; `DataBase` excepted). A word elsewhere in the path or the
  segment (`database`, `base_name`, `Database.Host`'s parent) does not count. Drop any whose key
  path matches `(?i)secret|password|passwd|token|key|credential`. A member path that is not a git
  work tree yields no configuration values and one warning.
- **Value shape**: a kept-key value that carries a connection-string credential keyword
  (`password=`, `pwd=`, `token=`, `accountkey=` and the like) is dropped. The check runs on the raw value
  minus only the query/fragment tail that R6 stripping removes (userinfo is not removed first, so a
  password containing `@` leaves no tail); a URL whose credentials sit only in userinfo or query is
  kept stripped.
- **Rationale**: Untracked local overrides are where real credentials live (cold review 1). Key
  filtering alone misses credentials inside URLs, so R6 strips those.
- **Line numbers**: YAML via `yaml.Node.Line`; JSON and TOML by locating the value text in the
  file (first occurrence after the last key segment).

## R6. Redaction before any prompt or output

- **Decision**: One `Redactor` applied to everything that reaches a prompt or output: URLs lose
  userinfo and query string; excerpts have private-key blocks, `Bearer <token>`, JWT-shaped tokens
  (`eyJ…\.…\.…`) and quoted strings of 32+ base64/hex characters replaced by `[REDACTED]`. Counts
  per kind are reported in run totals.
- **Ambiguous '@'**: a value or excerpt token fails closed when its '@' cannot be placed: an '@'
  after the first '/', '?' or '#' that follows "://", or a '?' or '#' before the '@' that the
  userinfo cut would fall on (scheme-less, before "://" or after it). `URL()` returns
  `[REDACTED]` (one strip), an excerpt token becomes `[REDACTED]` plus its trailing punctuation
  (one excerpt redaction), and a configuration value is dropped (`config_dropped`). Losing a list
  of URLs held in one token is accepted.
- **Excerpt tokens, literals and passwords**: a quoted literal is one excerpt token, so whitespace
  inside it ends no query cut and hides no userinfo. A quote opens a literal at a token start,
  after an operator or punctuation (`([{=,:;+!&|<>?$@*%`) or after an f/r/b/u string prefix; three
  identical quotes open a triple-quoted literal closed by three; inside ' and " a backslash
  escapes; quote state resets at every line break, so an unbalanced quote merges at most the rest
  of its line. A changed token that would not scan back as the same token becomes `[REDACTED]`,
  so redaction stays idempotent. A literal whose content starts with '?', '&' or ';' and a
  query-shaped `name=` is emptied (one strip). In each token, before the userinfo rule, a
  connection-string password (`password`, `pwd` or `pw` then `=`, also after '_', and across
  whitespace as `password = "x"`) loses its value, one excerpt redaction each: the key keeps its
  case and prefix (`DB_PASSWORD=[REDACTED]`), a quoted value keeps its delimiters and loses only
  its content (`Password="[REDACTED]"`, `\"[REDACTED]\"`, `\'…\'`, backticks; escapes
  honoured), a quoted value that reaches another key before it closes is masked up to that key
  across whitespace and ';' (the key then gets its own turn), a bare value runs to ';',
  whitespace or the next key, and any other value (unclosed
  quote, bare value running into a quote) fails closed up to ';', whitespace or the next key,
  keeping every quote and the backslashes before it. A value already in its masked form is left
  alone. The mask never moves or removes a quote. Each token's rule runs to a fixed point (at most
  4 rounds, else `[REDACTED]`), and the look-back sees the previous tokens both as found and as
  redacted, so a second pass changes and counts nothing (a seeded fuzz test checks this). Out of
  scope: a quote after a word character or '-' or '/' (`x"…"`, `return"…"`), a Go backtick query
  that continues on the next line, a literal holding only a query value
  (`"?key=" + "SECRETVALUE"`), a password value in a separate literal (`"Pwd=" "x"`), passwords
  containing spaces, a key after a letter or digit (`oldpwd=x`), and ':'-style keys
  (`password: x`, `{"password": "x"}`); the look-back over-masks code (`password = form.hint`)
  and crosses a newline.
- **Rationale**: The privacy lessons doc requires redaction before any model call and redaction
  counters in run output. Embeddings already send this source to the same endpoint, so excerpt
  masking is defence in depth, not a new boundary.
- **Spec impact**: FR-009 extended to cover token-like strings in excerpts (ruling made after the
  spec was confirmed; strengthens, does not change scope).

## R7. Shortlist

- **Decision**: Score every endpoint for a caller: +2 when methods agree or either is unknown, −∞
  when both known and different (excluded unless fewer than 20 remain, then appended last);
  +1 per literal path segment shared with the resolved path (or the URL expression's literals and
  config values when unresolved). Stable sort by score, then id. Keep 20. A C# endpoint's
  segments compare case-insensitively, as in the rules decider.
- **Rationale**: Bounded prompt size; shortlist recall is reported separately so a cut is never
  charged to a decider.

## R8. Deciders

- **Rules**: `ResolvePath` turns literals, f-strings, C# interpolation, `+` concatenation and a
  config base URL into a normalised path (variable parts → `{}`); exactly one endpoint with equal
  normalised template and compatible method → link; else `none`. An absolute URL whose host is not
  a host of any workspace config value → `none`. Literal segments compare case-insensitively for a
  C# endpoint (ASP.NET Core routing ignores case, and `[controller]` keeps the class's PascalCase:
  `/api/Invoices/{}` matches a call to `/api/invoices/42`) and exactly for Python and Go, whose
  routers are case-sensitive.
- **qwen3-coder:30b**: Ollama `POST /api/chat`, `stream:false`, `options.temperature:0`, `format`
  = JSON schema `{choice:string, confidence:number, evidence:[{file,line_start,line_end}]}`
  (structured outputs, supported by the installed Ollama 0.40.21). `Probs` = `{choice:
  confidence}`, marked self-reported.
- **autotrust-jev:9b**: Ollama `POST /v1/systemone`, body `{model, state, questions}` with one
  `choice` question whose options are the shortlist ids plus `none`. Verified that the route
  exists on the installed Ollama: it answers `model 'autotrust-jev:9b' not found` while an
  unknown route answers `404 page not found`. The exact `choice` request/response shape is
  recorded from a live call in the first implementation task and the test fake replays the
  recording. `criteria` is a JSON object, and Go's encoder writes map keys sorted, so the request
  lists the options in id order, not shortlist order; whether systemone honours that order at
  all is unknown. The reply's `probabilities` must cover every listed option (a missing option →
  `Answer.Err`). With no candidate, systemone would reject a one-option choice, so the decider
  answers `none` without a request and without a probability. The model accepts a limited number
  of options (autotrust-jev 2–16, measured: HTTP 400 above; nimble 2–26 and tev1 2–24 per their
  model pages), so the decider sends the first `limit-1` candidates plus `none` and the run
  prints one stderr line when that dropped any.
- **Common**: both get `PromptMaterial(q)`; timeout 120 s per decision (flag); malformed output,
  an id not in the shortlist, a timeout, a 5xx or any other non-200 status → `Answer.Err`; each
  case asked once. Each error carries a fixed printable reason (`ErrorReason`: `status 500`,
  `no answer within the time limit`, `choice is not a listed option`, ...), and after the run
  stderr gets one line per decider with each reason and its count; the reasons never hold prompt
  or reply text, and the JSON report is unchanged.
- **Unavailable**: a service that does not answer → `ErrUnavailable`, once per run: one stderr
  line, `available: false`, no further request. That is the plain-text `404 page not found` (no
  route), and, before the service's first 200 reply, Ollama's JSON 404 whose `error` names a
  model `not found`, a refused connection, an unreachable network or host, and a failed name
  lookup (not a lookup timeout). After a 200, a missing model or a failed connection is a
  per-case error (`model not found`, `cannot connect`), so a host lost mid-run keeps the answers
  already given; there is no retry. A timeout or a 5xx is always a per-case error.
- **No redirects**: the model clients answer a 3xx as an ordinary status instead of following
  it, so a 307/308 never re-POSTs the prompt to another address (FR-016).
- **Interruption**: Ctrl-C or SIGTERM cancels the run; it exits 1 with `eval-http: interrupted`
  and prints no report, rather than scoring every remaining decision as an `error`.
- **Hosts**: `autotrust-jev:9b` requires Apple's MLX runtime (`this model requires MLX support` on
  the Linux GPU host), so each model decider has its own endpoint flag.
- **Injection**: deciders are constructed in the command from flags and the loaded config's
  embeddings endpoint (after `PROJECTLENS_OLLAMA_ENDPOINT`) and passed in (principle II).

## R9. Workspace access

- **Decision**: `workspace.Open(ctx, reg, ws)` opens every member's scoped pool (as `lens-mcp`
  does); members not ready are skipped with a warning. Output and cases paths are rejected when
  they resolve (symlinks evaluated) inside any member path.

## R10. Fixture and smoke test

- **Decision**: `testdata/http-workspace/` with members `catalog-api` (Go), `billing-api` (C#),
  `storefront` (Python), its own `workspaces.yaml` and committed `cases.yaml`. The smoke test
  copies members into temporary git repositories and commits them (as the existing smoke tests
  do), so `git ls-files` sees the config, plus one untracked config file holding a URL that must
  not be read. A fake Ollama (extending `internal/smoketest/fakeollama.go`) records every body it
  receives so the test can assert the fixture's secret, URL credentials and query token never
  arrive.
- **Rationale**: Mirrors `TestSmoke_DataContainers`; `make smoke` already runs in CI.
