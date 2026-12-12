package httpeval

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

func memFile(member, path, lang, src string, syms ...SymbolSpan) FileText {
	return FileText{Member: member, Path: path, Language: lang, Lines: strings.Split(src, "\n"), Symbols: syms}
}

// twoMemberCorpus has a Go route in catalog-api, a Python caller in storefront
// with an absolute URL, and the catalog host known only to billing-api's config.
func twoMemberCorpus() *Corpus {
	goSrc := "package main\n\nfunc main() {\n\tmux.HandleFunc(\"GET /items/{id}\", getItem)\n}\n"
	pySrc := "import requests\n\n\ndef show():\n    return requests.get(\"http://catalog-api:8080/items/7\").json()\n"
	return &Corpus{
		Redactor: NewRedactor(),
		Files: []FileText{
			memFile("catalog-api", "main.go", "go", goSrc, SymbolSpan{ID: 1, Name: "main", Start: 3, End: 5}),
			memFile("storefront", "shop/c.py", "python", pySrc, SymbolSpan{ID: 2, Name: "show", Start: 4, End: 5}),
		},
		Config: []ConfigValue{{Member: "billing-api", File: "appsettings.json", Line: 4,
			Key: "Services.Catalog.BaseAddress", Value: "http://catalog-api:8080/"}},
	}
}

// TestAssembleRulesSeeAllMembersConfig: a host known only to another member's
// config is a workspace host, so the caller links instead of reading external.
func TestAssembleRulesSeeAllMembersConfig(t *testing.T) {
	c := twoMemberCorpus()
	cf := CaseFile{Cases: []Case{{Caller: "storefront:shop/c.py:5", Expect: "catalog-api:main.go:4", Tags: []string{"x"}}}}
	rep := mustAssemble(t, context.Background(), c, RunInput{Workspace: "w", Cases: cf, UseRules: true})
	if rep.Totals.Stale != 0 || len(rep.Deciders) != 1 {
		t.Fatalf("report %+v", rep)
	}
	if got := rep.Deciders[0].Counts[CorrectLink]; got != 1 {
		t.Fatalf("counts %v, want one correct_link", rep.Deciders[0].Counts)
	}
}

func TestAssembleStaleAndTopLevelSpan(t *testing.T) {
	c := twoMemberCorpus()
	cf := CaseFile{Cases: []Case{{Caller: "storefront:shop/gone.py:1", Expect: "none"}}}
	rep := mustAssemble(t, context.Background(), c, RunInput{Workspace: "w", Cases: cf, UseRules: true})
	if rep.Totals.Stale != 1 {
		t.Fatalf("stale = %d, want 1", rep.Totals.Stale)
	}
	f := c.Files[0]
	if sp := wholeFile(f); sp.Start != 1 || sp.End != len(f.Lines) || sp.File != "main.go" {
		t.Fatalf("whole-file span %+v", sp)
	}
}

// goneDecider answers every question ErrUnavailable, like a model endpoint
// without the route it needs.
type goneDecider struct{ asked int }

func (*goneDecider) Name() string           { return "autotrust" }
func (*goneDecider) ConfidenceKind() string { return "probability" }
func (g *goneDecider) Decide(context.Context, Question) Answer {
	g.asked++
	return Answer{Err: fmt.Errorf("autotrust: %w: route missing", ErrUnavailable)}
}

// TestAssembleUnavailableDecider: a decider whose first answer is
// ErrUnavailable is asked nothing more, reported once through Unavailable, and
// scored unavailable with zero counts and its own confidence kind.
func TestAssembleUnavailableDecider(t *testing.T) {
	c := twoMemberCorpus()
	c.Files = append(c.Files, memFile("storefront", "shop/top.py", "python",
		"import requests\nrequests.get(\"http://catalog-api:8080/items/7\")\n"))
	cf := CaseFile{Cases: []Case{
		{Caller: "storefront:shop/c.py:5", Expect: "catalog-api:main.go:4"},
		{Caller: "storefront:shop/top.py:2", Expect: "none"},
	}}
	g := &goneDecider{}
	var reported []string
	rep := mustAssemble(t, context.Background(), c, RunInput{Workspace: "w", Cases: cf, UseRules: true, Extra: []Decider{g},
		Unavailable: func(name string, err error) { reported = append(reported, name+": "+err.Error()) }})
	if g.asked != 1 {
		t.Errorf("asked %d questions, want 1 (none after unavailable)", g.asked)
	}
	if len(reported) != 1 || !strings.HasPrefix(reported[0], "autotrust: ") || !strings.Contains(reported[0], "route missing") {
		t.Errorf("reported %q, want one line for autotrust with the reason", reported)
	}
	if len(rep.Deciders) != 2 || !rep.Deciders[0].Available {
		t.Fatalf("deciders %+v", rep.Deciders)
	}
	d := rep.Deciders[1]
	if d.Name != "autotrust" || d.Available || d.ConfidenceKind != "probability" || len(d.Calibration) != 3 {
		t.Errorf("decider %+v, want autotrust unavailable, probability, three buckets", d)
	}
	for o, n := range d.Counts {
		if n != 0 {
			t.Errorf("count %s = %d, want 0", o, n)
		}
	}
	for _, b := range d.Calibration {
		if b.N != 0 || b.Correct != 0 {
			t.Errorf("bucket %+v, want empty", b)
		}
	}
}

// kindedDecider reports a confidence kind of its own.
type kindedDecider struct{ recordingDecider }

func (*kindedDecider) ConfidenceKind() string { return "self_reported" }

func TestAssembleKindFromDecider(t *testing.T) {
	c := twoMemberCorpus()
	cf := CaseFile{Cases: []Case{{Caller: "storefront:shop/c.py:5", Expect: "none"}}}
	rep := mustAssemble(t, context.Background(), c, RunInput{Workspace: "w", Cases: cf, UseRules: true,
		Extra: []Decider{&kindedDecider{}}})
	if k := rep.Deciders[0].ConfidenceKind; k != "none" {
		t.Errorf("rules kind %q, want none", k)
	}
	if d := rep.Deciders[1]; d.ConfidenceKind != "self_reported" || !d.Available {
		t.Errorf("decider %+v, want available self_reported", d)
	}
}

type recordingDecider struct {
	qs []Question
	ev []LineRef
}

func (*recordingDecider) Name() string { return "fake" }
func (r *recordingDecider) Decide(_ context.Context, q Question) Answer {
	r.qs = append(r.qs, q)
	return Answer{Choice: "none", Evidence: r.ev}
}

// TestAssembleExtraDecider pins Question.Config to the caller member's config
// and counts evidence on a top-level line as valid (whole-file span).
func TestAssembleExtraDecider(t *testing.T) {
	c := twoMemberCorpus()
	top := "import requests\nrequests.get(\"http://catalog-api:8080/items/7\")\n"
	c.Files = append(c.Files, memFile("storefront", "shop/top.py", "python", top))
	c.Config = append(c.Config, ConfigValue{Member: "storefront", File: "c.yaml", Line: 1, Key: "svc.url", Value: "http://x:1"})
	fake := &recordingDecider{ev: []LineRef{{File: "shop/top.py", Start: 1, End: 2}, {File: "shop/other.py", Start: 1, End: 1}}}
	cf := CaseFile{Cases: []Case{{Caller: "storefront:shop/top.py:2", Expect: "none"}}}
	rep := mustAssemble(t, context.Background(), c, RunInput{Workspace: "w", Cases: cf, Extra: []Decider{fake}})
	if len(fake.qs) != 1 {
		t.Fatalf("questions = %d, want 1", len(fake.qs))
	}
	for _, v := range fake.qs[0].Config {
		if v.Member != "storefront" {
			t.Errorf("Question.Config holds %s's value %s", v.Member, v.Key)
		}
	}
	if len(fake.qs[0].Config) != 1 {
		t.Errorf("config = %+v, want the one storefront value", fake.qs[0].Config)
	}
	d := rep.Deciders[0]
	if d.EvidenceTotal != 2 || d.EvidenceValid != 1 {
		t.Errorf("evidence valid/total = %d/%d, want 1/2", d.EvidenceValid, d.EvidenceTotal)
	}
}

// TestAssembleShownEndpointFields: an endpoint's display forms are redacted
// once, where endpoints are extracted; matching keeps the raw template; and
// the redaction counts grow by one per endpoint however many questions and
// deciders see it.
func TestAssembleShownEndpointFields(t *testing.T) {
	run := func(route string) (Report, []Question) {
		c := twoMemberCorpus()
		c.Files[0] = memFile("catalog-api", "main.go", "go",
			"package main\n\nfunc main() {\n\tmux.HandleFunc(\"GET "+route+"\", getItem)\n}\n",
			SymbolSpan{ID: 1, Name: "main", Start: 3, End: 5})
		c.Files = append(c.Files, memFile("storefront", "shop/top.py", "python",
			"import requests\nrequests.get(\"http://catalog-api:8080/items/8\")\n"))
		cf := CaseFile{Cases: []Case{
			{Caller: "storefront:shop/c.py:5", Expect: "catalog-api:main.go:4"},
			{Caller: "storefront:shop/top.py:2", Expect: "catalog-api:main.go:4"},
		}}
		fake := &recordingDecider{}
		rep := mustAssemble(t, context.Background(), c, RunInput{Workspace: "w", Cases: cf, UseRules: true, Extra: []Decider{fake}})
		before := c.Redactor.Counts()
		for _, q := range fake.qs {
			PromptMaterial(q)
			PromptMaterial(q)
		}
		if after := c.Redactor.Counts(); after != before {
			t.Errorf("building prompts changed redaction counts %+v → %+v", before, after)
		}
		return rep, fake.qs
	}
	plain, _ := run("/items/{id}")
	rep, qs := run("/items/{id}?token=abc123")
	if len(qs) != 2 {
		t.Fatalf("questions = %d, want 2", len(qs))
	}
	for _, q := range qs {
		if len(q.Candidates) != 1 {
			t.Fatalf("candidates %+v, want the one route", q.Candidates)
		}
		e := q.Candidates[0]
		if e.Template != "/items/{id}?token=abc123" || e.ShownTemplate != "/items/{id}" || e.ShownHandler != e.Handler || e.Handler == "" {
			t.Errorf("endpoint template %q shown %q handler %q, want raw template kept and shown forms redacted",
				e.Template, e.ShownTemplate, e.ShownHandler)
		}
		if p := PromptMaterial(q); strings.Contains(p, "abc123") || strings.Contains(p, "token=") || !strings.Contains(p, "GET /items/{id}\n") {
			t.Errorf("prompt shows the raw template:\n%s", p)
		}
	}
	if got := rep.Deciders[0].Counts[CorrectLink]; got != 2 {
		t.Errorf("rules correct_link = %d, want 2 (matching uses the raw template)", got)
	}
	if d := rep.Totals.URLsStripped - plain.Totals.URLsStripped; d != 1 {
		t.Errorf("urls_stripped grew by %d, want 1 (once per endpoint)", d)
	}
	if d := rep.Totals.ExcerptRedactions - plain.Totals.ExcerptRedactions; d != 0 {
		t.Errorf("excerpt_redactions grew by %d, want 0", d)
	}
}

// TestShortlistsListEveryCaller: every extracted caller is listed, each with
// its shortlist of display-ready endpoints, in id order, and no model is asked.
func TestShortlistsListEveryCaller(t *testing.T) {
	c := twoMemberCorpus()
	c.Files = append(c.Files, memFile("storefront", "shop/top.py", "python",
		"import requests\nrequests.get(\"http://catalog-api:8080/items/7\")\n"))
	callers, short := Shortlists(c, ShortlistSize, nil)
	got := callerIDs(callers)
	if want := []string{"storefront:shop/c.py:5", "storefront:shop/top.py:2"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("callers %v, want %v", got, want)
	}
	for _, id := range got {
		if len(short[id]) != 1 || short[id][0].ID() != "catalog-api:main.go:4" || short[id][0].ShownTemplate == "" {
			t.Errorf("shortlist of %s = %+v, want the catalog route with a display template", id, short[id])
		}
	}
}

// cancelDecider cancels the run on its first question, as Ctrl-C would, and
// answers that question and every later one with the context's error.
type cancelDecider struct {
	cancel context.CancelFunc
	asked  int
}

func (*cancelDecider) Name() string { return "qwen" }
func (d *cancelDecider) Decide(ctx context.Context, _ Question) Answer {
	d.asked++
	d.cancel()
	return Answer{Err: fmt.Errorf("qwen: %w", ctx.Err())}
}

// TestAssembleInterrupted: a run cancelled mid-way is an error, not a report
// whose remaining cases count as errors (FR-021a); no question follows the
// cancellation.
func TestAssembleInterrupted(t *testing.T) {
	c := twoMemberCorpus()
	c.Files = append(c.Files, memFile("storefront", "shop/top.py", "python",
		"import requests\nrequests.get(\"http://catalog-api:8080/items/7\")\n"))
	cf := CaseFile{Cases: []Case{
		{Caller: "storefront:shop/c.py:5", Expect: "catalog-api:main.go:4"},
		{Caller: "storefront:shop/top.py:2", Expect: "none"},
	}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d := &cancelDecider{cancel: cancel}
	rep, err := Assemble(ctx, c, RunInput{Workspace: "w", Cases: cf, UseRules: true, Extra: []Decider{d}})
	if !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "eval-http: interrupted") {
		t.Fatalf("err = %v, want eval-http: interrupted wrapping context.Canceled", err)
	}
	if d.asked != 1 {
		t.Errorf("asked %d questions, want 1 (none after the cancellation)", d.asked)
	}
	if rep.Workspace != "" || len(rep.Deciders) != 0 {
		t.Errorf("report %+v, want none", rep)
	}
}

// TestAssembleCancelledBeforeRun: a context cancelled before any decider runs
// asks nothing and is an interruption.
func TestAssembleCancelledBeforeRun(t *testing.T) {
	c := twoMemberCorpus()
	cf := CaseFile{Cases: []Case{{Caller: "storefront:shop/c.py:5", Expect: "none"}}}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	fake := &recordingDecider{}
	if _, err := Assemble(ctx, c, RunInput{Workspace: "w", Cases: cf, Extra: []Decider{fake}}); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if len(fake.qs) != 0 {
		t.Errorf("asked %d questions after cancellation", len(fake.qs))
	}
}

// TestAssembleSkipsStaleCases: a case whose expected endpoint is gone is
// stale; its caller is not asked about (no model request for it).
func TestAssembleSkipsStaleCases(t *testing.T) {
	c := twoMemberCorpus()
	cf := CaseFile{Cases: []Case{{Caller: "storefront:shop/c.py:5", Expect: "catalog-api:main.go:99"}}}
	fake := &recordingDecider{}
	rep, err := Assemble(context.Background(), c, RunInput{Workspace: "w", Cases: cf, Extra: []Decider{fake}})
	if err != nil {
		t.Fatal(err)
	}
	if len(fake.qs) != 0 {
		t.Errorf("asked %d questions for a stale case, want 0", len(fake.qs))
	}
	if rep.Totals.Stale != 1 {
		t.Errorf("stale = %d, want 1", rep.Totals.Stale)
	}
}

func mustAssemble(t *testing.T, ctx context.Context, c *Corpus, in RunInput) Report {
	t.Helper()
	rep, err := Assemble(ctx, c, in)
	if err != nil {
		t.Fatalf("Assemble: %v", err)
	}
	return rep
}

// errDecider answers each question with the next error of errs (nil: none).
type errDecider struct {
	errs []error
	i    int
}

func (*errDecider) Name() string { return "qwen" }
func (d *errDecider) Decide(context.Context, Question) Answer {
	err := d.errs[d.i%len(d.errs)]
	d.i++
	if err == nil {
		return Answer{Choice: NoneChoice}
	}
	return Answer{Err: err}
}

// TestAssembleErrorSummary: after the run each decider with decision errors
// is summarised once: each distinct printable reason with its count, most
// frequent first. A decider without errors is not.
func TestAssembleErrorSummary(t *testing.T) {
	c := twoMemberCorpus()
	for _, f := range []string{"a", "b", "d"} {
		c.Files = append(c.Files, memFile("storefront", "shop/"+f+".py", "python",
			"import requests\nrequests.get(\"http://catalog-api:8080/items/7\")\n"))
	}
	cf := CaseFile{Cases: []Case{
		{Caller: "storefront:shop/c.py:5", Expect: "none"}, {Caller: "storefront:shop/a.py:2", Expect: "none"},
		{Caller: "storefront:shop/b.py:2", Expect: "none"}, {Caller: "storefront:shop/d.py:2", Expect: "none"},
	}}
	status := withReason("status 500", errors.New("POST x: status 500: REPLY"))
	d := &errDecider{errs: []error{status, fmt.Errorf("qwen: %w", context.DeadlineExceeded), status, nil}}
	type summary struct {
		name    string
		reasons []ReasonCount
	}
	var got []summary
	mustAssemble(t, context.Background(), c, RunInput{Workspace: "w", Cases: cf, UseRules: true, Extra: []Decider{d},
		Errors: func(name string, rs []ReasonCount) { got = append(got, summary{name, rs}) }})
	want := []summary{{"qwen", []ReasonCount{{"status 500", 2}, {"no answer within the time limit", 1}}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("summaries %+v, want %+v", got, want)
	}
}

// TestAssembleConnectionLostMidRun: a model host lost after it answered
// leaves the decider available with its earlier answers scored; the later
// cases are errors, summarised as "cannot connect".
func TestAssembleConnectionLostMidRun(t *testing.T) {
	c := twoMemberCorpus()
	c.Files = append(c.Files, memFile("storefront", "shop/top.py", "python",
		"import requests\nrequests.get(\"http://catalog-api:8080/items/7\")\n"))
	cf := CaseFile{Cases: []Case{
		{Caller: "storefront:shop/c.py:5", Expect: "none"},
		{Caller: "storefront:shop/top.py:2", Expect: "none"},
	}}
	s := newChatServer(t, chatContent(`{"choice":"none","confidence":0.5,"evidence":[]}`))
	q := newQwen(s.URL)
	q.HTTP = &http.Client{Transport: refusedAfter(1)}
	var unavailable []string
	var summary []ReasonCount
	rep := mustAssemble(t, context.Background(), c, RunInput{Workspace: "w", Cases: cf, Extra: []Decider{q},
		Unavailable: func(name string, err error) { unavailable = append(unavailable, name) },
		Errors:      func(_ string, rs []ReasonCount) { summary = rs }})
	d := rep.Deciders[0]
	if !d.Available || d.Counts[CorrectNone] != 1 || d.Counts[ErrorOutcome] != 1 || len(unavailable) != 0 {
		t.Errorf("decider %+v (unavailable %v), want available with one correct_none and one error", d, unavailable)
	}
	if !reflect.DeepEqual(summary, []ReasonCount{{"cannot connect", 1}}) {
		t.Errorf("summary %+v, want cannot connect (1)", summary)
	}
}

// TestAssembleReportsCap: a decider that capped candidates is reported once
// through RunInput.Capped; one that never capped is not.
func TestAssembleReportsCap(t *testing.T) {
	c := twoMemberCorpus()
	cf := CaseFile{Cases: []Case{{Caller: "storefront:shop/c.py:5", Expect: "none"}}}
	for _, tc := range []struct{ want int }{{1}, {0}} {
		d := &capDecider{stats: CapStats{Asked: 1, Capped: tc.want, Candidates: 15, Limit: 16}}
		var got []CapStats
		mustAssemble(t, context.Background(), c, RunInput{Workspace: "w", Cases: cf, Extra: []Decider{d},
			Capped: func(name string, s CapStats) { got = append(got, s) }})
		if len(got) != tc.want {
			t.Errorf("Capped called %d times, want %d", len(got), tc.want)
		}
	}
}

// An unavailable decider is not reported as capped, even when it counted a cap
// before the service answered.
func TestAssembleNoCapLineForUnavailable(t *testing.T) {
	c := twoMemberCorpus()
	cf := CaseFile{Cases: []Case{{Caller: "storefront:shop/c.py:5", Expect: "none"}}}
	d := &capDecider{stats: CapStats{Asked: 1, Capped: 1, Candidates: 15, Limit: 16}, gone: true}
	called := false
	mustAssemble(t, context.Background(), c, RunInput{Workspace: "w", Cases: cf, Extra: []Decider{d},
		Capped: func(string, CapStats) { called = true }})
	if called {
		t.Error("Capped called for an unavailable decider")
	}
}

type capDecider struct {
	stats CapStats
	gone  bool
}

func (*capDecider) Name() string { return "capper" }
func (d *capDecider) Decide(context.Context, Question) Answer {
	if d.gone {
		return Answer{Err: fmt.Errorf("capper: %w", ErrUnavailable)}
	}
	return Answer{Choice: NoneChoice}
}
func (d *capDecider) CapStats() CapStats { return d.stats }

// A model decider that fits trims only its own question: the rules decider and
// the shortlist keep the full config (FR-009, FR-012).
func TestAssembleFittingLeavesRulesAndShortlistAlone(t *testing.T) {
	build := func() *Corpus {
		c := twoMemberCorpus()
		for i := 0; i < 6; i++ {
			c.Config = append(c.Config, ConfigValue{Member: "storefront", File: "c.yaml", Line: i + 1,
				Key: fmt.Sprintf("unrelated.k%02d.x", i), Value: strings.Repeat("v", 300)})
		}
		return c
	}
	cf := CaseFile{Cases: []Case{{Caller: "storefront:shop/c.py:5", Expect: "catalog-api:main.go:4"}}}
	base := mustAssemble(t, context.Background(), build(), RunInput{Workspace: "w", Cases: cf, UseRules: true})

	s := newChatServer(t, replay(recording(t, "systemone_choice_response.json"), http.StatusOK))
	at := newAutotrust(s.URL)
	at.InputTokens = 700
	rep := mustAssemble(t, context.Background(), build(), RunInput{Workspace: "w", Cases: cf, UseRules: true, Extra: []Decider{at}})

	if at.FitStats().Fitted == 0 {
		t.Fatalf("the autotrust question was not fitted: %+v", at.FitStats())
	}
	got, want := rep.Deciders[0], base.Deciders[0]
	got.LatencyP50, got.LatencyP95, want.LatencyP50, want.LatencyP95 = 0, 0, 0, 0 // timing differs per run
	if !reflect.DeepEqual(got, want) {
		t.Errorf("rules outcome changed:\n%+v\nwant\n%+v", got, want)
	}
	if rep.Totals.ShortlistRecall != base.Totals.ShortlistRecall {
		t.Errorf("shortlist recall %v, want %v", rep.Totals.ShortlistRecall, base.Totals.ShortlistRecall)
	}
	if got := rep.Deciders[1].Settings; got.Model != at.Model || got.Fitted != 1 || got.Asked != 1 || got.InputTokens != 700 {
		t.Errorf("autotrust settings = %+v", got)
	}
	if rep.Deciders[0].Settings != (DeciderSettings{}) {
		t.Errorf("rules settings = %+v, want zero", rep.Deciders[0].Settings)
	}
}

// An unavailable decider keeps its model and limits but reports no fit or cap
// counts: it decided nothing, whatever it counted before the service failed.
func TestAssembleUnavailableDeciderZeroesCounts(t *testing.T) {
	c := twoMemberCorpus()
	for i := 0; i < 6; i++ {
		c.Config = append(c.Config, ConfigValue{Member: "storefront", File: "c.yaml", Line: i + 1,
			Key: fmt.Sprintf("unrelated.k%02d.x", i), Value: strings.Repeat("v", 300)})
	}
	cf := CaseFile{Cases: []Case{{Caller: "storefront:shop/c.py:5", Expect: "catalog-api:main.go:4"}}}
	s := newChatServer(t, replay(recording(t, "systemone_choice_response.json"), http.StatusOK))
	at := newAutotrust(s.URL)
	at.InputTokens = 700
	at.HTTP = &http.Client{Transport: refusedAfter(0)}
	rep := mustAssemble(t, context.Background(), c, RunInput{Workspace: "w", Cases: cf, Extra: []Decider{at}})
	if at.FitStats().Fitted == 0 {
		t.Fatalf("the question was not fitted before the refusal: %+v", at.FitStats())
	}
	d := rep.Deciders[0]
	want := DeciderSettings{Model: at.Model, OptionLimit: optionLimit(at.Model), InputTokens: 700, InputBytes: bodyLimitBytes}
	if d.Available || d.Settings != want {
		t.Errorf("decider available=%v settings %+v, want unavailable with %+v", d.Available, d.Settings, want)
	}
}

// settingsDecider reports fixed settings, and is unavailable when gone is set.
type settingsDecider struct {
	name string
	set  DeciderSettings
	gone bool
}

func (d *settingsDecider) Name() string { return d.name }
func (d *settingsDecider) Decide(context.Context, Question) Answer {
	if d.gone {
		return Answer{Err: fmt.Errorf("%s: %w", d.name, ErrUnavailable)}
	}
	return Answer{Choice: NoneChoice}
}
func (d *settingsDecider) Settings() DeciderSettings { return d.set }

// RunInput.Fitted is called once per available decider with a non-zero fitted,
// refitted or too-large count, in decider order.
func TestAssembleReportsFit(t *testing.T) {
	c := twoMemberCorpus()
	cf := CaseFile{Cases: []Case{{Caller: "storefront:shop/c.py:5", Expect: "none"}}}
	ds := []Decider{
		&settingsDecider{name: "zero", set: DeciderSettings{Asked: 3}},
		&settingsDecider{name: "refit", set: DeciderSettings{Asked: 3, Refitted: 1}},
		&settingsDecider{name: "gone", set: DeciderSettings{Asked: 3, Fitted: 2}, gone: true},
		&settingsDecider{name: "large", set: DeciderSettings{Asked: 3, TooLarge: 2}},
		&settingsDecider{name: "fitted", set: DeciderSettings{Asked: 3, Fitted: 1}},
	}
	var names []string
	var got []DeciderSettings
	mustAssemble(t, context.Background(), c, RunInput{Workspace: "w", Cases: cf, Extra: ds,
		Fitted: func(name string, s DeciderSettings) { names = append(names, name); got = append(got, s) }})
	if !reflect.DeepEqual(names, []string{"refit", "large", "fitted"}) {
		t.Fatalf("Fitted called for %v, want refit, large, fitted", names)
	}
	if got[0].Refitted != 1 || got[1].TooLarge != 2 || got[2].Fitted != 1 {
		t.Errorf("settings %+v", got)
	}
}

// oracleCorpus has storefront callers and 25 catalog-api routes under a.go
// plus one route in zz.go that ranks after all of them, so for a caller that
// shares nothing with it the zz.go route is off the full 20-slot shortlist.
func oracleCorpus() *Corpus {
	var sb strings.Builder
	sb.WriteString("package main\n\nfunc main() {\n")
	for i := 0; i < 25; i++ {
		fmt.Fprintf(&sb, "\tmux.HandleFunc(\"GET /widgets%02d/{id}\", h%02d)\n", i, i)
	}
	sb.WriteString("}\n")
	zz := "package main\n\nfunc main() {\n\tmux.HandleFunc(\"GET /reports/{id}\", rep)\n}\n"
	py := "import requests\n\n\ndef a():\n    return requests.get(\"http://catalog-api:8080/items/7\")\n\n\ndef b():\n    return requests.get(\"http://catalog-api:8080/items/8\")\n"
	return &Corpus{
		Redactor: NewRedactor(),
		Files: []FileText{
			memFile("catalog-api", "a.go", "go", sb.String(), SymbolSpan{ID: 1, Name: "main", Start: 3, End: 30}),
			memFile("catalog-api", "zz.go", "go", zz, SymbolSpan{ID: 2, Name: "main", Start: 3, End: 5}),
			memFile("storefront", "shop/c.py", "python", py,
				SymbolSpan{ID: 3, Name: "a", Start: 4, End: 5}, SymbolSpan{ID: 4, Name: "b", Start: 8, End: 9}),
		},
		Config: []ConfigValue{{Member: "billing-api", File: "appsettings.json", Line: 4,
			Key: "Services.Catalog.BaseAddress", Value: "http://catalog-api:8080/"}},
	}
}

const (
	oracleCallerA = "storefront:shop/c.py:5"
	oracleCallerB = "storefront:shop/c.py:9"
	oracleAnswer  = "catalog-api:zz.go:4"
)

func candidateIDs(q Question) []string {
	var ids []string
	for _, e := range q.Candidates {
		ids = append(ids, e.ID())
	}
	return ids
}

func TestAssembleOraclePlacesOffShortlistAnswer(t *testing.T) {
	cf := CaseFile{Cases: []Case{{Caller: oracleCallerA, Expect: oracleAnswer}}}
	plain := &recordingDecider{}
	base := mustAssemble(t, context.Background(), oracleCorpus(), RunInput{Workspace: "w", Cases: cf, UseRules: true, Extra: []Decider{plain}})
	if ids := candidateIDs(plain.qs[0]); contains(ids, oracleAnswer) {
		t.Fatalf("fixture: answer already on the shortlist %v", ids)
	}
	rec := &recordingDecider{}
	rep := mustAssemble(t, context.Background(), oracleCorpus(), RunInput{Workspace: "w", Cases: cf, UseRules: true, Oracle: true, Extra: []Decider{rec}})
	ids := candidateIDs(rec.qs[0])
	if i := idx(ids, oracleAnswer); i < 0 || i >= OracleSlots {
		t.Errorf("answer at %d in %v, want within the first %d", i, ids, OracleSlots)
	}
	if len(ids) > ShortlistSize {
		t.Errorf("%d candidates, want at most %d", len(ids), ShortlistSize)
	}
	if rep.Totals.ShortlistRecall != base.Totals.ShortlistRecall {
		t.Errorf("recall %v, want the non-oracle %v", rep.Totals.ShortlistRecall, base.Totals.ShortlistRecall)
	}
	if !rep.Totals.Oracle || rep.Totals.OraclePlaced != 1 {
		t.Errorf("oracle totals %v/%d, want true and 1 placed", rep.Totals.Oracle, rep.Totals.OraclePlaced)
	}
	if base.Totals.Oracle || base.Totals.OraclePlaced != 0 {
		t.Errorf("non-oracle totals %v/%d, want false and 0", base.Totals.Oracle, base.Totals.OraclePlaced)
	}
}

func TestAssembleOracleLeavesListedNoneAndStaleAlone(t *testing.T) {
	cf := CaseFile{Cases: []Case{
		{Caller: oracleCallerA, Expect: "catalog-api:a.go:10"},                // already listed
		{Caller: oracleCallerB, Expect: "none"},                               // none
		{Caller: "storefront:shop/gone.py:1", Expect: "catalog-api:zz.go:99"}, // stale
	}}
	run := func(oracle bool) []Question {
		rec := &recordingDecider{}
		mustAssemble(t, context.Background(), oracleCorpus(), RunInput{Workspace: "w", Cases: cf, Oracle: oracle, Extra: []Decider{rec}})
		return rec.qs
	}
	off, on := run(false), run(true)
	if len(off) != 2 || len(on) != 2 {
		t.Fatalf("questions %d/%d, want 2/2", len(off), len(on))
	}
	for i := range off {
		if !reflect.DeepEqual(candidateIDs(off[i]), candidateIDs(on[i])) {
			t.Errorf("question %d candidates differ:\n%v\n%v", i, candidateIDs(off[i]), candidateIDs(on[i]))
		}
	}
}

func TestAssembleOracleConflict(t *testing.T) {
	conflict := CaseFile{Cases: []Case{
		{Caller: oracleCallerA, Expect: oracleAnswer},
		{Caller: oracleCallerA, Expect: "none"},
	}}
	rec := &recordingDecider{}
	_, err := Assemble(context.Background(), oracleCorpus(), RunInput{Workspace: "w", Cases: conflict, Oracle: true, Extra: []Decider{rec}})
	want := "eval-http: --oracle: caller " + oracleCallerA + " has cases expecting both " + oracleAnswer + " and none"
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %q", err, want)
	}
	if len(rec.qs) != 0 {
		t.Errorf("decider asked %d questions, want 0", len(rec.qs))
	}
	// Without the flag the same file runs.
	mustAssemble(t, context.Background(), oracleCorpus(), RunInput{Workspace: "w", Cases: conflict, Extra: []Decider{&recordingDecider{}}})
	// A stale case does not conflict, and the same expect twice is fine.
	ok := CaseFile{Cases: []Case{
		{Caller: oracleCallerA, Expect: oracleAnswer},
		{Caller: oracleCallerA, Expect: "catalog-api:zz.go:99"},
		{Caller: oracleCallerA, Expect: oracleAnswer},
	}}
	mustAssemble(t, context.Background(), oracleCorpus(), RunInput{Workspace: "w", Cases: ok, Oracle: true, Extra: []Decider{&recordingDecider{}}})
}

// TestAssembleQuestionCarriesResolvedPath: a caller whose URL goes through a
// namespace constant carries the path the rules decider resolves; one whose
// path does not resolve carries none.
func TestAssembleQuestionCarriesResolvedPath(t *testing.T) {
	src := "import requests\n\napis = SimpleNamespace(save_license=\"/config/license\")\n\n\n" +
		"def save():\n    return requests.post(apis.save_license)\n\n\n" +
		"def other(p):\n    return requests.post(p)\n"
	c := &Corpus{Redactor: NewRedactor(), Files: []FileText{memFile("connector", "svc/c.py", "python", src,
		SymbolSpan{ID: 1, Name: "save", Start: 6, End: 7}, SymbolSpan{ID: 2, Name: "other", Start: 10, End: 11})}}
	cf := CaseFile{Cases: []Case{
		{Caller: "connector:svc/c.py:7", Expect: "none"},
		{Caller: "connector:svc/c.py:11", Expect: "none"},
	}}
	fake := &recordingDecider{}
	mustAssemble(t, context.Background(), c, RunInput{Workspace: "w", Cases: cf, Extra: []Decider{fake}})
	if len(fake.qs) != 2 {
		t.Fatalf("questions = %d, want 2", len(fake.qs))
	}
	got := map[int]string{}
	for _, q := range fake.qs {
		got[q.Caller.Line] = q.resolved
	}
	if got[7] != "/config/license" || got[11] != "" {
		t.Errorf("resolved paths %v, want /config/license for line 7 and none for line 11", got)
	}
}

// TestAssembleUncheckedResolvedPath: a wrapper-style caller whose base is a
// literal host no config value names fails the strict resolution; the question still carries
// the path with the host-unchecked flag, a strict one does not carry it, and
// the rules decider still answers none for the unchecked caller.
func TestAssembleUncheckedResolvedPath(t *testing.T) {
	src := "import requests\n\nitems = SimpleNamespace(list_items=\"/items/list\")\n\n\n" +
		"def list_all(self):\n    return self.get_url(path=items.list_items)\n\n\n" +
		"def get_url(self, path):\n    return requests.get(f\"http://items-svc:8080{path}\")\n"
	c := &Corpus{Redactor: NewRedactor(), sites: map[symKey][]CallSite{{"connector", 2}: {{Member: "connector",
		Caller: SymbolSpan{ID: 1, Name: "list_all", Start: 6, End: 7}, File: "svc/c.py", Line: 7}}},
		Files: []FileText{memFile("connector", "svc/c.py", "python", src,
			SymbolSpan{ID: 1, Name: "list_all", Signature: "def list_all(self)", Start: 6, End: 7}, SymbolSpan{ID: 2, Name: "get_url", Signature: "def get_url(self, path)", Start: 10, End: 11})}}
	cf := CaseFile{Cases: []Case{{Caller: "connector:svc/c.py:7", Expect: "none"}}}
	fake := &recordingDecider{}
	mustAssemble(t, context.Background(), c, RunInput{Workspace: "w", Cases: cf, Extra: []Decider{fake}})
	if len(fake.qs) != 1 {
		t.Fatalf("questions = %d, want 1", len(fake.qs))
	}
	q := fake.qs[0]
	if q.resolved != "/items/list" || q.resolvedMode != resolvedUnchecked {
		t.Fatalf("resolved %q mode %v, want /items/list unchecked", q.resolved, q.resolvedMode)
	}
	if p := PromptMaterial(q); !strings.Contains(p, "  resolved path: /items/list (host not found in config)\n") {
		t.Errorf("prompt lacks the unchecked suffix:\n%s", p)
	}
	if got := (&Rules{}).Decide(context.Background(), q); got.Choice != "none" {
		t.Errorf("rules answered %+v for an unchecked caller, want none", got)
	}
}

// TestAssembleResolvedPathMasksTokens: a secret-like path segment never
// reaches the prompt, and the masking is counted.
func TestAssembleResolvedPathMasksTokens(t *testing.T) {
	src := "import requests\n\nHOOK = \"/hooks/AbCdEf0123456789AbCdEf0123456789xyz\"\n\n\n" +
		"def fire():\n    return requests.post(HOOK)\n"
	c := &Corpus{Redactor: NewRedactor(), Files: []FileText{memFile("connector", "svc/h.py", "python", src,
		SymbolSpan{ID: 1, Name: "fire", Start: 6, End: 7})}}
	cf := CaseFile{Cases: []Case{{Caller: "connector:svc/h.py:7", Expect: "none"}}}
	fake := &recordingDecider{}
	mustAssemble(t, context.Background(), c, RunInput{Workspace: "w", Cases: cf, Extra: []Decider{fake}})
	if len(fake.qs) != 1 || fake.qs[0].resolved != "/hooks/[REDACTED]" {
		t.Fatalf("questions %+v, want resolved /hooks/[REDACTED]", fake.qs)
	}
	if p := PromptMaterial(fake.qs[0]); !strings.Contains(p, "  resolved path: /hooks/[REDACTED]\n") || strings.Contains(p, "AbCdEf") {
		t.Errorf("prompt leaks or lacks the masked path:\n%s", p)
	}
	if n := c.Redactor.Counts().ExcerptRedactions; n != 1 {
		t.Errorf("ExcerptRedactions = %d, want 1", n)
	}
}

func TestRedactorPath(t *testing.T) {
	r := NewRedactor()
	if got := r.Path("/config/license"); got != "/config/license" || r.Counts().ExcerptRedactions != 0 {
		t.Errorf("normal path changed: %q %+v", got, r.Counts())
	}
	for _, keep := range []string{"/config/connectors/sync-status-for-all-registered-items", "/a//b", "/x/items-v2-for-all-registered-users-list"} {
		if got := r.Path(keep); got != keep {
			t.Errorf("path %q changed to %q", keep, got)
		}
	}
	if got := r.Path("/t/AbCdEfGhIjKlMnOpQrStUvWxYzAbCdEfGh"); got != "/t/[REDACTED]" {
		t.Errorf("letter-only mixed-case token: %q", got)
	}
	for _, mask := range []string{strings.Repeat("a", 36), strings.Repeat("Q", 33), "123e4567-e89b-12d3-a456-426614174000"} {
		if got := r.Path("/t/" + mask); got != "/t/[REDACTED]" {
			t.Errorf("segment %q: %q", mask, got)
		}
	}
	jwt := "/auth/eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.abc"
	if got := r.Path(jwt); strings.Contains(got, "eyJ") {
		t.Errorf("jwt-shaped segment kept: %q", got)
	}
	if got := r.Path("/k/AbCdEf0123456789AbCdEf0123456789xyz/x"); got != "/k/[REDACTED]/x" {
		t.Errorf("got %q", got)
	}
}

// TestAssembleTailAfterUnresolvedBase: a wrapper building f"{self.url}{path}"
// with a variable base shows only the known path tail; a tail that is only a
// placeholder shows nothing; rules still answer none.
func TestAssembleTailAfterUnresolvedBase(t *testing.T) {
	run := func(arg string) Question {
		src := "import requests\n\nitems = SimpleNamespace(list_items=\"/items/list\")\n\n\n" +
			"def list_all(self):\n    return self.get_url(path=" + arg + ")\n\n\n" +
			"def get_url(self, path):\n    return requests.get(f\"{self.url}{path}\")\n"
		c := &Corpus{Redactor: NewRedactor(), sites: map[symKey][]CallSite{{"connector", 2}: {{Member: "connector",
			Caller: SymbolSpan{ID: 1, Name: "list_all", Start: 6, End: 7}, File: "svc/c.py", Line: 7}}},
			Files: []FileText{memFile("connector", "svc/c.py", "python", src,
				SymbolSpan{ID: 1, Name: "list_all", Signature: "def list_all(self)", Start: 6, End: 7},
				SymbolSpan{ID: 2, Name: "get_url", Signature: "def get_url(self, path)", Start: 10, End: 11})}}
		cf := CaseFile{Cases: []Case{{Caller: "connector:svc/c.py:7", Expect: "none"}}}
		fake := &recordingDecider{}
		mustAssemble(t, context.Background(), c, RunInput{Workspace: "w", Cases: cf, Extra: []Decider{fake}})
		if len(fake.qs) != 1 {
			t.Fatalf("questions = %d, want 1", len(fake.qs))
		}
		return fake.qs[0]
	}
	q := run("items.list_items")
	if p := PromptMaterial(q); !strings.Contains(p, "\n  path after an unresolved base: /items/list\n") {
		t.Errorf("prompt lacks the tail line:\n%s", p)
	}
	if a := (&Rules{}).Decide(context.Background(), q); a.Choice != "none" {
		t.Errorf("rules answered %+v, want none", a)
	}
	if p := PromptMaterial(run("x")); strings.Contains(p, "resolved path") || strings.Contains(p, "unresolved base") {
		t.Errorf("placeholder-only tail shows a path line:\n%s", p)
	}
}

// TestPathTailStopsAtQuery: text before an opaque part that holds a query or
// fragment marker never yields a tail.
func TestPathTailStopsAtQuery(t *testing.T) {
	cl := Caller{URLExpr: `f"{base}/items?next={u}/more"`}
	if p, ok := pathTail(cl); ok {
		t.Errorf("pathTail = %q, want none", p)
	}
	if p, ok := pathTail(Caller{URLExpr: `f"{base}/items/{i}/more"`}); !ok || p != "/items/{}/more" {
		t.Errorf("pathTail = %q %v, want /items/{}/more", p, ok)
	}
}
