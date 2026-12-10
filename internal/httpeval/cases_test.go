package httpeval

import (
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
)

func writeCases(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "cases.yaml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadCasesRoundTrip(t *testing.T) {
	p := writeCases(t, `# comment
workspace: http-demo
seed: 42
extra: ignored
cases:
  # shortlist comment
  - caller: storefront:shop/billing_client.py:18
    expect: billing-api:Controllers/InvoicesController.cs:22
    tags: [wrapper]
  - caller: storefront:shop/x.py:3
    expect: none
`)
	cf, err := LoadCases(p)
	if err != nil {
		t.Fatal(err)
	}
	seed := int64(42)
	want := CaseFile{Workspace: "http-demo", Seed: &seed, Cases: []Case{
		{Caller: "storefront:shop/billing_client.py:18", Expect: "billing-api:Controllers/InvoicesController.cs:22", Tags: []string{"wrapper"}},
		{Caller: "storefront:shop/x.py:3", Expect: "none"},
	}}
	if !reflect.DeepEqual(cf, want) {
		t.Fatalf("got %+v, want %+v", cf, want)
	}
}

func TestLoadCasesNoSeed(t *testing.T) {
	cf, err := LoadCases(writeCases(t, "cases:\n  - caller: a:b:1\n    expect: none\n"))
	if err != nil || cf.Seed != nil {
		t.Fatalf("err=%v seed=%v", err, cf.Seed)
	}
}

func TestLoadCasesEmptyExpect(t *testing.T) {
	for _, body := range []string{
		"cases:\n  - caller: storefront:shop/a.py:9\n    expect:\n",
		"cases:\n  - caller: storefront:shop/a.py:9\n",
	} {
		_, err := LoadCases(writeCases(t, body))
		if err == nil || !strings.Contains(err.Error(), "storefront:shop/a.py:9") {
			t.Fatalf("want error naming caller, got %v", err)
		}
	}
}

func TestLoadCasesMissingFile(t *testing.T) {
	if _, err := LoadCases(filepath.Join(t.TempDir(), "nope.yaml")); err == nil {
		t.Fatal("want error")
	}
}

func candCaller(member, file string, line int) Caller {
	return Caller{Ref: Ref{Member: member, File: file, Line: line}, Language: "python", Method: "GET"}
}

func candEndpoint(member, file string, line int) Endpoint {
	return Endpoint{Ref: Ref{Member: member, File: file, Line: line}, Method: "GET",
		Template: "/RAW/{id}", Handler: "RawHandler", ShownTemplate: "/items/{id}", ShownHandler: "getItem"}
}

func TestWriteCandidatesRoundTripsOnceFilled(t *testing.T) {
	callers := []Caller{candCaller("storefront", "shop/a.py", 3), candCaller("storefront", "shop/b.py", 9)}
	ep := candEndpoint("catalog-api", "main.go", 10)
	short := map[string][]Endpoint{callers[0].ID(): {ep}}
	var b strings.Builder
	if err := WriteCandidates(&b, "http-demo", callers, short, nil); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	if !strings.Contains(out, "# catalog-api:main.go:10") || !strings.Contains(out, "GET") ||
		!strings.Contains(out, "/items/{id}") || !strings.Contains(out, "getItem") {
		t.Errorf("shortlist comment line missing:\n%s", out)
	}
	for _, raw := range []string{"/RAW/", "RawHandler"} {
		if strings.Contains(out, raw) {
			t.Errorf("output holds raw %q, want display forms only:\n%s", raw, out)
		}
	}
	if strings.Contains(out, "seed:") {
		t.Errorf("seed written without a seed:\n%s", out)
	}
	if n := strings.Count(out, "    tags: []"); n != 2 {
		t.Errorf("tags: [] written %d times, want 2:\n%s", n, out)
	}
	if _, err := LoadCases(writeCases(t, out)); err == nil || !strings.Contains(err.Error(), callers[0].ID()) {
		t.Errorf("unfilled file: err %v, want an empty-expect error naming the first caller", err)
	}
	filled := strings.ReplaceAll(out, "    expect:\n", "    expect: none\n")
	cf, err := LoadCases(writeCases(t, filled))
	if err != nil {
		t.Fatalf("filled file: %v\n%s", err, filled)
	}
	if cf.Workspace != "http-demo" || len(cf.Cases) != 2 || cf.Cases[1].Caller != callers[1].ID() || cf.Cases[0].Expect != "none" {
		t.Errorf("parsed %+v", cf)
	}
}

func TestWriteCandidatesSeedAndOneLineComments(t *testing.T) {
	c := candCaller("storefront", "shop/a.py", 3)
	ep := candEndpoint("catalog-api", "main.go", 10)
	ep.ShownTemplate = "/items\nexpect: injected"
	seed := int64(7)
	var b strings.Builder
	if err := WriteCandidates(&b, "w", []Caller{c}, map[string][]Endpoint{c.ID(): {ep}}, &seed); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.String(), "seed: 7\n") {
		t.Errorf("seed missing:\n%s", b.String())
	}
	for _, l := range strings.Split(b.String(), "\n") {
		if strings.Contains(l, "injected") && !strings.HasPrefix(strings.TrimSpace(l), "#") {
			t.Errorf("a newline in a display field escaped the comment: %q", l)
		}
	}
	if _, err := LoadCases(writeCases(t, strings.ReplaceAll(b.String(), "    expect:\n", "    expect: none\n"))); err != nil {
		t.Errorf("seeded file does not load once filled: %v", err)
	}
}

func sampleCallers() []Caller {
	var cs []Caller
	for _, m := range []string{"billing-api", "catalog-api", "storefront"} {
		for i := 1; i <= 6; i++ {
			cs = append(cs, candCaller(m, "f.py", i))
		}
	}
	return cs
}

func callerIDs(cs []Caller) []string {
	var out []string
	for _, c := range cs {
		out = append(out, c.ID())
	}
	return out
}

func TestSampleDeterministicAndSpread(t *testing.T) {
	all := sampleCallers()
	a, b := Sample(all, 5, 42), Sample(all, 5, 42)
	if !reflect.DeepEqual(callerIDs(a), callerIDs(b)) || len(a) != 5 {
		t.Fatalf("same seed gave %v and %v, want the same 5", callerIDs(a), callerIDs(b))
	}
	differs := false
	for s := int64(1); s < 20 && !differs; s++ {
		differs = !reflect.DeepEqual(callerIDs(Sample(all, 5, s)), callerIDs(a))
	}
	if !differs {
		t.Error("every seed gave the same sample")
	}
	for s := int64(0); s < 30; s++ {
		got := Sample(all, 3, s)
		members := map[string]bool{}
		for _, c := range got {
			members[c.Member] = true
		}
		if len(got) != 3 || len(members) != 3 {
			t.Fatalf("seed %d: %v, want 3 callers from 3 members", s, callerIDs(got))
		}
	}
	if sorted := callerIDs(a); !sort.StringsAreSorted(sorted) {
		t.Errorf("sample %v not in id order", sorted)
	}
	if got := Sample(all, 0, 1); len(got) != len(all) {
		t.Errorf("n=0 gave %d, want all %d", len(got), len(all))
	}
	if got := Sample(all, 100, 1); len(got) != len(all) {
		t.Errorf("n>len gave %d, want all %d", len(got), len(all))
	}
	if got := Sample(all, 2, 1); len(got) != 2 {
		t.Errorf("n below members gave %d, want 2", len(got))
	}
}

// TestWorkspaceMismatch: a cases file labelled for another workspace gets a
// warning (its cases would all be stale); a matching or unnamed one does not.
func TestWorkspaceMismatch(t *testing.T) {
	if w, ok := WorkspaceMismatch(CaseFile{Workspace: "other"}, "http-demo"); !ok ||
		!strings.Contains(w, `"other"`) || !strings.Contains(w, `"http-demo"`) || !strings.Contains(w, "stale") {
		t.Errorf("mismatch warning %q, %v", w, ok)
	}
	for _, ws := range []string{"", "http-demo"} {
		if w, ok := WorkspaceMismatch(CaseFile{Workspace: ws}, "http-demo"); ok {
			t.Errorf("workspace %q: unexpected warning %q", ws, w)
		}
	}
}

// TestWriteCandidatesCallLine: each caller's block opens with one comment line
// giving its method and its (redacted upstream) URL expression, folded to one
// line, so the labeller need not open the source.
func TestWriteCandidatesCallLine(t *testing.T) {
	a := candCaller("storefront", "shop/a.py", 3)
	a.Method, a.URLExpr = "POST", "f\"{BASE}/invoices\nexpect: injected\""
	b := candCaller("storefront", "shop/b.py", 9)
	b.Method, b.URLExpr = "", "url"
	ep := candEndpoint("catalog-api", "main.go", 10)
	var out strings.Builder
	if err := WriteCandidates(&out, "w", []Caller{a, b}, map[string][]Endpoint{a.ID(): {ep}}, nil); err != nil {
		t.Fatal(err)
	}
	want := "cases:\n" +
		"  # call: POST f\"{BASE}/invoices expect: injected\"\n" +
		"  # path: unresolved unknown\n" +
		"  # catalog-api:main.go:10  GET    /items/{id}  getItem\n" +
		"  - caller: storefront:shop/a.py:3\n    expect:\n    tags: []\n" +
		"  # call: ? url\n" +
		"  # path: unresolved unknown\n" +
		"  - caller: storefront:shop/b.py:9\n    expect:\n    tags: []\n"
	if got := out.String(); !strings.HasSuffix(got, want) {
		t.Errorf("got\n%s\nwant suffix\n%s", got, want)
	}
}

// TestWriteCandidatesPathComment: each caller's block carries its path state
// and, when not resolved, its source on one comment line.
func TestWriteCandidatesPathComment(t *testing.T) {
	a := candCaller("storefront", "shop/a.py", 3)
	a.Res = &Resolution{State: StateUnresolved, Source: SourceParameter}
	b := candCaller("storefront", "shop/b.py", 9)
	b.Res = &Resolution{State: StateResolved, Full: "http://x/y"}
	c := candCaller("storefront", "shop/c.py", 1)
	var out strings.Builder
	if err := WriteCandidates(&out, "w", []Caller{a, b, c}, nil, nil); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"  # path: unresolved parameter\n", "  # path: resolved\n"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in\n%s", want, out.String())
		}
	}
	if n := strings.Count(out.String(), "# path:"); n != 3 {
		t.Errorf("%d path lines, want 3 (a caller with no resolution reads unresolved)", n)
	}
	if !strings.Contains(out.String(), "  # path: unresolved unknown\n") {
		t.Errorf("caller without resolution should read unresolved unknown:\n%s", out.String())
	}
}
