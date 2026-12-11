package httpeval

import (
	"fmt"
	"testing"
)

func ep(member, file string, line int, method, tmpl string) Endpoint {
	return Endpoint{Ref: Ref{Member: member, File: file, Line: line}, Method: method, Template: tmpl, Norm: Normalize(tmpl)}
}

func ids(es []Endpoint) []string {
	var out []string
	for _, e := range es {
		out = append(out, e.ID())
	}
	return out
}

func TestShortlistOrdering(t *testing.T) {
	all := []Endpoint{
		ep("m", "a.go", 5, "POST", "/items/{id}"),
		ep("m", "a.go", 4, "GET", "/other"),
		ep("m", "a.go", 3, "GET", "/items/{id}/reviews"),
		ep("m", "a.go", 2, "GET", "/items/{id}"),
		ep("m", "a.go", 1, "", "/items"),
	}
	c := Caller{Method: "GET", URLExpr: `f"http://h/items/{x}"`}
	got := ids(Shortlist(c, nil, all))
	want := []string{"m:a.go:2", "m:a.go:1", "m:a.go:3", "m:a.go:4", "m:a.go:5"}
	// the segment-matching GET /items/{id} leads (the host check is off in Shortlist);
	// then by shared segments (/items, reviews), /other, and the POST filler last.
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("got %v want %v", got, want)
	}
}

func TestShortlistCapsAndFiller(t *testing.T) {
	var all []Endpoint
	for i := 0; i < 30; i++ {
		all = append(all, ep("m", "f.go", i+1, "POST", "/items/{id}"))
	}
	all = append(all, ep("n", "g.go", 1, "GET", "/zzz"))
	got := Shortlist(Caller{Method: "GET", URLExpr: `"/items/7"`}, nil, all)
	if len(got) != ShortlistSize {
		t.Fatalf("len %d", len(got))
	}
	if got[0].ID() != "n:g.go:1" {
		t.Errorf("method-agreeing endpoint must come first, got %v", ids(got)[:2])
	}
	if got[1].Method != "POST" {
		t.Errorf("mismatched methods are filler after: %v", got[1])
	}
	few := Shortlist(Caller{Method: "GET", URLExpr: `"/items/7"`}, nil, all[:3])
	if len(few) != 3 {
		t.Errorf("filler fills when fewer than 20: %d", len(few))
	}
}

func TestShortlistOwnMemberAndStable(t *testing.T) {
	all := []Endpoint{ep("self", "s.py", 1, "GET", "/items/{id}"), ep("other", "o.go", 1, "GET", "/items/{id}")}
	c := Caller{Ref: Ref{Member: "self"}, Method: "GET", URLExpr: `"/items/7"`}
	a, b := ids(Shortlist(c, nil, all)), ids(Shortlist(c, nil, []Endpoint{all[1], all[0]}))
	if len(a) != 2 || fmt.Sprint(a) != fmt.Sprint(b) {
		t.Errorf("not stable/complete: %v vs %v", a, b)
	}
}

func TestShortlistUnresolvedUsesLiteralsAndConfig(t *testing.T) {
	all := []Endpoint{ep("m", "a", 1, "GET", "/zzz"), ep("m", "a", 2, "GET", "/api/invoices/{id}"), ep("m", "a", 3, "GET", "/x/{id}")}
	c := Caller{Method: "GET", URLExpr: `f"{UNKNOWN}/invoices/{i}"`}
	got := Shortlist(c, nil, all)
	if got[0].ID() != "m:a:2" {
		t.Errorf("literal segment overlap should rank first: %v", ids(got))
	}
}

// TestShortlistCSharpSegmentsIgnoreCase: a C# route's literal segments score
// against the caller's regardless of case, so the PascalCase controller route
// outranks an endpoint sharing fewer segments; a Python route keeps case.
func TestShortlistCSharpSegmentsIgnoreCase(t *testing.T) {
	cs := ep("billing-api", "Controllers/InvoicesController.cs", 5, "GET", "/api/Invoices/{id}")
	cs.Language = "csharp"
	py := ep("a-orders", "orders.py", 1, "GET", "/api/orders")
	py.Language = "python"
	pyUpper := ep("a-orders", "orders.py", 2, "GET", "/api/Invoices")
	pyUpper.Language = "python"
	c := Caller{Method: "GET", URLExpr: `f"{UNKNOWN_BASE}/api/invoices/{x}"`}
	got := ids(Shortlist(c, nil, []Endpoint{py, pyUpper, cs}))
	if want := []string{cs.ID(), py.ID(), pyUpper.ID()}; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("shortlist %v, want %v", got, want)
	}
	// A resolved path segment-matches the C# route regardless of case.
	c = Caller{Method: "GET", URLExpr: `"/api/invoices/7"`}
	if got := ids(Shortlist(c, nil, []Endpoint{py, cs})); got[0] != cs.ID() {
		t.Errorf("resolved shortlist %v, want the C# route first", got)
	}
}

func TestShortlistUsesPathConstants(t *testing.T) {
	consts := buildPathConsts([]FileText{ft("python", "a.py", "apis = SimpleNamespace(list_items=\"/items/active\")")})["m"]
	all := []Endpoint{
		ep("m", "a.py", 1, "GET", "/items/{id}"),
		ep("m", "a.py", 2, "GET", "/orders/active"),
		ep("m", "a.py", 3, "GET", "/items/active"),
	}
	c := Caller{Method: "GET", URLExpr: "self.get_url(path=apis.list_items)", consts: consts}
	got := Shortlist(c, nil, all)
	if got[0].ID() != "m:a.py:3" {
		t.Errorf("got %v", ids(got))
	}
}

func TestShortlistWrapperTailSegments(t *testing.T) {
	all := []Endpoint{
		ep("m", "a.py", 1, "GET", "/zzz"),
		ep("m", "a.py", 2, "GET", "/manage/state"),
	}
	c := Caller{Method: "GET", URLExpr: "base",
		Wrapper: &WrapperSite{Param: "url", URLExpr: `f"{url}/manage/state"`}}
	if got := Shortlist(c, nil, all); got[0].ID() != "m:a.py:2" {
		t.Errorf("got %v", ids(got))
	}
}

func TestShortlistLocalVariableSegments(t *testing.T) {
	src := "class A {\n  void M() {\n    var url = $\"{baseUrl}/items/ready\";\n    client.GetAsync(url);\n  }\n  void N() {\n    var url = $\"{baseUrl}/items/ready\";\n    url = Other();\n    client.GetAsync(url);\n  }\n  void P() {\n    client.GetAsync(url);\n    var url = $\"{baseUrl}/items/late\";\n  }\n}"
	f := ft("csharp", "A.cs", src, SymbolSpan{Name: "M", Start: 2, End: 5}, SymbolSpan{Name: "N", Start: 6, End: 10}, SymbolSpan{Name: "P", Start: 11, End: 14})
	all := []Endpoint{
		ep("m", "a.cs", 1, "GET", "/zzz"),
		ep("m", "a.cs", 2, "GET", "/items/ready"),
		ep("m", "a.cs", 3, "GET", "/items/late"),
	}
	mk := func(line int) Caller {
		c := Caller{Ref: Ref{Member: "m", File: "A.cs", Line: line}, Method: "GET", URLExpr: "url"}
		c.locals = localPathTexts(f, c)
		return c
	}
	if got := Shortlist(mk(4), nil, all); got[0].ID() != "m:a.cs:2" {
		t.Errorf("single assignment: %v", ids(got))
	}
	if got := Shortlist(mk(9), nil, all); got[0].ID() != "m:a.cs:1" {
		t.Errorf("assigned twice must contribute nothing: %v", ids(got))
	}
	if got := Shortlist(mk(12), nil, all); got[0].ID() != "m:a.cs:1" {
		t.Errorf("assignment after the call must not count: %v", ids(got))
	}
}

func closedCaller(method string, vals ...ValueRes) Caller {
	var pats []string
	for _, v := range vals {
		pats = append(pats, v.Pattern)
	}
	return Caller{Method: method, URLExpr: "url", Res: &Resolution{Closed: true, ValueSets: true, State: StateSeveral, Values: vals, Patterns: pats}}
}

// TestShortlistValueSetBestValueScores: a two-value call ranks by the best
// score over its values, so the second value's endpoint leads.
func TestShortlistValueSetBestValueScores(t *testing.T) {
	all := []Endpoint{
		ep("m", "a", 1, "GET", "/zzz"),
		ep("m", "a", 2, "GET", "/items/{id}"),
		ep("m", "a", 3, "GET", "/orders/recent/all"),
	}
	c := closedCaller("GET",
		ValueRes{Segments: []string{"items"}, Pattern: "/items/*"},
		ValueRes{Segments: []string{"orders", "recent", "all"}, Pattern: "/orders/recent/all"})
	if got := ids(Shortlist(c, nil, all)); got[0] != "m:a:3" {
		t.Errorf("got %v", got)
	}
}

// TestShortlistClosedReachingFirst: an endpoint some value may reach leads
// even when a non-reaching one shares more segments.
func TestShortlistClosedReachingFirst(t *testing.T) {
	all := []Endpoint{
		ep("m", "a", 1, "GET", "/items/recent/old"),
		ep("m", "a", 2, "GET", "/items/{id}"),
	}
	c := closedCaller("GET", ValueRes{Segments: []string{"items", "recent"}, Pattern: "/items/recent/*/x"},
		ValueRes{Segments: []string{"items"}, Pattern: "/items/7"})
	if got := ids(Shortlist(c, nil, all)); got[0] != "m:a:2" {
		t.Errorf("reaching endpoint must lead: %v", got)
	}
	// open set: unchanged, the higher score leads
	c.Res.Closed = false
	c.Res.Segments = []string{"items", "recent"}
	if got := ids(Shortlist(c, nil, all)); got[0] != "m:a:1" {
		t.Errorf("open set must rank as today: %v", got)
	}
}

// TestShortlistNClosedCap: under a cap the reaching endpoint stays even though
// it scores lower than the endpoints that do not reach.
func TestShortlistNClosedCap(t *testing.T) {
	var all []Endpoint
	for i := 1; i <= 4; i++ {
		all = append(all, ep("m", "a", i, "GET", fmt.Sprintf("/a/b/{id}/d%d", i)))
	}
	all = append(all, ep("m", "a", 9, "GET", "/{x}/{y}/{z}"))
	c := closedCaller("GET", ValueRes{Segments: []string{"a", "b"}, Pattern: "/a/b/c"})
	got := ShortlistN(c, nil, all, 2)
	if len(got) != 2 || got[0].ID() != "m:a:9" {
		t.Errorf("got %v", ids(got))
	}
}

// TestShortlistClosedCSharpFold: a C# endpoint whose casing differs from the
// pattern is ranked as reaching.
func TestShortlistClosedCSharpFold(t *testing.T) {
	cs := ep("m", "a", 2, "GET", "/Items/{id}")
	cs.Language = "csharp"
	all := []Endpoint{ep("m", "a", 1, "GET", "/zzz/{id}"), cs}
	c := closedCaller("GET", ValueRes{Pattern: "/items/*"})
	if got := ids(Shortlist(c, nil, all)); got[0] != "m:a:2" {
		t.Errorf("case-folded endpoint must lead: %v", got)
	}
	cs.Language = "python"
	all[1] = cs
	if got := ids(Shortlist(c, nil, all)); got[0] != "m:a:1" {
		t.Errorf("exact-case endpoint is not reached: %v", got)
	}
}
