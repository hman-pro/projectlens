package httpeval

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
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
		Patterns: []string{"/orders/*", "/users/*"},
		Values:   []ValueRes{{Full: "/orders/{}", Segments: []string{"orders"}, Pattern: "/orders/*"}, {Full: "/users/{}", Segments: []string{"users"}, Pattern: "/users/*"}}}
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
	if len(vals) != 2 || vals[0] != "/orders/*" || vals[1] != "/users/*" {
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

// TestAssembleStoredMatchesTextScores: facts built from the same corpus score
// the same as the text path.
func TestAssembleStoredMatchesTextScores(t *testing.T) {
	c := twoMemberCorpus()
	cf := CaseFile{Cases: []Case{{Caller: "storefront:shop/c.py:5", Expect: "catalog-api:main.go:4"}}}
	text := mustAssemble(t, context.Background(), c, RunInput{Workspace: "w", Cases: cf, UseRules: true})
	stored := mustAssemble(t, context.Background(), c, RunInput{Workspace: "w", Cases: cf, UseRules: true, Facts: storedFacts(t, c)})
	if text.Deciders[0].Counts[CorrectLink] != 1 || stored.Deciders[0].Counts[CorrectLink] != 1 {
		t.Fatalf("text %v, stored %v, want a correct link each", text.Deciders[0].Counts, stored.Deciders[0].Counts)
	}
	if text.Totals.Covered != stored.Totals.Covered || text.Totals.NotRuledOutMedian != stored.Totals.NotRuledOutMedian ||
		text.Totals.Stale != stored.Totals.Stale {
		t.Errorf("totals differ: text %+v, stored %+v", text.Totals, stored.Totals)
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
