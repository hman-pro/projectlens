package httpeval

import (
	"math"
	"sort"
	"time"
)

// Outcome is the result of one decider on one case.
type Outcome string

// The outcomes of a decider on a non-stale case.
const (
	CorrectLink  Outcome = "correct_link"
	WrongLink    Outcome = "wrong_link"
	Missed       Outcome = "missed"
	FalseLink    Outcome = "false_link"
	CorrectNone  Outcome = "correct_none"
	ErrorOutcome Outcome = "error"
)

// AllOutcomes lists every outcome in report order.
var AllOutcomes = []Outcome{CorrectLink, WrongLink, Missed, FalseLink, CorrectNone, ErrorOutcome}

// NoneChoice is the answer and expectation meaning "no endpoint".
const NoneChoice = "none"

// Span is a file line range (1-based, inclusive), e.g. an enclosing symbol.
type Span struct {
	File       string
	Start, End int
}

// CallerInfo is what Score needs to know about one extracted caller.
// Shortlist holds the candidate endpoint ids shown to deciders; Spans holds
// the enclosing symbol spans of the caller and, for a wrapper call, its wrapper.
type CallerInfo struct {
	Shortlist []string
	Spans     []Span
}

// DeciderInput is one decider's answers keyed by caller id. Kind is the
// decider's ConfidenceKind ("probability", "self_reported" or "none"). A
// decider reporting a single confidence puts it in Probs keyed by its Choice.
type DeciderInput struct {
	Name      string
	Available bool
	Kind      string
	Answers   map[string]Answer
	Settings  DeciderSettings
}

// ScoreInput is everything Score needs; it takes plain values, not a Corpus.
// Callers and Endpoints are keyed by candidate id (member:file:line); a case
// naming an id absent from them is stale. Endpoints holds each endpoint's
// enclosing symbol span.
type ScoreInput struct {
	Workspace string
	Cases     []Case
	Callers   map[string]CallerInfo
	Endpoints map[string]Span
	Stats     CorpusStats
	Redaction RedactionCounts
	Deciders  []DeciderInput
	// Coverage is each caller's coverage facts for its labelled endpoint,
	// keyed by caller id; a caller without an entry reads as unresolved and
	// not covered.
	Coverage map[string]CaseCoverage
	// ValueSets: the callers came from stored facts that carry value sets.
	ValueSets bool
}

// CaseCoverage is what eval-http measures about one case besides the decider's
// answer (spec 010 R7).
type CaseCoverage struct {
	PathState, PathSource string
	Covered               bool
	NotRuledOut           int
	WrongRuleMatch        bool
	// From the stored value set (spec 011): the closed set's patterns, the
	// reason an open set is open, and whether the call is in the labelled
	// endpoint's not-fit part.
	PathValues []string
	OpenReason string
	NotFit     bool
	// WrongRuleMatchSeveral: rules linked another endpoint on a several path.
	WrongRuleMatchSeveral bool
}

// Bucket is one calibration band on the chosen option's probability.
type Bucket struct {
	Lo, Hi  float64
	N       int
	Correct int
}

// CaseAnswer is one decider's answer to one live case. Choice is "" when the
// case was unanswered or errored; Score is the chosen option's probability, nil
// when the decider reports no confidence, none was given, or it is outside [0,1].
// Ids are member:file:line, never source text.
type CaseAnswer struct {
	Caller  string
	Expect  string
	Choice  string
	Score   *float64
	Outcome Outcome
	Tags    []string
	// The case's path and coverage facts (spec 010 R7); the same for every
	// decider. PathSource is "" for a resolved path.
	PathState, PathSource string
	Covered               bool
	NotRuledOut           int
	// WrongRuleMatch: the rules decider linked the call to another endpoint
	// and its path is resolved (spec 010 SC-001 sets these cases apart).
	WrongRuleMatch bool
	// PathValues, OpenReason and NotFit are CaseCoverage's (spec 011).
	PathValues []string
	OpenReason string
	NotFit     bool
	// WrongRuleMatchSeveral is CaseCoverage's.
	WrongRuleMatchSeveral bool
}

// DeciderScore is one decider's scores.
type DeciderScore struct {
	Name             string
	Available        bool
	Counts           map[Outcome]int
	Precision        float64
	Recall           float64
	ConfidenceKind   string
	Calibration      []Bucket
	CalibrationBelow int
	EvidenceValid    int
	EvidenceTotal    int // cited line ranges, not answers
	LatencyP50       time.Duration
	LatencyP95       time.Duration
	ByTag            map[string]map[Outcome]int
	Settings         DeciderSettings
	Cases            []CaseAnswer // every live case in case order; empty when unavailable
}

// Totals are the run-wide figures.
type Totals struct {
	Cases, Stale                                   int
	FilesSkippedChanged, FilesSkippedMissing       int
	ConfigDropped, URLsStripped, ExcerptRedactions int
	ShortlistRecall                                float64
	// Over the live link cases: how many there are, how many are covered (the
	// labelled endpoint is the call's link target, on its candidate list, or the
	// call cannot be ruled out for it) and the median and p90 size of the
	// labelled endpoints' cannot-be-ruled-out parts.
	LinkCases, Covered, NotRuledOutMedian, NotRuledOutP90, WrongRuleMatches int
	Oracle                                                                  bool // the run placed each answer on the candidate list
	OraclePlaced                                                            int  // answers moved into or added to the first OracleSlots candidates, one per caller
	// ValueSets: the calls were read from stored facts that carry value sets.
	ValueSets bool
	// Over the live link cases (spec 011 FR-022): their path states, the
	// reasons their open sets are open, and how many are in the labelled
	// endpoint's not-fit part.
	PathStates, OpenReasons map[string]int
	NotFitLinkCases         int
	// WrongRuleMatchesSeveral counts link cases where rules linked another
	// endpoint on a several path (SC-004); WrongRuleMatches keeps resolved only.
	WrongRuleMatchesSeveral int
}

// Report is the full result of a run.
type Report struct {
	Workspace string
	Totals    Totals
	Deciders  []DeciderScore
}

// Score scores every decider over the non-stale cases. A non-stale case with
// no answer from a decider counts as an error.
func Score(in ScoreInput) Report {
	var live []Case
	stale := 0
	for _, c := range in.Cases {
		if _, ok := in.Callers[c.Caller]; !ok {
			stale++
			continue
		}
		if c.Expect != NoneChoice {
			if _, ok := in.Endpoints[c.Expect]; !ok {
				stale++
				continue
			}
		}
		live = append(live, c)
	}

	links, hits := 0, 0
	for _, c := range live {
		if c.Expect == NoneChoice {
			continue
		}
		links++
		for _, id := range in.Callers[c.Caller].Shortlist {
			if id == c.Expect {
				hits++
				break
			}
		}
	}
	t := Totals{
		Cases: len(in.Cases), Stale: stale,
		FilesSkippedChanged: in.Stats.FilesSkippedChanged, FilesSkippedMissing: in.Stats.FilesSkippedMissing,
		ConfigDropped: in.Stats.ConfigDropped, ValueSets: in.ValueSets,
		PathStates: map[string]int{}, OpenReasons: map[string]int{},
		URLsStripped: in.Redaction.URLsStripped, ExcerptRedactions: in.Redaction.ExcerptRedactions,
	}
	if links > 0 {
		t.ShortlistRecall = float64(hits) / float64(links)
	}
	var sizes []int
	for _, c := range live {
		if c.Expect == NoneChoice {
			continue
		}
		cv := in.Coverage[c.Caller]
		t.LinkCases++
		if cv.Covered {
			t.Covered++
		}
		if cv.WrongRuleMatch {
			t.WrongRuleMatches++
		}
		if cv.WrongRuleMatchSeveral {
			t.WrongRuleMatchesSeveral++
		}
		state := cv.PathState
		if state == "" {
			state = StateUnresolved
		}
		t.PathStates[state]++
		if cv.OpenReason != "" {
			t.OpenReasons[cv.OpenReason]++
		}
		if cv.NotFit {
			t.NotFitLinkCases++
		}
		sizes = append(sizes, cv.NotRuledOut)
	}
	t.NotRuledOutMedian, t.NotRuledOutP90 = intPercentile(sizes, 0.5), intPercentile(sizes, 0.9)

	rep := Report{Workspace: in.Workspace, Totals: t}
	for _, d := range in.Deciders {
		rep.Deciders = append(rep.Deciders, scoreDecider(in, live, d))
	}
	return rep
}

func outcomeOf(c Case, a Answer, answered bool) Outcome {
	switch {
	case !answered || a.Err != nil:
		return ErrorOutcome
	case c.Expect == NoneChoice && a.Choice == NoneChoice:
		return CorrectNone
	case c.Expect == NoneChoice:
		return FalseLink
	case a.Choice == c.Expect:
		return CorrectLink
	case a.Choice == NoneChoice:
		return Missed
	default:
		return WrongLink
	}
}

func scoreDecider(in ScoreInput, live []Case, d DeciderInput) DeciderScore {
	s := DeciderScore{
		Name: d.Name, Available: d.Available, ConfidenceKind: d.Kind, Settings: d.Settings,
		Counts: map[Outcome]int{}, ByTag: map[string]map[Outcome]int{},
	}
	for _, o := range AllOutcomes {
		s.Counts[o] = 0
	}
	if d.Kind == "" {
		s.ConfidenceKind = "none"
	}
	withConf := s.ConfidenceKind != "none"
	if withConf {
		s.Calibration = []Bucket{{Lo: 0.5, Hi: 0.7}, {Lo: 0.7, Hi: 0.9}, {Lo: 0.9, Hi: 1.0}}
	}
	if !d.Available {
		return s
	}

	var lats []time.Duration
	links := 0
	for _, c := range live {
		a, answered := d.Answers[c.Caller]
		o := outcomeOf(c, a, answered)
		s.Counts[o]++
		for _, tag := range c.Tags {
			if s.ByTag[tag] == nil {
				s.ByTag[tag] = map[Outcome]int{}
			}
			s.ByTag[tag][o]++
		}
		if c.Expect != NoneChoice {
			links++
		}
		cv := in.Coverage[c.Caller]
		if cv.PathState == "" {
			cv.PathState = StateUnresolved
		}
		ca := CaseAnswer{Caller: c.Caller, Expect: c.Expect, Outcome: o, Tags: c.Tags,
			PathState: cv.PathState, PathSource: cv.PathSource, Covered: cv.Covered, NotRuledOut: cv.NotRuledOut, WrongRuleMatch: cv.WrongRuleMatch,
			PathValues: cv.PathValues, OpenReason: cv.OpenReason, NotFit: cv.NotFit,
			WrongRuleMatchSeveral: cv.WrongRuleMatchSeveral}
		if answered && a.Err == nil {
			ca.Choice = a.Choice
			if withConf {
				if p, ok := a.Probs[a.Choice]; ok && p >= 0 && p <= 1 {
					ca.Score = &p
				}
			}
		}
		s.Cases = append(s.Cases, ca)
		if !answered {
			continue
		}
		lats = append(lats, a.Latency)
		if a.Err != nil {
			continue
		}
		if withConf {
			if p, ok := a.Probs[a.Choice]; ok && p >= 0 && p <= 1 {
				correct := o == CorrectLink || o == CorrectNone
				if p < 0.5 {
					s.CalibrationBelow++
				} else {
					i := 0
					if p >= 0.9 {
						i = 2
					} else if p >= 0.7 {
						i = 1
					}
					s.Calibration[i].N++
					if correct {
						s.Calibration[i].Correct++
					}
				}
			}
		}
		for _, ev := range a.Evidence {
			s.EvidenceTotal++
			if evidenceValid(ev, in.Callers[c.Caller].Spans, a.Choice, in.Endpoints) {
				s.EvidenceValid++
			}
		}
	}
	cl := s.Counts[CorrectLink]
	if den := cl + s.Counts[WrongLink] + s.Counts[FalseLink]; den > 0 {
		s.Precision = float64(cl) / float64(den)
	}
	if links > 0 {
		s.Recall = float64(cl) / float64(links)
	}
	s.LatencyP50, s.LatencyP95 = percentile(lats, 0.5), percentile(lats, 0.95)
	return s
}

// evidenceValid reports whether ev lies inside one of the caller's spans or
// the chosen endpoint's enclosing symbol.
func evidenceValid(ev LineRef, callerSpans []Span, choice string, eps map[string]Span) bool {
	in := func(sp Span) bool {
		return sp.File == ev.File && ev.Start >= sp.Start && ev.End <= sp.End && ev.Start <= ev.End
	}
	for _, sp := range callerSpans {
		if in(sp) {
			return true
		}
	}
	if sp, ok := eps[choice]; ok {
		return in(sp)
	}
	return false
}

// percentile is the nearest-rank percentile; 0 for no samples.
func percentile(ds []time.Duration, p float64) time.Duration {
	if len(ds) == 0 {
		return 0
	}
	s := append([]time.Duration(nil), ds...)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	i := int(math.Ceil(p*float64(len(s)))) - 1
	if i < 0 {
		i = 0
	}
	return s[i]
}

// intPercentile is the nearest-rank percentile; 0 for no samples.
func intPercentile(xs []int, p float64) int {
	if len(xs) == 0 {
		return 0
	}
	s := append([]int(nil), xs...)
	sort.Ints(s)
	i := int(math.Ceil(p*float64(len(s)))) - 1
	return s[max(i, 0)]
}
