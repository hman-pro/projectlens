# Data Model: HTTP Cross-Service Evaluation

In-memory only; nothing is stored. Types live in `internal/httpeval`.

## Inputs

| Type | Fields | Source / rules |
|---|---|---|
| `FileText` | `Member, Path, Language string; Lines []string; Symbols []SymbolSpan` | `files` row (not test, not generated) + checkout text whose SHA-256 equals `files.checksum` |
| `SymbolSpan` | `ID int64; Name, Signature string; Start, End int` | `symbols` rows of the file; `Enclosing(line)` = innermost span containing the line |
| `ConfigValue` | `Member, File string; Line int; Key, Value string` | tracked config files (research R5), after key filtering and URL stripping (R6) |
| `CallSite` | `Member string; Caller SymbolSpan; File string; Line int` | `storage.CallSitesInto` rows (R4) |

## Candidates

| Type | Fields | Rules |
|---|---|---|
| `Ref` | `Member, File string; Line int` | `ID()` = `member:file:line`; unique per candidate |
| `Endpoint` | `Ref; Language, Method, Template, Norm, Handler string; ShownTemplate, ShownHandler string` | `Method` empty = any; `Norm` = `Normalize(Template)`; `Handler` = enclosing symbol name or `<top-level>`. `Template`/`Handler` are raw and used only for matching (`Normalize`, `Shortlist`, `Rules`); `ShownTemplate`/`ShownHandler` are their display forms, set once per endpoint in `Assemble` through the corpus Redactor's `Excerpt` (so counts grow once per endpoint), and are what prompts, systemone criteria and the candidates file show |
| `RawCall` | `Ref; Language, Method, URLExpr string; Symbol SymbolSpan; TopLevel bool` | one per client call found |
| `WrapperSite` | `Ref; Symbol, Param, URLExpr, Snippet string; SnippetStart int` | `SnippetStart` = line number of the snippet's first line (prompts number excerpt lines for evidence); the raw call a wrapper caller came through; `URLExpr` is that raw call's URL expression (redacted like `Caller.URLExpr`); a decider resolves a wrapper caller by substituting the bound argument (`Caller.URLExpr`) for `Param` in it, and the caller is unresolvable when `Param` is not a whole operand there |
| `Caller` | `Ref; Language, Method, URLExpr, Symbol, Snippet string; SnippetStart int; Wrapper *WrapperSite` | a raw call (Wrapper nil) or a wrapper call site (URLExpr = bound argument); `SnippetStart` as in `WrapperSite` |

`Normalize`: route-parameter forms `{id}`, `{id:int}`, `<int:id>`, `<id>`, `:id` → `{}`; scheme
and host removed; query string removed; trailing slash removed except for `/`; case kept. Matching
compares a C# endpoint's literal segments case-insensitively (ASP.NET routing ignores case) and
every other endpoint's exactly.

## Questions and answers

| Type | Fields | Rules |
|---|---|---|
| `Question` | `Caller Caller; Config []ConfigValue; Candidates []Endpoint` | `Candidates` ≤ 20 (`ShortlistSize`); `none` is always an extra option |
| `Answer` | `Choice string; Probs map[string]float64; Evidence []LineRef; Latency time.Duration; Err error` | `Choice` is a candidate id or `none`; set `Err` for malformed output, an id outside the list, a timeout, a non-200 status other than the unavailable 404s, or another failed request; `ErrorReason(Err)` is its printable reason (fixed text, never prompt or reply text), summarised per decider on stderr after the run |
| `LineRef` | `File string; Start, End int` | evidence cited by a decider |
| `Decider` | `Name() string; Decide(ctx, Question) Answer` | `Rules`, `Qwen`, `Autotrust`. A decider reporting a confidence also implements `Kinded` (`ConfidenceKind() string`: `Qwen` → `self_reported`, `Autotrust` → `probability`); an answer wrapping `ErrUnavailable` makes the decider unavailable for the run: its service does not answer (plain-text `404 page not found` for a missing route; before its first 200 reply, Ollama's JSON 404 for a missing model, a refused connection, an unreachable or unknown host), never a timeout or a 5xx. After a 200, a missing model or lost connection is a per-case `Err`, and the answers so far are kept. `Question.Config` is the caller member's config values (prompt scope); `Rules` resolves base variables against it, and gets every member's config hosts for the external-host rule by constructor injection (`NewRules(all []ConfigValue)`) |

## Labels

| Type | Fields | Rules |
|---|---|---|
| `Case` | `Caller, Expect string; Tags []string` | `Expect` = endpoint id or `none`; empty `Expect` rejects the file naming the caller |
| `CaseFile` | `Workspace string; Seed *int64; Cases []Case` | `Seed` present when the candidates file was sampled |

## Scoring

Outcome of one decider on one case:

| Expect | Choice | Outcome |
|---|---|---|
| endpoint E | E | `correct_link` |
| endpoint E | other endpoint | `wrong_link` |
| endpoint E | `none` | `missed` |
| `none` | an endpoint | `false_link` |
| `none` | `none` | `correct_none` |
| any | `Err` set | `error` |
| any | no answer from an available decider | `error` |

A case whose caller id or expected endpoint id is not among the extracted candidates is
**stale**: counted in `Report.Stale`, excluded from every decider and never asked about. A cases
file naming another workspace than the run's gets a stderr warning (its cases are likely all
stale).

| Type | Fields |
|---|---|
| `DeciderScore` | `Name; Available bool; Counts map[Outcome]int; Precision, Recall float64; ConfidenceKind string ("probability" \| "self_reported" \| "none"); Calibration []Bucket; CalibrationBelow int (answers whose chosen-option probability is below 0.5); EvidenceValid, EvidenceTotal int; LatencyP50, LatencyP95 time.Duration; ByTag map[string]map[Outcome]int` |
| `Bucket` | `Lo, Hi float64; N, Correct int` — bands [0.5,0.7), [0.7,0.9), [0.9,1.0] on the chosen option's probability |
| `Totals` | `Cases, Stale, FilesSkippedChanged, FilesSkippedMissing, ConfigDropped, URLsStripped, ExcerptRedactions int; ShortlistRecall float64` |
| `Report` | `Workspace string; Totals Totals; Deciders []DeciderScore` |

Precision = correct_link / (correct_link + wrong_link + false_link); recall = correct_link /
non-stale cases expecting a link; both 0 when the denominator is 0. Evidence is valid when the
cited range lies inside the caller's (or wrapper's) enclosing symbol or the chosen endpoint's
enclosing symbol.
