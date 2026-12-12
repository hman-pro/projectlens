package httpeval

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/hman-pro/projectlens/internal/storage"
)

// storedFacts extracts each member of the two-member corpus into its facts, as
// the indexer would store them.
func storedFacts(t *testing.T, c *Corpus) map[string]MemberFacts {
	t.Helper()
	out := map[string]MemberFacts{}
	for _, m := range []string{"billing-api", "catalog-api", "storefront"} {
		sub := &Corpus{Redactor: NewRedactor()}
		for _, f := range c.Files {
			if f.Member == m {
				sub.Files = append(sub.Files, f)
			}
		}
		for _, v := range c.Config {
			if v.Member == m {
				sub.Config = append(sub.Config, v)
			}
		}
		facts := ExtractFacts(sub, nil)
		for i := range facts.Calls {
			facts.Calls[i].Member = m
		}
		out[m] = facts
	}
	return out
}

// crowdedCorpus is twoMemberCorpus with 20 more catalog routes about orders
// and users, so the shortlist of an orders or users call (ShortlistSize endpoints) drops
// the items route.
func crowdedCorpus() *Corpus {
	c := twoMemberCorpus()
	src := "package main\n\nfunc main() {\n\tmux.HandleFunc(\"GET /items/{id}\", getItem)\n"
	for i := 0; i < 20; i++ {
		src += fmt.Sprintf("\tmux.HandleFunc(\"GET /orders/x%d\", h%d)\n", i, i)
	}
	src += "}\n"
	c.Files[0] = memFile("catalog-api", "main.go", "go", src, SymbolSpan{ID: 1, Name: "main", Start: 3, End: 25})
	return c
}

// severalFacts turns the storefront call into a closed set of two values, as a
// value source would store it.
func severalFacts(t *testing.T, c *Corpus) map[string]MemberFacts {
	t.Helper()
	facts := storedFacts(t, c)
	sf := facts["storefront"]
	if len(sf.Calls) != 1 {
		t.Fatalf("storefront calls %d, want 1", len(sf.Calls))
	}
	sf.Calls[0].Res = &Resolution{State: StateSeveral, Closed: true, ValueSets: true,
		Patterns: []string{"/orders/7", "/users/7"},
		Values:   []ValueRes{{Full: "/orders/7", Segments: []string{"orders", "7"}, Pattern: "/orders/7"}, {Full: "/users/7", Segments: []string{"users", "7"}, Pattern: "/users/7"}}}
	return facts
}

func jsonOf(t *testing.T, r Report) map[string]any {
	t.Helper()
	var buf bytes.Buffer
	if err := r.WriteJSON(&buf); err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(buf.Bytes(), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// TestAssembleScoresStoredFacts: with stored facts the call is the stored one
// (several, closed, not fit for the route) and the report says value sets were used.
func TestAssembleScoresStoredFacts(t *testing.T) {
	c := crowdedCorpus()
	cf := CaseFile{Cases: []Case{{Caller: "storefront:shop/c.py:5", Expect: "catalog-api:main.go:4"}}}
	rep := mustAssemble(t, context.Background(), c, RunInput{Workspace: "w", Cases: cf, UseRules: true, Facts: severalFacts(t, c)})
	m := jsonOf(t, rep)
	tot := m["totals"].(map[string]any)
	if tot["value_sets"] != true {
		t.Errorf("value_sets = %v, want true", tot["value_sets"])
	}
	if got := tot["path_states"].(map[string]any); got["several"] != float64(1) || len(got) != 1 {
		t.Errorf("path_states = %v, want several=1", got)
	}
	if tot["not_fit_link_cases"] != float64(1) {
		t.Errorf("not_fit_link_cases = %v, want 1", tot["not_fit_link_cases"])
	}
	cs := m["deciders"].([]any)[0].(map[string]any)["cases"].([]any)[0].(map[string]any)
	if cs["path_state"] != "several" || cs["not_fit"] != true {
		t.Errorf("case = %v, want path_state several and not_fit", cs)
	}
	vals := cs["path_values"].([]any)
	if len(vals) != 2 || vals[0] != "/orders/7" || vals[1] != "/users/7" {
		t.Errorf("path_values = %v", vals)
	}
	if cs["path_open_reason"] != "" {
		t.Errorf("path_open_reason = %v, want empty for a closed set", cs["path_open_reason"])
	}
}

// TestAssembleStoredOpenReason: an open stored set reports its reason and counts under open_reasons.
func TestAssembleStoredOpenReason(t *testing.T) {
	c := twoMemberCorpus()
	facts := storedFacts(t, c)
	facts["storefront"].Calls[0].Res = &Resolution{State: StateUnresolved, Source: SourceParameter, Pattern: "*",
		OpenReason: ReasonNoCallSite, ValueSets: true}
	cf := CaseFile{Cases: []Case{{Caller: "storefront:shop/c.py:5", Expect: "catalog-api:main.go:4"}}}
	rep := mustAssemble(t, context.Background(), c, RunInput{Workspace: "w", Cases: cf, UseRules: true, Facts: facts})
	m := jsonOf(t, rep)
	if got := m["totals"].(map[string]any)["open_reasons"].(map[string]any); got[ReasonNoCallSite] != float64(1) {
		t.Errorf("open_reasons = %v", got)
	}
	cs := m["deciders"].([]any)[0].(map[string]any)["cases"].([]any)[0].(map[string]any)
	if cs["path_open_reason"] != ReasonNoCallSite || cs["not_fit"] != false {
		t.Errorf("case = %v", cs)
	}
}

// TestAssembleTextPathHasNoValueSets: without stored facts the run re-extracts
// from text and says there are no value sets.
func TestAssembleTextPathHasNoValueSets(t *testing.T) {
	c := twoMemberCorpus()
	cf := CaseFile{Cases: []Case{{Caller: "storefront:shop/c.py:5", Expect: "catalog-api:main.go:4"}}}
	m := jsonOf(t, mustAssemble(t, context.Background(), c, RunInput{Workspace: "w", Cases: cf, UseRules: true}))
	tot := m["totals"].(map[string]any)
	if tot["value_sets"] != false || tot["not_fit_link_cases"] != float64(0) {
		t.Errorf("totals = %v", tot)
	}
	if got := tot["path_states"].(map[string]any); got["resolved"] != float64(1) {
		t.Errorf("path_states = %v", got)
	}
}

// foldedCorpus has one Python route registered on two lines (GET, POST: one
// identity, folded to the first line in stored facts) and the storefront caller.
func foldedCorpus() *Corpus {
	c := twoMemberCorpus()
	src := "from fastapi import FastAPI\napp = FastAPI()\n" +
		"app.add_api_route(\"/items/{id}\", h, methods=[\"GET\"])\n" + // 3
		"app.add_api_route(\"/items/{id}\", h, methods=[\"POST\"])\n" + // 4
		"def h(id): ...\n" // 5
	c.Files[0] = memFile("catalog-api", "app.py", "python", src, SymbolSpan{ID: 1, Name: "h", Start: 5, End: 5})
	return c
}

// TestAssembleStoredMatchesTextScores: facts built from the same corpus score
// the same as the text path, including a case labelled on a later line of a
// fold group, which is aliased to the stored representative.
func TestAssembleStoredMatchesTextScores(t *testing.T) {
	c := foldedCorpus()
	ctx := context.Background()
	run := func(cf CaseFile, facts map[string]MemberFacts, aliased *int) Report {
		in := RunInput{Workspace: "w", Cases: cf, UseRules: true, Facts: facts}
		if aliased != nil {
			in.Aliased = func(n int) { *aliased = n }
		}
		return mustAssemble(t, ctx, c, in)
	}
	// Labelled on the representative line: everything agrees.
	cf := CaseFile{Cases: []Case{
		{Caller: "storefront:shop/c.py:5", Expect: "catalog-api:app.py:3"},
		{Caller: "storefront:shop/c.py:5", Expect: "none"},
	}}
	text, stored := run(cf, nil, nil), run(cf, storedFacts(t, c), nil)
	if text.Totals.Stale != 0 || stored.Totals.Stale != 0 {
		t.Fatalf("stale: text %d, stored %d, want 0", text.Totals.Stale, stored.Totals.Stale)
	}
	if text.Totals.Covered != stored.Totals.Covered || text.Totals.NotRuledOutMedian != stored.Totals.NotRuledOutMedian ||
		text.Totals.ShortlistRecall != stored.Totals.ShortlistRecall || text.Totals.LinkCases != stored.Totals.LinkCases {
		t.Errorf("totals differ: text %+v, stored %+v", text.Totals, stored.Totals)
	}
	td, sd := text.Deciders[0], stored.Deciders[0]
	if !reflect.DeepEqual(td.Counts, sd.Counts) || len(td.Cases) != len(sd.Cases) || td.Counts[CorrectLink] != 1 {
		t.Fatalf("counts: text %v, stored %v, want equal with one correct link", td.Counts, sd.Counts)
	}
	for i := range td.Cases {
		if td.Cases[i].Outcome != sd.Cases[i].Outcome || td.Cases[i].Covered != sd.Cases[i].Covered {
			t.Errorf("case %d: text %+v, stored %+v", i, td.Cases[i], sd.Cases[i])
		}
	}
	// Labelled on the later line of the fold group: not stale in either mode;
	// stored mode moves the label to the representative and says so.
	later := CaseFile{Cases: []Case{{Caller: "storefront:shop/c.py:5", Expect: "catalog-api:app.py:4"}}}
	aliased := 0
	text, stored = run(later, nil, nil), run(later, storedFacts(t, c), &aliased)
	if aliased != 1 {
		t.Errorf("aliased = %d, want 1", aliased)
	}
	if text.Totals.Stale != 0 || stored.Totals.Stale != 0 || text.Totals.ShortlistRecall != stored.Totals.ShortlistRecall {
		t.Errorf("stale/recall: text %+v, stored %+v", text.Totals, stored.Totals)
	}
	if got := stored.Deciders[0].Counts[CorrectLink]; got != 1 {
		t.Errorf("stored counts %v, want a correct link for the aliased case", stored.Deciders[0].Counts)
	}
}

// TestAssembleStoredRedactionCountsNotDoubled: the corpus load's own
// redactions (config read again this run) are not added on top of the stored
// index-time counts; redactions made during the run are.
func TestAssembleStoredRedactionCountsNotDoubled(t *testing.T) {
	c := twoMemberCorpus()
	c.Redactor.Excerpt("see http://user:pw@host/x") // as the corpus load's config read would
	pre := c.Redactor.Counts()
	if pre.URLsStripped == 0 {
		t.Fatal("setup: the redactor counted nothing")
	}
	facts := storedFacts(t, c)
	sf := facts["storefront"]
	sf.Metrics.Redaction = RedactionCounts{URLsStripped: 3, ExcerptRedactions: 2}
	facts["storefront"] = sf
	cf := CaseFile{Cases: []Case{{Caller: "storefront:shop/c.py:5", Expect: "none"}}}
	rep := mustAssemble(t, context.Background(), c, RunInput{Workspace: "w", Cases: cf, UseRules: true, Facts: facts})
	run := c.Redactor.Counts()
	wantURLs := 3 + run.URLsStripped - pre.URLsStripped
	wantEx := 2 + run.ExcerptRedactions - pre.ExcerptRedactions
	if rep.Totals.URLsStripped != wantURLs || rep.Totals.ExcerptRedactions != wantEx {
		t.Errorf("urls %d excerpts %d, want %d and %d", rep.Totals.URLsStripped, rep.Totals.ExcerptRedactions, wantURLs, wantEx)
	}
}

// TestAssembleWrongRuleMatchSeveral: rules link another endpoint on a several
// path; the resolved-only count keeps its meaning and the new one counts it.
func TestAssembleWrongRuleMatchSeveral(t *testing.T) {
	c := twoMemberCorpus()
	cf := CaseFile{Cases: []Case{{Caller: "storefront:shop/c.py:5"}}}
	// Label a different endpoint as the answer so any rules link is wrong.
	c.Files[0] = memFile("catalog-api", "main.go", "go",
		"package main\n\nfunc main() {\n\tmux.HandleFunc(\"GET /items/{id}\", getItem)\n\tmux.HandleFunc(\"GET /other\", getOther)\n}\n",
		SymbolSpan{ID: 1, Name: "main", Start: 3, End: 6})
	facts := storedFacts(t, c)
	facts["storefront"].Calls[0].Res = &Resolution{State: StateSeveral, Closed: true, ValueSets: true, OwnLocal: true,
		Full: "http://catalog-api:8080/items/7", BaseHost: "catalog-api", Patterns: []string{"/items/*"},
		Values: []ValueRes{{Full: "http://catalog-api:8080/items/7", Host: "catalog-api", Segments: []string{"items"}, Pattern: "/items/*"}}}
	cf.Cases[0].Expect = "catalog-api:main.go:5"
	rep := mustAssemble(t, context.Background(), c, RunInput{Workspace: "w", Cases: cf, UseRules: true, Facts: facts})
	if rep.Totals.WrongRuleMatchesSeveral != 1 || rep.Totals.WrongRuleMatches != 0 {
		t.Errorf("several %d resolved %d, want 1 and 0; case %+v", rep.Totals.WrongRuleMatchesSeveral, rep.Totals.WrongRuleMatches, rep.Deciders[0].Cases)
	}
	m := jsonOf(t, rep)
	if m["totals"].(map[string]any)["wrong_rule_match_several"] != float64(1) {
		t.Errorf("totals = %v", m["totals"])
	}
	if m["deciders"].([]any)[0].(map[string]any)["cases"].([]any)[0].(map[string]any)["wrong_rule_match_several"] != true {
		t.Errorf("case = %v", m["deciders"])
	}
}

func TestStoredMemberFactsVersionCheck(t *testing.T) {
	cur := storage.HTTPFacts{Meta: storage.HTTPFactsMeta{ExtractorVersion: FactsVersion()}}
	if _, err := checkedFacts("billing", cur, true); err != nil {
		t.Errorf("current facts: %v", err)
	}
	stale := storage.HTTPFacts{Meta: storage.HTTPFactsMeta{ExtractorVersion: "2.1"}}
	for name, tc := range map[string]struct {
		f  storage.HTTPFacts
		ok bool
	}{"stale": {stale, true}, "missing": {storage.HTTPFacts{}, false}} {
		_, err := checkedFacts("billing", tc.f, tc.ok)
		if err == nil || !strings.Contains(err.Error(), "billing") || !strings.Contains(err.Error(), "re-index") ||
			!strings.Contains(err.Error(), "--reextract") {
			t.Errorf("%s: err %v, want one naming the member, re-index and --reextract", name, err)
		}
	}
}
