package httpeval

import (
	"context"
	"strings"
	"testing"
)

func promptQuestion() Question {
	return Question{
		Caller: Caller{
			Ref: Ref{Member: "storefront", File: "shop/billing_client.py", Line: 11}, Language: "python",
			Method: "POST", URLExpr: `f"/api/invoices/{oid}/pay"`, Symbol: "pay_invoice",
			Snippet: "def pay_invoice(oid):\n    return post_json(f\"/api/invoices/{oid}/pay\")", SnippetStart: 10,
			Wrapper: &WrapperSite{
				Ref:    Ref{Member: "storefront", File: "shop/http.py", Line: 6},
				Symbol: "post_json", Param: "path", URLExpr: "BILLING_BASE + path",
				Snippet: "def post_json(path):\n    return requests.post(BILLING_BASE + path)", SnippetStart: 5,
			},
		},
		Config: []ConfigValue{{Member: "storefront", File: "config.yaml", Line: 3,
			Key: "services.billing.base_url", Value: "http://billing-api:8080"}},
		Candidates: []Endpoint{
			// The raw template and handler stay for matching; prompts show the
			// display forms redacted at extraction.
			{Ref: Ref{Member: "billing-api", File: "Controllers/InvoicesController.cs", Line: 9},
				Method: "POST", Template: "/api/Invoices/{id}/pay?sig=RAWSIG", Handler: "Pay",
				ShownTemplate: "/api/Invoices/{id}/pay", ShownHandler: "Pay"},
			{Ref: Ref{Member: "catalog-api", File: "main.go", Line: 10},
				Method: "GET", Template: "/items/{id}", Handler: "getItem",
				ShownTemplate: "/items/{id}", ShownHandler: "getItem"},
			{Ref: Ref{Member: "catalog-api", File: "admin.go", Line: 8}, Template: "/admin/reindex",
				ShownTemplate: "/admin/reindex"},
		},
	}
}

func TestPromptMaterialSections(t *testing.T) {
	p := PromptMaterial(promptQuestion())
	for _, want := range []string{
		// caller: member slug apart from the member-relative path, numbered excerpt
		"member: storefront", "file: shop/billing_client.py", "line: 11", "symbol: pay_invoice",
		"method: POST", `url expression: f"/api/invoices/{oid}/pay"`,
		"  10 | def pay_invoice(oid):", `  11 |     return post_json(f"/api/invoices/{oid}/pay")`,
		// wrapper
		"file: shop/http.py", "symbol: post_json", "parameter: path", "url expression: BILLING_BASE + path",
		"   5 | def post_json(path):", "   6 |     return requests.post(BILLING_BASE + path)",
		// config values of the caller's member
		"config.yaml:3 services.billing.base_url = http://billing-api:8080",
		// candidates, numbered, with id, method, template, file:line and handler
		"1. billing-api:Controllers/InvoicesController.cs:9",
		"POST /api/Invoices/{id}/pay", "member billing-api, file Controllers/InvoicesController.cs:9, handler Pay",
		"2. catalog-api:main.go:10", "GET /items/{id}", "member catalog-api, file main.go:10, handler getItem",
		"3. catalog-api:admin.go:8", "any method /admin/reindex", "member catalog-api, file admin.go:8, handler (unknown)",
		"4. none",
	} {
		if !strings.Contains(p, want) {
			t.Errorf("prompt lacks %q:\n%s", want, p)
		}
	}
	if strings.Contains(p, "RAWSIG") {
		t.Errorf("prompt shows a raw template instead of its display form:\n%s", p)
	}
	// Shortlist order, none last as its own option.
	i1 := strings.Index(p, "1. billing-api:")
	i2 := strings.Index(p, "2. catalog-api:main.go:10")
	i3 := strings.Index(p, "3. catalog-api:admin.go:8")
	i4 := strings.Index(p, "4. none")
	if !(i1 < i2 && i2 < i3 && i3 < i4) || strings.Contains(p[i4:], "5.") {
		t.Errorf("candidates out of order or none not last:\n%s", p)
	}
	// Excerpts are labelled with member-relative paths, never member-qualified ones.
	for _, bad := range []string{"storefront:shop/", "storefront:config"} {
		if strings.Contains(p, bad) {
			t.Errorf("prompt holds member-qualified path %q:\n%s", bad, p)
		}
	}
}

func TestPromptMaterialNoWrapperNoConfigNoCandidates(t *testing.T) {
	q := promptQuestion()
	q.Caller.Wrapper, q.Config, q.Candidates = nil, nil, nil
	p := PromptMaterial(q)
	if strings.Contains(p, "post_json(path)") || strings.Contains(strings.ToLower(p), "wrapper") {
		t.Errorf("prompt shows a wrapper section without a wrapper:\n%s", p)
	}
	if !strings.Contains(p, "1. none") {
		t.Errorf("without candidates none must still be option 1:\n%s", p)
	}
	if !strings.Contains(p, "(no config values)") {
		t.Errorf("an empty config must say so:\n%s", p)
	}
}

// TestPromptMaterialHoldsRedactedFormsOnly builds questions through Assemble
// over source and config holding secrets: the prompt carries the excerpts as
// redacted upstream, verbatim, and building it redacts nothing again.
func TestPromptMaterialHoldsRedactedFormsOnly(t *testing.T) {
	const jwt = "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.abcDEF123_-xyz"
	py := "import requests\n\nAUTH = \"" + jwt + "\"\n\ndef show():\n" +
		"    return requests.get(\"http://user:pass@catalog-api:8080/items/7?token=abc123\", headers={\"x\": AUTH})\n"
	c := twoMemberCorpus()
	c.Files[1] = memFile("storefront", "shop/c.py", "python", py, SymbolSpan{ID: 2, Name: "show", Start: 5, End: 6})
	c.Config = append(c.Config, ConfigValue{Member: "storefront", File: "config.yaml", Line: 2,
		Key: "services.catalog.base_url", Value: c.Redactor.URL("http://user:pass@catalog-api:8080/?token=abc123")})
	fake := &recordingDecider{}
	cf := CaseFile{Cases: []Case{{Caller: "storefront:shop/c.py:6", Expect: "catalog-api:main.go:4"}}}
	mustAssemble(t, context.Background(), c, RunInput{Workspace: "w", Cases: cf, Extra: []Decider{fake}})
	if len(fake.qs) != 1 {
		t.Fatalf("questions = %d, want 1", len(fake.qs))
	}
	q := fake.qs[0]
	if q.Caller.SnippetStart != 5 {
		t.Errorf("SnippetStart = %d, want 5 (the enclosing symbol's first line)", q.Caller.SnippetStart)
	}
	before := c.Redactor.Counts()
	p := PromptMaterial(q)
	if after := c.Redactor.Counts(); after != before {
		t.Errorf("PromptMaterial changed redaction counts %+v → %+v", before, after)
	}
	for _, leak := range []string{jwt, "user:pass", "abc123", "token="} {
		if strings.Contains(p, leak) {
			t.Errorf("prompt leaks %q:\n%s", leak, p)
		}
	}
	for i, l := range strings.Split(q.Caller.Snippet, "\n") {
		if !strings.Contains(p, l) {
			t.Errorf("prompt lacks redacted snippet line %d %q verbatim:\n%s", i, l, p)
		}
	}
	if !strings.Contains(p, "url expression: "+q.Caller.URLExpr) {
		t.Errorf("prompt lacks the redacted URL expression %q:\n%s", q.Caller.URLExpr, p)
	}
}

func TestSnippetBounds(t *testing.T) {
	src := strings.Repeat("x\n", 60)
	f := memFile("m", "a.py", "python", src, SymbolSpan{Name: "s", Start: 10, End: 50})
	lo, hi := snippetBounds(f, 40)
	if lo != 20 || hi != 50 {
		t.Errorf("bounds = %d..%d, want 20..50", lo, hi)
	}
	if got := Snippet(f, 40); len(strings.Split(got, "\n")) != hi-lo+1 {
		t.Errorf("Snippet has %d lines, want %d", len(strings.Split(got, "\n")), hi-lo+1)
	}
	if lo, hi := snippetBounds(memFile("m", "b.py", "python", "a\nb\nc"), 2); lo != 1 || hi != 3 {
		t.Errorf("top-level bounds = %d..%d, want 1..3", lo, hi)
	}
}

func TestPromptShowsResolvedPath(t *testing.T) {
	q := promptQuestion()
	q.resolved = "/config/license"
	p := PromptMaterial(q)
	want := "  url expression: " + q.Caller.URLExpr + "\n  resolved path: /config/license\n"
	if !strings.Contains(p, want) {
		t.Errorf("prompt lacks the resolved path right after the url expression:\n%s", p)
	}
	if strings.Contains(PromptMaterial(promptQuestion()), "resolved path") {
		t.Errorf("prompt shows a resolved path line for a question without one")
	}
}

func TestPromptNamesPathHoles(t *testing.T) {
	q := promptQuestion()
	for _, mode := range []resolvedMode{resolvedStrict, resolvedUnchecked, resolvedTail} {
		q.resolved, q.resolvedMode = "/pools/{}/slots/{}", mode
		p := PromptMaterial(q)
		if !strings.Contains(p, ": /pools/{param}/slots/{param}") || strings.Contains(p, "{}") {
			t.Errorf("mode %d: holes not shown as {param}:\n%s", mode, p)
		}
	}
}

func TestPromptMarksUncheckedPath(t *testing.T) {
	q := promptQuestion()
	q.resolved, q.resolvedMode = "/items/list", resolvedUnchecked
	if p := PromptMaterial(q); !strings.Contains(p, "\n  resolved path: /items/list (host not found in config)\n") {
		t.Errorf("prompt lacks the unchecked suffix:\n%s", p)
	}
	q.resolvedMode = resolvedStrict
	if p := PromptMaterial(q); strings.Contains(p, "not checked") {
		t.Errorf("strict path carries the suffix:\n%s", p)
	}
}

func TestQwenSystemNamesResolvedPath(t *testing.T) {
	if !strings.Contains(qwenSystem, "resolved path") || !strings.Contains(qwenSystem, "host not found in config") {
		t.Errorf("qwen system text does not explain the resolved path line")
	}
}

// TestCallerMaterialIsPromptPrefix: the caller part of the prompt (caller,
// resolved path, excerpts, wrapper, config) comes first and names no
// candidate.
func TestCallerMaterialIsPromptPrefix(t *testing.T) {
	for _, q := range []Question{promptQuestion(), func() Question {
		q := promptQuestion()
		q.Caller.Wrapper, q.Config = nil, nil
		q.resolved, q.resolvedMode = "/api/invoices/{}/pay", resolvedTail
		return q
	}()} {
		cm, pm := CallerMaterial(q), PromptMaterial(q)
		if cm == "" || !strings.HasPrefix(pm, cm) {
			t.Errorf("PromptMaterial does not start with CallerMaterial:\n%s\n---\n%s", cm, pm)
		}
		for _, e := range q.Candidates {
			if strings.Contains(cm, e.ID()) {
				t.Errorf("CallerMaterial names candidate %s:\n%s", e.ID(), cm)
			}
		}
		if strings.Contains(cm, "Candidates") || !strings.Contains(cm, "Config values") {
			t.Errorf("CallerMaterial sections wrong:\n%s", cm)
		}
	}
}

// TestPromptUnchangedBySeveral: the template is the same for a prepared
// several call as for the text-rule resolution (FR-014); only Res.Full, which
// feeds the "resolved path" line, changes the text.
func TestPromptUnchangedBySeveral(t *testing.T) {
	q := promptQuestion()
	q.Caller.Res = &Resolution{State: StatePartial, Segments: []string{"api", "invoices", "pay"}, Pattern: "/api/invoices/*/pay"}
	before := PromptMaterial(q)
	q.Caller.Res = &Resolution{
		State: StateSeveral, Segments: []string{"api", "invoices", "pay"}, Pattern: "/api/invoices/*/pay",
		Closed: true, ValueSets: true, OwnLocal: true, Patterns: []string{"/api/invoices/1/pay", "/api/invoices/2/pay"},
		Values: []ValueRes{{Full: "/api/invoices/1/pay", Pattern: "/api/invoices/1/pay"}, {Full: "/api/invoices/2/pay", Pattern: "/api/invoices/2/pay"}},
	}
	if after := PromptMaterial(q); after != before {
		t.Errorf("prompt changed by value-set fields:\n--- before\n%s\n--- after\n%s", before, after)
	}
}
