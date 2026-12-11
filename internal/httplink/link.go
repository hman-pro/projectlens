package httplink

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/hman-pro/projectlens/internal/httpeval"
	"github.com/hman-pro/projectlens/internal/storage"
)

// Member is one active workspace member and its scoped storage. The caller
// passes active members only: a removed (missing) member contributes nothing.
// DB is nil for an active member that is not ready to read (its schema is
// missing or its config fails); it is listed as without facts, never dropped
// (FR-016a).
type Member struct {
	Slug string
	DB   *storage.DB
}

// DeciderSettings configure the model step. On false turns it off: no model
// is asked and no digest is read. Timeout bounds each decision (0 = none).
type DeciderSettings struct {
	On              bool
	Endpoint, Model string
	Timeout         time.Duration
}

// Input is everything one link step needs. Catalog is the workspace catalog
// pool; it needs at least two connections (the advisory lock holds one).
type Input struct {
	Workspace, Trigger string
	Members            []Member
	Catalog            *storage.DB
	Decider            DeciderSettings
	// HostMap is the workspace's declared host map (zero when none): its hosts
	// count as workspace hosts and it places calls in members (spec 010 US4).
	HostMap HostMap
	// Seams (nil → real implementations): the model decider, the digest
	// lookup, the cutoff lookup.
	NewDecider func(DeciderSettings) httpeval.Decider
	Digest     func(ctx context.Context, s DeciderSettings) (string, error)
	Cutoff     func(model, digest string) (float64, bool)
}

// StatusCompleted is the status of a link run that wrote its set.
const StatusCompleted = "completed"

// Reasons the model is unavailable, as printed in the summary.
const (
	ReasonCannotConnect = httpeval.ReasonCannotConnect
	ReasonModelNotFound = httpeval.ReasonModelNotFound
	ReasonNoRoute       = httpeval.ReasonNoRoute
	// ReasonOther is the note of a decider answer naming no candidate; it is
	// the text httpeval.ErrorReason gives an error without a reason.
	ReasonOther = "other error"
)

// unavailableReason is the printable reason of an ErrUnavailable answer:
// "model not found" when the service lacks the model, the no-route reason
// when it lacks the systemone route, else "cannot connect".
func unavailableReason(err error) string {
	switch r := httpeval.ErrorReason(err); r {
	case ReasonModelNotFound, ReasonNoRoute:
		return r
	}
	return ReasonCannotConnect
}

// Run is the workspace link step (research R5, R6, R8): under the catalog's
// HTTP link lock (a second step waits) it loads every member's stored facts,
// settles each call by the outcome rules (external, then Rules, then the
// model through the decision cache), and replaces the workspace's link set
// in one transaction with the run row. Model calls all happen before the
// write. On an error once the lock is held, the link set is left as it was,
// a failed run is recorded best-effort (Ruling R-i) and the error returned.
func Run(ctx context.Context, in Input) (Summary, error) {
	start := time.Now().UTC()
	if in.Catalog == nil {
		return Summary{}, errors.New("httplink: no catalog")
	}
	release, err := in.Catalog.LockHTTPLinks(ctx)
	if err != nil {
		return Summary{}, fmt.Errorf("httplink: %w", err)
	}
	defer release()

	sum, err := runLocked(ctx, in, start)
	if err != nil {
		recordFailure(in.Catalog, sum, start, err)
		return Summary{}, err
	}
	return sum, nil
}

// runLocked is Run's work under the lock. On error it returns the summary as
// far as it got.
func runLocked(ctx context.Context, in Input, start time.Time) (Summary, error) {
	sum := Summary{Workspace: in.Workspace, Trigger: in.Trigger, Members: map[string]MemberSummary{}}
	members, noFacts, err := loadMembers(ctx, in.Members)
	if err != nil {
		return sum, err
	}
	set, sum, err := compute(ctx, in, members, noFacts, in.Catalog.LookupHTTPDecisions, start)
	if err != nil {
		return sum, err
	}
	sum.DurationMS = time.Since(start).Milliseconds()
	raw, err := json.Marshal(sum)
	if err != nil {
		return sum, fmt.Errorf("httplink: marshal summary: %w", err)
	}
	id, err := in.Catalog.ReplaceHTTPLinks(ctx, set, storage.HTTPLinkRun{
		StartedAt: start, CompletedAt: time.Now().UTC(), Trigger: in.Trigger, Status: StatusCompleted, Summary: raw,
	})
	if err != nil {
		return sum, fmt.Errorf("httplink: %w", err)
	}
	sum.RunID = id
	return sum, nil
}

// recordFailure stores a failed run with the summary so far and the error,
// on a fresh context so a cancelled step is still recorded; a recording
// failure is only logged, the step's own error is what the caller gets.
func recordFailure(catalog *storage.DB, sum Summary, start time.Time, cause error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sum.Error = cause.Error()
	sum.DurationMS = time.Since(start).Milliseconds()
	raw, err := json.Marshal(sum)
	if err == nil {
		_, err = catalog.RecordFailedHTTPLinkRun(ctx, storage.HTTPLinkRun{
			StartedAt: start, CompletedAt: time.Now().UTC(), Trigger: sum.Trigger, Summary: raw,
		})
	}
	if err != nil {
		slog.Warn("httplink: recording the failed link run failed", "workspace", sum.Workspace, "error", err)
	}
}

// loaded is one member's stored facts.
type loaded struct {
	slug, commit string
	version      string // extractor version of the stored facts, e.g. "2.1"
	facts        httpeval.MemberFacts
}

// loadMembers reads each member's facts in slug order, calls sorted by id; a
// member without a pool, without fact tables or without a meta row is listed
// in noFacts.
func loadMembers(ctx context.Context, ms []Member) ([]loaded, []string, error) {
	sorted := append([]Member(nil), ms...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Slug < sorted[j].Slug })
	var out []loaded
	var noFacts []string
	for _, m := range sorted {
		if m.DB == nil {
			noFacts = append(noFacts, m.Slug)
			continue
		}
		rows, ok, err := m.DB.LoadHTTPFacts(ctx)
		if err != nil {
			return nil, nil, fmt.Errorf("httplink: load %s facts: %w", m.Slug, err)
		}
		if !ok {
			noFacts = append(noFacts, m.Slug)
			continue
		}
		f, err := httpeval.FactsFromRows(m.Slug, rows)
		if err != nil {
			return nil, nil, fmt.Errorf("httplink: %s facts: %w", m.Slug, err)
		}
		sort.SliceStable(f.Calls, func(i, j int) bool { return f.Calls[i].ID() < f.Calls[j].ID() })
		out = append(out, loaded{slug: m.Slug, commit: rows.Meta.CommitSHA, version: rows.Meta.ExtractorVersion, facts: f})
	}
	return out, noFacts, nil
}

// lookupFunc reads cached decisions by key.
type lookupFunc func(ctx context.Context, keys []string) (map[string]storage.HTTPDecisionRow, error)

// modelState is the model step's availability during a run.
type modelState struct {
	on, available bool
	digest        string
	reason        string
	cutoff        float64
	hasCutoff     bool
}

// availability asks for the model's digest once (not when the step is off).
func availability(ctx context.Context, in Input) modelState {
	if !in.Decider.On {
		return modelState{}
	}
	digest := in.Digest
	if digest == nil {
		digest = defaultDigest
	}
	d, err := digest(ctx, in.Decider)
	if err != nil {
		reason := ReasonCannotConnect
		if errors.Is(err, ErrModelNotFound) {
			reason = ReasonModelNotFound
		}
		return modelState{on: true, reason: reason}
	}
	cutoff := in.Cutoff
	if cutoff == nil {
		cutoff = Cutoff
	}
	c, ok := cutoff(in.Decider.Model, d)
	return modelState{on: true, available: true, digest: d, cutoff: c, hasCutoff: ok}
}

// defaultDigest reads the digest from the model service's tag list.
func defaultDigest(ctx context.Context, s DeciderSettings) (string, error) {
	if s.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, s.Timeout)
		defer cancel()
	}
	return ModelDigest(ctx, httpeval.NewModelClient(), s.Endpoint, s.Model)
}

// defaultDecider is the systemone decider of the configured model.
func defaultDecider(s DeciderSettings) httpeval.Decider {
	return &httpeval.Autotrust{Endpoint: s.Endpoint, Model: s.Model, HTTP: httpeval.NewModelClient(), Timeout: s.Timeout}
}

// pending is one call between the rule pass and the model pass.
type pending struct {
	m      *loaded
	placed string // member the host map places the call in, "" when none
	call   httpeval.Caller
	q      httpeval.Question
	cands  []httpeval.Endpoint
	ids    []string
	ext    string
	rule   string
	key    string // cache key; "" when the call does not reach the model
}

// compute settles every call and builds the link set and summary; it writes
// nothing. On error the summary holds what was reached. lookup is called at most once, with the keys of every call that
// reaches an available model.
func compute(ctx context.Context, in Input, members []loaded, noFacts []string, lookup lookupFunc, now time.Time) (storage.HTTPLinkSet, Summary, error) {
	sum := Summary{Workspace: in.Workspace, Trigger: in.Trigger, Members: map[string]MemberSummary{}}
	var allCfg []httpeval.ConfigValue
	var allEps []httpeval.Endpoint
	methods := map[string][]string{}
	for i := range members {
		m := &members[i]
		sum.Members[m.slug] = MemberSummary{FactsCommit: m.commit, PathStates: &PathStates{}, OpenReasons: &OpenReasons{},
			PathSources: hasPathSources(m.version), ValueSets: hasValueSets(m.version, m.facts.Calls)}
		allCfg = append(allCfg, m.facts.Config...)
		allEps = append(allEps, httpeval.ExpandEndpoints(m.slug, m.facts.Endpoints)...)
		addMethods(methods, m.slug, m.facts.Endpoints)
		sum.Redaction.ConfigDropped += m.facts.Metrics.ConfigDropped
		sum.Redaction.Stripped += m.facts.Metrics.Redaction.URLsStripped
		sum.Redaction.Masked += m.facts.Metrics.Redaction.ExcerptRedactions
	}
	for _, s := range noFacts {
		sum.Members[s] = MemberSummary{NoFacts: true}
	}
	hosts := httpeval.ConfigHosts(allCfg)
	for h := range in.HostMap.Hosts() {
		hosts[h] = true
	}
	sum.HostMap = HostMapSummary{Declared: in.HostMap.Declared(), Entries: in.HostMap.Entries()}
	epsByMember := map[string][]httpeval.Endpoint{}
	for _, e := range allEps {
		epsByMember[e.Member] = append(epsByMember[e.Member], e)
	}
	rules := httpeval.NewRules(allCfg)
	red := httpeval.NewRedactor()
	version := httpeval.FactsVersion()

	ms := availability(ctx, in)
	prune := ms.available

	// Rule pass: external host, then Rules; the rest get a cache key.
	var calls []pending
	var keys []string
	for i := range members {
		m := &members[i]
		for _, cl := range m.facts.Calls {
			p := pending{m: m, call: cl, ext: ExternalHost(cl, hosts)}
			eps := allEps
			if cl.Res != nil {
				if mem, ok := in.HostMap.Place(*cl.Res); ok {
					p.placed, eps = mem, epsByMember[mem]
				}
			}
			if p.ext == "" {
				cfg := m.facts.Config
				p.cands, p.ids = httpeval.DedupeByIdentity(httpeval.Shortlist(cl, cfg, eps))
				p.q = httpeval.BuildQuestion(cl, cfg, p.cands, hosts, red)
				if a := rules.Decide(ctx, p.q); a.Choice != httpeval.NoneChoice {
					p.rule = httpeval.IdentityOf(a.Choice, p.cands, p.ids)
				}
				if p.rule == "" && ms.available && len(p.cands) > 0 {
					p.key = CacheKey(KeyInput{
						Version: version, PromptVersion: httpeval.DeciderPromptVersion,
						Model: in.Decider.Model, Digest: ms.digest,
						CallerMaterial: httpeval.CallerMaterial(p.q), Candidates: keyCandidates(p.ids, methods),
					})
					keys = append(keys, p.key)
				}
			}
			calls = append(calls, p)
		}
	}
	cached := map[string]storage.HTTPDecisionRow{}
	if len(keys) > 0 {
		var err error
		if cached, err = lookup(ctx, keys); err != nil {
			return storage.HTTPLinkSet{}, sum, fmt.Errorf("httplink: %w", err)
		}
	}

	// Model pass, in member then call id order.
	var set storage.HTTPLinkSet
	used := map[string]storage.HTTPDecisionRow{}
	var usedOrder []string
	useDecision := func(d storage.HTTPDecisionRow) {
		if _, ok := used[d.Key]; !ok {
			usedOrder = append(usedOrder, d.Key)
		}
		used[d.Key] = d
	}
	var decider httpeval.Decider
	breaker := Breaker{Limit: BreakerLimit}
	for _, p := range calls {
		oin := Inputs{ExternalHost: p.ext, RuleMatch: p.rule, Cutoff: ms.cutoff, HasCutoff: ms.hasCutoff}
		var dec *storage.HTTPDecisionRow
		decidedAt := now
		if p.ext == "" && p.rule == "" && len(p.cands) > 0 {
			hit, isHit := cached[p.key]
			switch {
			case !ms.on:
				oin.Model = ModelOff
			case p.key != "" && isHit:
				sum.Decisions.Reused++
				dec, decidedAt = &hit, hit.DecidedAt
				useDecision(hit)
				oin.Model, oin.Answer = ModelAnswered, ModelAnswer{Choice: hit.Choice, Score: hit.Score}
			case !ms.available:
				oin.Model = ModelUnavailable
			default:
				if decider == nil {
					newDecider := in.NewDecider
					if newDecider == nil {
						newDecider = defaultDecider
					}
					decider = newDecider(in.Decider)
				}
				ans := decide(ctx, decider, p.q, in.Decider.Timeout)
				switch {
				case ans.Err != nil && errors.Is(ans.Err, httpeval.ErrUnavailable):
					ms.available, ms.reason = false, unavailableReason(ans.Err)
					oin.Model = ModelUnavailable
				case ans.Err != nil:
					sum.Decisions.Errors++
					oin.Model, oin.Answer = ModelAnswered, ModelAnswer{ErrReason: httpeval.ErrorReason(ans.Err)}
					if breaker.Record(ans.Err) {
						ms.available, ms.reason = false, TrippedReason
					}
				default:
					breaker.Record(nil)
					choice := httpeval.NoneChoice
					if ans.Choice != httpeval.NoneChoice {
						choice = httpeval.IdentityOf(ans.Choice, p.cands, p.ids)
					}
					if choice == "" {
						// Autotrust refuses a choice outside the options, so
						// this is a decider fault: an error, not a decision.
						sum.Decisions.Errors++
						oin.Model, oin.Answer = ModelAnswered, ModelAnswer{ErrReason: ReasonOther}
						break
					}
					sum.Decisions.Sent++
					// Evidence is the material of the unfitted question: the
					// decider may drop config values to fit the model's input,
					// so it can show slightly more config than was sent, never
					// less redacted (every text in it was redacted upstream).
					d := storage.HTTPDecisionRow{Key: p.key, Choice: choice, Score: ans.Probs[ans.Choice],
						Model: in.Decider.Model, ModelDigest: ms.digest, Material: httpeval.PromptMaterial(p.q), DecidedAt: now}
					dec = &d
					useDecision(d)
					oin.Model, oin.Answer = ModelAnswered, ModelAnswer{Choice: d.Choice, Score: d.Score}
				}
			}
		}
		o := Classify(oin)
		if p.ext == "" && p.rule == "" && len(p.cands) == 0 {
			// No endpoint to choose from: plainly unresolved, with no model
			// question, note or decision (research R5 step 4).
			o = Outcome{Label: Unresolved}
		}
		sum.Counts.add(o.Label)
		var res httpeval.Resolution
		if p.call.Res != nil {
			res = *p.call.Res
		}
		if res.State == httpeval.StateResolved || res.Closed {
			// The text rules may resolve a call whose value set stayed open:
			// only an open call carries an open reason.
			res.OpenReason = ""
		}
		if mem := sum.Members[p.m.slug]; mem.PathStates != nil {
			mem.PathStates.add(res.State)
			mem.OpenReasons.add(res.OpenReason)
		}
		row := storage.HTTPLinkCallRow{
			Repo: p.m.slug, FilePath: p.call.File, Line: p.call.Line, SymbolName: p.call.Symbol, SymbolScip: p.call.SymbolScip,
			Language: p.call.Language, Method: p.call.Method, URLExpr: p.call.URLExpr,
			Outcome: string(o.Label), EndpointIdentity: o.EndpointIdentity, ExternalHost: o.ExternalHost,
			Provenance: o.Provenance, ConfidenceClass: o.Class, Confidence: o.Confidence, ModelNote: o.Note,
			FactsCommit: p.m.commit, DecidedAt: decidedAt, Candidates: p.ids,
			PathState: res.State, PathSource: res.Source, PathSourceName: res.SourceName, PathPatterns: pathPatterns(res), PathValues: pathValues(res), PathOpenReason: res.OpenReason,
			PlacedRepo: p.placed,
		}
		if dec != nil {
			row.Model, row.ModelDigest, row.Evidence = dec.Model, dec.ModelDigest, dec.Material
		}
		set.Calls = append(set.Calls, row)
	}
	if err := ctx.Err(); err != nil {
		return storage.HTTPLinkSet{}, sum, fmt.Errorf("httplink: %w", err)
	}
	for _, k := range usedOrder {
		set.Decisions = append(set.Decisions, used[k])
	}
	// Only a run that looked up every call's key may prune the cache: with
	// the model off or down at lookup no key was computed, and pruning would
	// empty the cache (Ruling R-l). A breaker trip later in the run still
	// prunes, since every key was looked up once.
	set.PruneDecisions = prune

	for _, m := range members {
		for _, fe := range m.facts.Endpoints {
			norm := fe.Norm
			if norm == "" {
				norm = httpeval.Normalize(fe.Template)
			}
			set.Endpoints = append(set.Endpoints, storage.HTTPLinkEndpointRow{
				Identity: httpeval.EndpointIdentity(m.slug, fe.Key), Repo: m.slug, Language: fe.Language, Methods: fe.Methods,
				Norm: norm, ShownTemplate: fe.ShownTemplate, ShownHandler: fe.ShownHandler, HandlerScip: fe.HandlerScip,
				FilePath: fe.File, Line: fe.Line, FactsCommit: m.commit, Template: fe.Template,
			})
		}
	}

	rc := red.Counts()
	sum.Redaction.Stripped += rc.URLsStripped
	sum.Redaction.Masked += rc.ExcerptRedactions
	sum.Model = ModelSummary{Name: in.Decider.Model, Digest: ms.digest, Enabled: ms.on, Available: ms.available, Reason: ms.reason}
	if ms.hasCutoff {
		c := ms.cutoff
		sum.Model.Cutoff = &c
	}
	return set, sum, nil
}

// hasPathSources reports whether facts of the extractor version (the stored
// "<extractor>.<redactor>" string) record a path source: version 1 did not.
func hasPathSources(version string) bool {
	major, _, _ := strings.Cut(version, ".")
	n, err := strconv.Atoi(major)
	return err == nil && n >= 2 // an unreadable version counts as old: the member is named for a re-index
}

// hasValueSets reports whether a member's facts carry value sets: the
// extractor version is 3 or later and the member has no calls or at least one
// call was extracted with a value source. Facts of version 3 from an indexer
// without a value source have none.
func hasValueSets(version string, calls []httpeval.Caller) bool {
	major, _, _ := strings.Cut(version, ".")
	n, err := strconv.Atoi(major)
	if err != nil || n < 3 {
		return false
	}
	if len(calls) == 0 {
		return true
	}
	for _, c := range calls {
		if c.Res != nil && c.Res.ValueSets {
			return true
		}
	}
	return false
}

// decide asks the decider one question within the per-decision timeout.
func decide(ctx context.Context, d httpeval.Decider, q httpeval.Question, timeout time.Duration) httpeval.Answer {
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	return d.Decide(ctx, q)
}

// pathPatterns is the patterns stored for a call: every pattern of a closed
// value set, else the one text-rule pattern.
func pathPatterns(res httpeval.Resolution) []string {
	if res.Closed {
		return res.Patterns
	}
	if res.Pattern == "" {
		return nil // a resolved call, or an open one whose pattern is all `*`
	}
	return []string{res.Pattern}
}

// pathValues is the value count of a closed set, 0 (stored NULL) when open.
func pathValues(res httpeval.Resolution) int {
	if res.Closed {
		return len(res.Values)
	}
	return 0
}
