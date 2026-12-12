package httpeval

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

// coverageCorpus has 25 Go routes in api (/r1 .. /r25, lines 4-28), a caller
// whose URL is a parameter (opaque path) at web:shop/c.py:5, and a caller
// with a resolved URL to /r10 at web:shop/d.py:5. The opaque caller ranks the
// routes by id, so the route at line 9 is beyond the 20-candidate shortlist.
func coverageCorpus() *Corpus {
	var b strings.Builder
	b.WriteString("package main\n\nfunc main() {\n")
	for i := 1; i <= 25; i++ {
		fmt.Fprintf(&b, "\tmux.HandleFunc(\"GET /r%d/{id}\", h%d)\n", i, i)
	}
	b.WriteString("}\n")
	opaque := "import requests\n\n\ndef show(p):\n    return requests.get(p).json()\n"
	resolved := "import requests\n\n\ndef show():\n    return requests.get(\"http://catalog-api:8080/r7/7\").json()\n"
	return &Corpus{
		Redactor: NewRedactor(),
		Files: []FileText{
			memFile("api", "main.go", "go", b.String(), SymbolSpan{ID: 1, Name: "main", Start: 3, End: 29}),
			memFile("web", "shop/c.py", "python", opaque, SymbolSpan{ID: 2, Name: "show", Signature: "def show(p)", Start: 4, End: 5}),
			memFile("web", "shop/d.py", "python", resolved, SymbolSpan{ID: 3, Name: "show", Start: 4, End: 5}),
		},
		Config: []ConfigValue{{Member: "api", File: "appsettings.json", Line: 4,
			Key: "Services.Catalog.BaseAddress", Value: "http://catalog-api:8080/"}},
	}
}

func coverageCases() CaseFile {
	return CaseFile{Cases: []Case{
		{Caller: "web:shop/c.py:5", Expect: "api:main.go:9", Tags: []string{"c1"}},
		{Caller: "web:shop/d.py:5", Expect: "api:main.go:10", Tags: []string{"c2"}},
	}}
}

func TestAssembleCoverage(t *testing.T) {
	rep := mustAssemble(t, context.Background(), coverageCorpus(), RunInput{Workspace: "w", Cases: coverageCases(), UseRules: true})
	if rep.Totals.ShortlistRecall != 0.5 {
		t.Fatalf("shortlist recall %v, want 0.5 (the opaque caller's answer is off its shortlist)", rep.Totals.ShortlistRecall)
	}
	cases := rep.Deciders[0].Cases
	if len(cases) != 2 {
		t.Fatalf("cases %+v", cases)
	}
	c1, c2 := cases[0], cases[1]
	if c1.PathState != StateUnresolved || c1.PathSource != SourceParameter || !c1.Covered || c1.NotRuledOut != 1 {
		t.Errorf("opaque case %+v: want unresolved/parameter, covered through cannot-be-ruled-out, size 1", c1)
	}
	if c2.PathState != StateResolved || c2.PathSource != "" || !c2.Covered || c2.NotRuledOut != 0 {
		t.Errorf("resolved case %+v: want resolved, covered by its link, size 0", c2)
	}
	if rep.Totals.Covered != 2 || rep.Totals.LinkCases != 2 {
		t.Errorf("covered %d of %d, want 2 of 2", rep.Totals.Covered, rep.Totals.LinkCases)
	}
	if rep.Totals.NotRuledOutMedian != 0 || rep.Totals.NotRuledOutP90 != 1 {
		t.Errorf("median/p90 %d/%d, want 0/1", rep.Totals.NotRuledOutMedian, rep.Totals.NotRuledOutP90)
	}
}

// TestAssembleCoverageHostMapPlacement: a host map placing the opaque call in
// another member rules it out for api's endpoints, as the answer does.
func TestAssembleCoverageHostMapPlacement(t *testing.T) {
	place := func(r Resolution) (string, bool) {
		if r.State == StateUnresolved {
			return "elsewhere", true
		}
		return "", false
	}
	rep := mustAssemble(t, context.Background(), coverageCorpus(), RunInput{Workspace: "w", Cases: coverageCases(),
		UseRules: true, Placement: Placement{Place: place}})
	c1 := rep.Deciders[0].Cases[0]
	if c1.Covered || c1.NotRuledOut != 0 {
		t.Errorf("placed elsewhere: %+v, want not covered and size 0", c1)
	}
	if rep.Totals.Covered != 1 {
		t.Errorf("covered %d, want 1", rep.Totals.Covered)
	}
}

// TestAssembleCoverageExternal: a call to an external host cannot be a caller.
func TestAssembleCoverageExternal(t *testing.T) {
	ext := func(c Caller, hosts map[string]bool) string {
		if c.ID() == "web:shop/c.py:5" {
			return "example.org"
		}
		return ""
	}
	rep := mustAssemble(t, context.Background(), coverageCorpus(), RunInput{Workspace: "w", Cases: coverageCases(),
		UseRules: true, Placement: Placement{External: ext}})
	if c1 := rep.Deciders[0].Cases[0]; c1.Covered || c1.NotRuledOut != 0 {
		t.Errorf("external: %+v, want not covered and size 0", c1)
	}
}

// TestShortlistSizeZeroListsEveryEndpoint: Shortlists with size 0 is not capped.
func TestShortlistSizeZeroListsEveryEndpoint(t *testing.T) {
	_, short := Shortlists(coverageCorpus(), 0, nil)
	if got := len(short["web:shop/c.py:5"]); got != 25 {
		t.Errorf("size 0 lists %d, want 25", got)
	}
	_, short = Shortlists(coverageCorpus(), 3, nil)
	if got := len(short["web:shop/c.py:5"]); got != 3 {
		t.Errorf("size 3 lists %d, want 3", got)
	}
	_, short = Shortlists(coverageCorpus(), ShortlistSize, nil)
	if got := len(short["web:shop/c.py:5"]); got != 20 {
		t.Errorf("default lists %d, want 20", got)
	}
}

// identityCorpus registers one handler under GET (line 4) and PUT (line 5)
// and 20 any-method routes at lines 10-29 that outrank it on the shortlist.
// The opaque PUT caller at web:shop/c.py:5 therefore has the endpoint off its
// candidate list.
func identityCorpus() *Corpus {
	var b strings.Builder
	b.WriteString("package main\n\nfunc main() {\n")
	b.WriteString("\tmux.HandleFunc(\"GET /r/{id}\", h)\n\tmux.HandleFunc(\"PUT /r/{id}\", h)\n")
	for i := 6; i < 10; i++ {
		b.WriteString("\t// spacer\n")
	}
	for i := 0; i < 20; i++ {
		fmt.Fprintf(&b, "\tmux.HandleFunc(\"/f%d/{id}\", hf%d)\n", i, i)
	}
	b.WriteString("}\n")
	opaque := "import requests\n\n\ndef show(p):\n    return requests.put(p).json()\n"
	return &Corpus{
		Redactor: NewRedactor(),
		Files: []FileText{
			memFile("api", "main.go", "go", b.String(), SymbolSpan{ID: 1, Name: "main", Start: 3, End: 30}),
			memFile("web", "shop/c.py", "python", opaque, SymbolSpan{ID: 2, Name: "show", Signature: "def show(p)", Start: 4, End: 5}),
		},
	}
}

// TestAssembleCoverageKeysByIdentity: registrations of one handler under
// several methods are one endpoint with the union of the methods, as in the
// stored facts, so a PUT call cannot be ruled out for the endpoint whichever
// registration the case names.
func TestAssembleCoverageKeysByIdentity(t *testing.T) {
	for _, expect := range []string{"api:main.go:4", "api:main.go:5"} {
		cf := CaseFile{Cases: []Case{{Caller: "web:shop/c.py:5", Expect: expect, Tags: []string{"x"}}}}
		rep := mustAssemble(t, context.Background(), identityCorpus(), RunInput{Workspace: "w", Cases: cf, UseRules: true})
		if rep.Totals.Stale != 0 {
			t.Fatalf("%s stale: %+v", expect, rep.Totals)
		}
		c := rep.Deciders[0].Cases[0]
		if !c.Covered || c.NotRuledOut != 1 {
			t.Errorf("expect %s: %+v, want covered and the PUT call cannot be ruled out (size 1)", expect, c)
		}
	}
}

// TestAssembleCoverageNoneCaseKeepsPath: an `expect: none` case records its
// call's path state and source but is not measured for coverage.
func TestAssembleCoverageNoneCaseKeepsPath(t *testing.T) {
	cf := CaseFile{Cases: []Case{{Caller: "web:shop/c.py:5", Expect: NoneChoice, Tags: []string{"x"}}}}
	rep := mustAssemble(t, context.Background(), coverageCorpus(), RunInput{Workspace: "w", Cases: cf, UseRules: true})
	c := rep.Deciders[0].Cases[0]
	if c.PathState != StateUnresolved || c.PathSource != SourceParameter || c.Covered || c.NotRuledOut != 0 {
		t.Errorf("none case %+v, want unresolved/parameter, not measured", c)
	}
	if rep.Totals.LinkCases != 0 {
		t.Errorf("link cases %d, want 0", rep.Totals.LinkCases)
	}
	// A resolved none case keeps its state and an empty source.
	cf = CaseFile{Cases: []Case{{Caller: "web:shop/d.py:5", Expect: NoneChoice, Tags: []string{"x"}}}}
	rep = mustAssemble(t, context.Background(), coverageCorpus(), RunInput{Workspace: "w", Cases: cf, UseRules: true})
	if c := rep.Deciders[0].Cases[0]; c.PathState != StateResolved || c.PathSource != "" {
		t.Errorf("resolved none case %+v", c)
	}
}

// TestAssembleCoverageWrongRuleMatch: rules linking another endpoint on a
// resolved path is flagged per case and counted in the totals.
func TestAssembleCoverageWrongRuleMatch(t *testing.T) {
	cf := CaseFile{Cases: []Case{
		{Caller: "web:shop/d.py:5", Expect: "api:main.go:13", Tags: []string{"w"}}, // the call reaches /r7 (line 10)
		{Caller: "web:shop/c.py:5", Expect: "api:main.go:9", Tags: []string{"o"}},
	}}
	rep := mustAssemble(t, context.Background(), coverageCorpus(), RunInput{Workspace: "w", Cases: cf, UseRules: true})
	cs := rep.Deciders[0].Cases
	if !cs[0].WrongRuleMatch || cs[1].WrongRuleMatch {
		t.Errorf("flags %v %v, want true false", cs[0].WrongRuleMatch, cs[1].WrongRuleMatch)
	}
	if rep.Totals.WrongRuleMatches != 1 {
		t.Errorf("wrong rule matches %d, want 1", rep.Totals.WrongRuleMatches)
	}
}
