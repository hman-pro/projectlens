package httpeval

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

// deciderNames are the recognised --deciders names, in report order.
var deciderNames = []string{"rules", "qwen", "autotrust"}

// RunInput is what Assemble needs besides the corpus. UseRules adds the rules
// decider, built over every member's config values. Extra holds the model
// deciders. A decider answering ErrUnavailable is asked nothing more, appears
// in the report as unavailable, and is passed once to Unavailable (when set)
// with the reason. After a complete run, Errors (when set) is called once per
// available decider whose answers had errors, in decider order, with each
// distinct printable reason (ErrorReason) and its count. Timeout bounds each
// decision (0 means none). After the run, Capped (when set) is called once
// per decider that implements CapStats() and shortened at least one question.
type RunInput struct {
	Workspace   string
	Cases       CaseFile
	UseRules    bool
	Extra       []Decider
	Unavailable func(name string, err error)
	Errors      func(name string, reasons []ReasonCount)
	Capped      func(name string, s CapStats)
	// Fitted, when set, is called after the run once per available decider
	// with a non-zero fitted, refitted or too-large count, with its settings
	// and fit counts, in decider order.
	Fitted  func(name string, s DeciderSettings)
	Timeout time.Duration
	// Oracle puts each case's expected endpoint among the first OracleSlots
	// candidates of its question (spec 008), so deciders are measured apart
	// from retrieval. CallerInfo.Shortlist keeps the real shortlist.
	Oracle bool
	// Placement is the host map and external-host rule of the link step; the
	// coverage figures use them exactly as the callers answer does.
	Placement Placement
	// Facts, when non-nil, are the members' stored HTTP facts (see
	// LoadStoredFacts): the run scores their prepared callers (value sets
	// included), endpoints and config instead of re-extracting from text.
	Facts map[string]MemberFacts
	// Aliased, when set, is called once with the number of cases whose
	// expected endpoint was moved to its stored fold representative.
	Aliased func(n int)
	// Reextract is set by the command for the text path; it only selects
	// whether Evaluate loads Facts.
	Reextract bool
}

// capReporter is a decider that can say how often an option limit shortened a question.
type capReporter interface{ CapStats() CapStats }

// wholeFile is the span of a file's lines, used for code outside every symbol.
func wholeFile(f FileText) Span { return Span{File: f.Path, Start: 1, End: len(f.Lines)} }

// spanOf is the innermost symbol span around line, else the whole file.
func spanOf(f FileText, line int) Span {
	if s, ok := f.Enclosing(line); ok {
		return Span{File: f.Path, Start: s.Start, End: s.End}
	}
	return wholeFile(f)
}

// Assemble extracts endpoints (with their redacted display forms) and callers
// from the corpus, keeps the callers named in the live cases, builds each
// one's shortlist and Question (Config is the caller member's own config
// values), runs the deciders and scores them. Stale detection is the
// scorer's: it gets every extracted caller and endpoint. A cancelled ctx is
// an error and no report.
func Assemble(ctx context.Context, c *Corpus, in RunInput) (Report, error) {
	var eps []Endpoint
	var epSpans map[string]Span
	var firstEP map[string]Endpoint
	var callers []Caller
	valueSets := false
	redaction := func() RedactionCounts { return c.Redactor.Counts() }
	if in.Facts != nil {
		// The corpus load redacted this run's config again; the stored facts
		// carry the index-time counts, so add only what happens from here.
		snap := c.Redactor.Counts()
		var cc *Corpus
		cc, eps, epSpans, firstEP, callers = extractStored(c, in.Facts)
		var aliased int
		in.Cases, aliased = aliasCases(c, in.Cases, firstEP)
		if in.Aliased != nil && aliased > 0 {
			in.Aliased(aliased)
		}
		c = cc
		valueSets = anyValueSets(callers)
		base := storedRedaction(in.Facts)
		redaction = func() RedactionCounts {
			r := c.Redactor.Counts()
			return RedactionCounts{URLsStripped: base.URLsStripped + r.URLsStripped - snap.URLsStripped,
				ExcerptRedactions: base.ExcerptRedactions + r.ExcerptRedactions - snap.ExcerptRedactions}
		}
	} else {
		eps, epSpans, firstEP, callers = extractAll(c, nil)
	}
	if in.Oracle {
		if err := oracleConflicts(in.Cases, epSpans, callers); err != nil {
			return Report{}, err
		}
	}

	cfgOf := map[string][]ConfigValue{}
	for _, v := range c.Config {
		cfgOf[v.Member] = append(cfgOf[v.Member], v)
	}
	// A caller is asked about only for a live case: a case whose expected
	// endpoint is gone is stale and excluded from scoring, so asking a model
	// about it would cost a request for nothing.
	named := map[string]bool{}
	// expectOf is last-wins while the first-extracted-endpoint map is
	// first-wins; they cannot disagree on a caller's answer only because
	// oracleConflicts has already refused callers with different answers.
	expectOf := map[string]string{} // oracle: a named caller's expected id
	for _, cs := range in.Cases.Cases {
		if _, ok := epSpans[cs.Expect]; ok || cs.Expect == NoneChoice {
			named[cs.Caller] = true
			expectOf[cs.Caller] = cs.Expect
		}
	}

	placed := 0
	infos := make(map[string]CallerInfo, len(callers))
	var questions []Question
	hostSet := configHosts(c.Config) // the host set NewRules(c.Config) decides with
	for _, cl := range callers {
		id := cl.ID()
		info := CallerInfo{Spans: callerSpans(c, cl)}
		if named[id] {
			cfg := cfgOf[cl.Member]
			real := Shortlist(cl, cfg, eps)
			for _, e := range real {
				info.Shortlist = append(info.Shortlist, e.ID())
			}
			cands := real
			if want, ok := firstEP[expectOf[id]]; in.Oracle && ok {
				var ok bool
				if cands, ok = placeAnswer(real, want, id); ok {
					placed++
				}
			}
			questions = append(questions, BuildQuestion(cl, cfg, cands, hostSet, c.Redactor))
		}
		infos[id] = info
	}

	var deciders []Decider
	if in.UseRules {
		deciders = append(deciders, NewRules(c.Config))
	}
	deciders = append(deciders, in.Extra...)
	var inputs []DeciderInput
	type errSummary struct {
		name    string
		reasons []ReasonCount
	}
	var summaries []errSummary
	type capSummary struct {
		name  string
		stats CapStats
	}
	var caps []capSummary
	type fitSummary struct {
		name string
		s    DeciderSettings
	}
	var fits []fitSummary
	for _, d := range deciders {
		answers, gone, err := decideAll(ctx, d, questions, in.Timeout)
		if err != nil {
			return Report{}, err
		}
		di := DeciderInput{Name: d.Name(), Available: gone == nil, Kind: kindOf(d), Answers: answers}
		if sr, ok := d.(settingsReporter); ok {
			di.Settings = sr.Settings()
		}
		if gone == nil && (di.Settings.Fitted+di.Settings.Refitted+di.Settings.TooLarge) > 0 {
			fits = append(fits, fitSummary{d.Name(), di.Settings})
		}
		if gone != nil {
			// An unavailable decider decided nothing: keep its model and
			// limits, drop the counts it made before the service failed.
			di.Settings.Asked, di.Settings.Fitted, di.Settings.Refitted = 0, 0, 0
			di.Settings.TooLarge, di.Settings.Capped = 0, 0
			di.Answers = nil
			if in.Unavailable != nil {
				in.Unavailable(d.Name(), gone)
			}
		}
		// An unavailable decider decided nothing, so its cap is not reported.
		if c, ok := d.(capReporter); ok && gone == nil {
			if st := c.CapStats(); st.Capped > 0 {
				caps = append(caps, capSummary{d.Name(), st})
			}
		}
		if rs := errorReasons(di.Answers); len(rs) > 0 {
			summaries = append(summaries, errSummary{d.Name(), rs})
		}
		inputs = append(inputs, di)
	}
	if in.Errors != nil {
		for _, s := range summaries {
			in.Errors(s.name, s.reasons)
		}
	}
	if in.Fitted != nil {
		for _, f := range fits {
			in.Fitted(f.name, f.s)
		}
	}
	if in.Capped != nil {
		for _, c := range caps {
			in.Capped(c.name, c.stats)
		}
	}

	rep := Score(ScoreInput{
		Workspace: in.Workspace, Cases: in.Cases.Cases, Callers: infos, Endpoints: epSpans,
		Stats: c.Stats, Redaction: redaction(), Deciders: inputs,
		Coverage:  measureCoverage(ctx, c, callers, eps, firstEP, in.Cases.Cases, in.Placement),
		ValueSets: valueSets,
	})
	rep.Totals.Oracle = in.Oracle
	rep.Totals.OraclePlaced = placed
	return rep, nil
}

// BuildQuestion is the Question Assemble asks about caller cl: its member's
// config values, the given candidates, and the redacted resolved path with its
// mode (strict with hosts, else host-unchecked, else the tail). The workspace
// link step builds its questions with it too (FR-027), so eval-http measures
// the questions the link step asks.
func BuildQuestion(cl Caller, cfg []ConfigValue, cands []Endpoint, hosts map[string]bool, red *Redactor) Question {
	resolved, mode, ok := questionPath(cl, cfg, hosts)
	if ok {
		resolved = red.Path(resolved)
	}
	return Question{Caller: cl, Config: cfg, Candidates: cands, resolved: resolved, resolvedMode: mode}
}

// questionPath is the unredacted path a Question shows for the caller and how
// it was obtained: the strict path (hosts checked), else the path with the
// host check off, else the tail after an unresolved base. ok is false when
// none resolves.
func questionPath(cl Caller, cfg []ConfigValue, hosts map[string]bool) (string, resolvedMode, bool) {
	if p, ok := resolvePath(cl, cfg, hosts); ok {
		return p, resolvedStrict, true
	}
	if p, ok := resolvePath(cl, cfg, nil); ok {
		return p, resolvedUnchecked, true
	}
	if p, ok := pathTail(cl); ok {
		return p, resolvedTail, true
	}
	return "", resolvedStrict, false
}

// extractAll extracts the corpus's endpoints (with their redacted display
// forms, redacted once per endpoint so the counts do not grow with every
// prompt or file that shows it), each endpoint's span (the last extracted
// wins), the first extracted endpoint per id, and every caller.
func extractAll(c *Corpus, src ValueSource) ([]Endpoint, map[string]Span, map[string]Endpoint, []Caller) {
	var eps []Endpoint
	first := map[string]Endpoint{}
	var raw []RawCall
	epSpans := map[string]Span{}
	var all []Endpoint
	for _, f := range c.Files {
		all = append(all, ExtractEndpoints(f)...)
		raw = append(raw, ExtractCalls(f)...)
	}
	all = composePrefixes(c.Files, all)
	fileOf := map[[2]string]FileText{}
	for _, f := range c.Files {
		fileOf[[2]string{f.Member, f.Path}] = f
	}
	for _, e := range all {
		e.ShownTemplate, e.ShownHandler = c.Redactor.Excerpt(e.Template), c.Redactor.Excerpt(e.Handler)
		eps = append(eps, e)
		epSpans[e.ID()] = spanOf(fileOf[[2]string{e.Member, e.File}], e.Line)
		if _, seen := first[e.ID()]; !seen {
			first[e.ID()] = e
		}
	}
	callers := BuildCallers(c, raw)
	consts := buildPathConsts(c.Files)
	for i := range callers {
		cl := &callers[i]
		cl.consts = consts[cl.Member]
		if w := cl.Wrapper; w != nil {
			if wf, ok := c.file(w.Member, w.File); ok {
				cl.wscope = scopeAt(wf, w.Line)
			}
		}
		if f, ok := c.file(cl.Member, cl.File); ok {
			cl.scope = scopeAt(f, cl.Line)
			cl.fn = fnInfoAt(f, cl.Line)
			cl.locals = localPathTexts(f, *cl)
		}
	}
	attachValueSets(callers, src)
	PrepareCallers(callers, c.Config, c.Redactor)
	return eps, epSpans, first, callers
}

// Shortlists lists every caller of the corpus in id order, each with its
// shortlist of at most size endpoints (0: every endpoint; against the caller
// member's own config values), for the candidates file. No decider runs.
func Shortlists(c *Corpus, size int, src ValueSource) ([]Caller, map[string][]Endpoint) {
	eps, _, _, callers := extractAll(c, src)
	return shortlistsOf(callers, c.Config, eps, size)
}

// storedShortlists is Shortlists over each member's stored facts (spec 011
// R12): the stored callers, endpoints and config the link step reads.
func storedShortlists(c *Corpus, facts map[string]MemberFacts, size int) ([]Caller, map[string][]Endpoint) {
	cc, eps, _, _, callers := extractStored(c, facts)
	return shortlistsOf(callers, cc.Config, eps, size)
}

// shortlistsOf sorts callers by id and lists each one's shortlist of at most
// size endpoints against its member's config values.
func shortlistsOf(callers []Caller, cfg []ConfigValue, eps []Endpoint, size int) ([]Caller, map[string][]Endpoint) {
	cfgOf := map[string][]ConfigValue{}
	for _, v := range cfg {
		cfgOf[v.Member] = append(cfgOf[v.Member], v)
	}
	sort.SliceStable(callers, func(i, j int) bool { return callers[i].ID() < callers[j].ID() })
	short := make(map[string][]Endpoint, len(callers))
	for _, cl := range callers {
		short[cl.ID()] = ShortlistN(cl, cfgOf[cl.Member], eps, size)
	}
	return callers, short
}

// LoadShortlists loads the corpus of every member and lists every caller with
// its shortlist: from the members' stored facts (as the link step reads
// them; a member without current facts is an error), or, with reextract,
// from the checkout text without value sets. The returned warnings come from
// the corpus load.
func LoadShortlists(ctx context.Context, members []MemberSource, size int, reextract bool) ([]Caller, map[string][]Endpoint, []string, error) {
	var facts map[string]MemberFacts
	if !reextract {
		var err error
		if facts, err = LoadStoredFacts(ctx, members); err != nil {
			return nil, nil, nil, err
		}
	}
	c, err := LoadCorpus(ctx, members, NewRedactor())
	if err != nil {
		return nil, nil, nil, fmt.Errorf("eval-http: %w", err)
	}
	if reextract {
		callers, short := Shortlists(c, size, nil)
		return callers, short, c.Warnings, nil
	}
	callers, short := storedShortlists(c, facts, size)
	return callers, short, c.Warnings, nil
}

// callerSpans are the enclosing symbol spans of the caller and, for a wrapper
// call, of its wrapper raw call. Top-level code gets the whole file.
func callerSpans(c *Corpus, cl Caller) []Span {
	var out []Span
	if f, ok := c.file(cl.Member, cl.File); ok {
		if cl.Symbol == TopLevel {
			out = append(out, wholeFile(f))
		} else {
			out = append(out, spanOf(f, cl.Line))
		}
	}
	if w := cl.Wrapper; w != nil {
		if f, ok := c.file(w.Member, w.File); ok {
			out = append(out, spanOf(f, w.Line))
		}
	}
	return out
}

// decideAll asks d every question once. An answer wrapping ErrUnavailable
// stops it: that error is returned as gone and no further question is asked.
// A cancelled ctx (Ctrl-C, SIGTERM) stops the whole run: err says it was
// interrupted, and the answers so far are dropped rather than scored, since
// every remaining decision would fail with "context canceled" (FR-021a).
func decideAll(ctx context.Context, d Decider, qs []Question, timeout time.Duration) (answers map[string]Answer, gone, err error) {
	interrupted := func() error { return fmt.Errorf("eval-http: interrupted: %w", ctx.Err()) }
	out := make(map[string]Answer, len(qs))
	for _, q := range qs {
		if ctx.Err() != nil {
			return nil, nil, interrupted()
		}
		dctx, cancel := ctx, context.CancelFunc(func() {})
		if timeout > 0 {
			dctx, cancel = context.WithTimeout(ctx, timeout)
		}
		start := time.Now()
		a := d.Decide(dctx, q)
		cancel()
		if ctx.Err() != nil {
			return nil, nil, interrupted()
		}
		if errors.Is(a.Err, ErrUnavailable) {
			return nil, a.Err, nil
		}
		if a.Latency == 0 {
			a.Latency = time.Since(start)
		}
		out[q.Caller.ID()] = a
	}
	return out, nil, nil
}

// errorReasons counts the answers' decision errors by printable reason, most
// frequent first, then by reason.
func errorReasons(answers map[string]Answer) []ReasonCount {
	n := map[string]int{}
	for _, a := range answers {
		if a.Err != nil {
			n[ErrorReason(a.Err)]++
		}
	}
	out := make([]ReasonCount, 0, len(n))
	for r, c := range n {
		out = append(out, ReasonCount{Reason: r, N: c})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].N != out[j].N {
			return out[i].N > out[j].N
		}
		return out[i].Reason < out[j].Reason
	})
	return out
}

// kindOf is the decider's own confidence kind. Only the model deciders
// report one; they implement Kinded.
func kindOf(d Decider) string {
	if k, ok := d.(Kinded); ok {
		return k.ConfidenceKind()
	}
	return "none"
}

// Kinded is implemented by deciders that report a confidence
// ("probability" or "self_reported").
type Kinded interface{ ConfidenceKind() string }

// Evaluate loads the corpus of every member and runs Assemble. The returned
// warnings come from the corpus load.
func Evaluate(ctx context.Context, members []MemberSource, in RunInput) (Report, []string, error) {
	if !in.Reextract && in.Facts == nil {
		facts, err := LoadStoredFacts(ctx, members)
		if err != nil {
			return Report{}, nil, err
		}
		in.Facts = facts
	}
	c, err := LoadCorpus(ctx, members, NewRedactor())
	if err != nil {
		return Report{}, nil, fmt.Errorf("eval-http: %w", err)
	}
	rep, err := Assemble(ctx, c, in)
	if err != nil {
		return Report{}, nil, err
	}
	return rep, c.Warnings, nil
}

// ParseDeciders splits a comma list into recognised names, rejecting unknown
// ones with an error that lists the valid names.
func ParseDeciders(list string) ([]string, error) {
	seen := map[string]bool{}
	var out []string
	for _, n := range splitComma(list) {
		if !contains(deciderNames, n) {
			return nil, fmt.Errorf("unknown decider %q (valid: %s)", n, joinComma(deciderNames))
		}
		if !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no decider named (valid: %s)", joinComma(deciderNames))
	}
	sort.SliceStable(out, func(i, j int) bool { return idx(deciderNames, out[i]) < idx(deciderNames, out[j]) })
	return out, nil
}

func splitComma(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func joinComma(s []string) string { return strings.Join(s, ", ") }

func contains(s []string, v string) bool { return idx(s, v) >= 0 }

func idx(s []string, v string) int {
	for i, x := range s {
		if x == v {
			return i
		}
	}
	return -1
}
