package httpeval

import (
	"context"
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
	rep := Assemble(context.Background(), c, RunInput{Workspace: "w", Cases: cf, UseRules: true})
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
	rep := Assemble(context.Background(), c, RunInput{Workspace: "w", Cases: cf, UseRules: true})
	if rep.Totals.Stale != 1 {
		t.Fatalf("stale = %d, want 1", rep.Totals.Stale)
	}
	f := c.Files[0]
	if sp := wholeFile(f); sp.Start != 1 || sp.End != len(f.Lines) || sp.File != "main.go" {
		t.Fatalf("whole-file span %+v", sp)
	}
}

func TestAssembleUnavailableDecider(t *testing.T) {
	c := twoMemberCorpus()
	rep := Assemble(context.Background(), c, RunInput{Workspace: "w", Unavailable: []string{"qwen"}, UseRules: true})
	if len(rep.Deciders) != 2 || rep.Deciders[1].Name != "qwen" || rep.Deciders[1].Available {
		t.Fatalf("deciders %+v", rep.Deciders)
	}
}
