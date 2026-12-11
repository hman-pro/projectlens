package httpeval

import (
	"reflect"
	"strings"
	"testing"
)

func wrapperCorpus(files []FileText, sites map[symKey][]CallSite) *Corpus {
	c := &Corpus{Files: files, Redactor: NewRedactor(), sites: sites}
	return c
}

func TestBuildCallersWrapper(t *testing.T) {
	// storefront/client.py: wrapper fetch(self, path, q=None) at lines 2-3.
	client := FileText{Member: "storefront", Path: "client.py", Language: "python",
		Lines:   strings.Split("class Api:\n    def fetch(self, path, q=None):\n        return self.client.get(path)\n", "\n"),
		Symbols: []SymbolSpan{{ID: 10, Name: "fetch", Signature: "def fetch(self, path, q=None)", Start: 2, End: 3}}}
	svc := FileText{Member: "storefront", Path: "svc.py", Language: "python",
		Lines: strings.Split(strings.Join([]string{
			"def list_items(api):",             // 1
			"    return api.fetch(\"/items\")", // 2
			"",
			"def get_item(api, i):", // 4
			"    return api.fetch(q=1, path=f\"/items/{i}\")", // 5
			"",
			"def no_line(api):", // 7
			"    x = 1",
			"    return api.fetch(\"/zero\")", // 9
		}, "\n"), "\n"),
		Symbols: []SymbolSpan{
			{ID: 20, Name: "list_items", Start: 1, End: 2},
			{ID: 21, Name: "get_item", Start: 4, End: 5},
			{ID: 22, Name: "no_line", Start: 7, End: 9},
		}}
	sym := func(id int64) SymbolSpan {
		for _, s := range svc.Symbols {
			if s.ID == id {
				return s
			}
		}
		return SymbolSpan{}
	}
	site := func(id int64, line int) CallSite {
		return CallSite{Member: "storefront", Caller: sym(id), File: "svc.py", Line: line}
	}
	sites := map[symKey][]CallSite{{"storefront", 10}: {
		site(20, 2), site(21, 5), site(22, 0), site(20, 2), // duplicate edge dedupes
	}}
	c := wrapperCorpus([]FileText{client, svc}, sites)
	raw := ExtractCalls(client)
	if len(raw) != 1 || raw[0].URLExpr != "path" {
		t.Fatalf("raw = %+v", raw)
	}

	got := BuildCallers(c, raw)
	if len(got) != 3 {
		t.Fatalf("callers = %+v", got)
	}
	want := []struct {
		line int
		sym  string
		expr string
	}{{2, "list_items", `"/items"`}, {5, "get_item", `f"/items/{i}"`}, {9, "no_line", `"/zero"`}}
	for i, w := range want {
		g := got[i]
		if g.Line != w.line || g.Symbol != w.sym || g.URLExpr != w.expr || g.File != "svc.py" || g.Member != "storefront" {
			t.Errorf("caller %d = %+v", i, g)
		}
		if g.Wrapper == nil || g.Wrapper.Symbol != "fetch" || g.Wrapper.Param != "path" || g.Wrapper.Line != 3 || g.Wrapper.File != "client.py" {
			t.Errorf("wrapper %d = %+v", i, g.Wrapper)
		}
		if g.Wrapper != nil && g.Wrapper.URLExpr != "path" {
			t.Errorf("wrapper %d URLExpr = %q, want the raw call's expression", i, g.Wrapper.URLExpr)
		}
		if g.Method != "GET" || g.Language != "python" || !strings.Contains(g.Snippet, "fetch") {
			t.Errorf("caller %d fields = %+v", i, g)
		}
	}

	// A wrapper without call sites stays one caller (the raw call).
	got = BuildCallers(wrapperCorpus([]FileText{client, svc}, nil), raw)
	if len(got) != 1 || got[0].Wrapper != nil || got[0].URLExpr != "path" || got[0].Symbol != "fetch" || got[0].Line != 3 {
		t.Fatalf("no sites = %+v", got)
	}

	// A call with no parameter in its URL is one caller, never a wrapper.
	lit := FileText{Member: "storefront", Path: "lit.py", Language: "python",
		Lines:   strings.Split("def ping(path):\n    return requests.get(\"/path/health\")", "\n"),
		Symbols: []SymbolSpan{{ID: 30, Name: "ping", Signature: "def ping(path)", Start: 1, End: 2}}}
	got = BuildCallers(wrapperCorpus([]FileText{lit}, map[symKey][]CallSite{{"storefront", 30}: {site(20, 2)}}), ExtractCalls(lit))
	if len(got) != 1 || got[0].Wrapper != nil || got[0].URLExpr != `"/path/health"` {
		t.Fatalf("literal = %+v", got)
	}

	// Top-level code is never a wrapper and keeps <top-level>.
	top := FileText{Member: "storefront", Path: "top.py", Language: "python", Lines: []string{`requests.get("/x")`}}
	got = BuildCallers(wrapperCorpus([]FileText{top}, nil), ExtractCalls(top))
	if len(got) != 1 || got[0].Symbol != TopLevel {
		t.Fatalf("top = %+v", got)
	}
}

func TestBuildCallersKeywordAndCSharp(t *testing.T) {
	api := FileText{Member: "billing-api", Path: "Api.cs", Language: "csharp",
		Lines:   strings.Split("class Api {\n  Task<R> Send(string verb, string route) {\n    return http.GetAsync(route);\n  }\n}", "\n"),
		Symbols: []SymbolSpan{{ID: 1, Name: "Send", Signature: "Task<R> Send(string verb, string route)", Start: 2, End: 4}}}
	use := FileText{Member: "billing-api", Path: "Use.cs", Language: "csharp",
		Lines:   strings.Split("class U {\n  void Go() {\n    api.Send(route: \"/invoices\", verb: \"GET\");\n  }\n}", "\n"),
		Symbols: []SymbolSpan{{ID: 2, Name: "Go", Signature: "void Go()", Start: 2, End: 4}}}
	sites := map[symKey][]CallSite{{"billing-api", 1}: {{Member: "billing-api", Caller: use.Symbols[0], File: "Use.cs", Line: 3}}}
	got := BuildCallers(wrapperCorpus([]FileText{api, use}, sites), ExtractCalls(api))
	if len(got) != 1 || got[0].URLExpr != `"/invoices"` || got[0].Wrapper == nil || got[0].Wrapper.Param != "route" {
		t.Fatalf("csharp = %+v", got)
	}
}

func TestParseParams(t *testing.T) {
	tests := []struct {
		lang, sig string
		want      []string
	}{
		{"python", "def fetch(self, path, *, q=None, **kw)", []string{"path", "q", "kw"}},
		{"python", "async def f(cls, a: str = \"x,y\", b: Dict[str, int] = {}) -> None", []string{"a", "b"}},
		{"python", "def f(a, /, *args)", []string{"a", "args"}},
		{"csharp", "Task<R> Send(string verb, Dictionary<string, int> map, int n = 3)", []string{"verb", "map", "n"}},
		{"csharp", "static string Get(this HttpClient c, params string[] parts)", []string{"parts"}},
		{"go", "func (c *Client) Get(ctx context.Context, path string, id, n int, rest ...string) error", []string{"ctx", "path", "id", "n", "rest"}},
		{"go", "func get()", nil},
		{"go", "// Get fetches the item (see docs) by path.\n// It retries (twice).\nfunc (c *Client) Get(ctx context.Context, path string) error", []string{"ctx", "path"}},
		{"go", "/* Get (x) */\nfunc Get(path string)", []string{"path"}},
	}
	for _, tc := range tests {
		got := paramNames(tc.lang, tc.sig)
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s %q = %v, want %v", tc.lang, tc.sig, got, tc.want)
		}
	}
}

func TestUsedIdentifiers(t *testing.T) {
	tests := []struct {
		lang, expr string
		want       []string
	}{
		{"python", `f"/items/{item_id}"`, []string{"item_id"}},
		{"python", `"/items/path"`, nil},
		{"python", `BASE + path`, []string{"BASE", "path"}},
		{"csharp", `$"/inv/{id}"`, []string{"id"}},
		{"go", `fmt.Sprintf("/x/%s", id)`, []string{"fmt", "id"}},
	}
	for _, tc := range tests {
		if got := usedIdentifiers(tc.lang, tc.expr); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%q = %v, want %v", tc.expr, got, tc.want)
		}
	}
}

func TestBuildCallersGoDocComment(t *testing.T) {
	api := FileText{Member: "catalog-api", Path: "client.go", Language: "go",
		Lines:   strings.Split("package c\nfunc (c *Client) Get(ctx context.Context, path string) error {\n\t_, err := http.Get(path)\n\treturn err\n}", "\n"),
		Symbols: []SymbolSpan{{ID: 1, Name: "Get", Signature: "// Get fetches (it).\nfunc (c *Client) Get(ctx context.Context, path string) error", Start: 2, End: 5}}}
	use := FileText{Member: "catalog-api", Path: "use.go", Language: "go",
		Lines:   strings.Split("package c\nfunc Run() {\n\tclient.Get(ctx, \"/items\")\n}", "\n"),
		Symbols: []SymbolSpan{{ID: 2, Name: "Run", Signature: "func Run()", Start: 2, End: 4}}}
	sites := map[symKey][]CallSite{{"catalog-api", 1}: {{Member: "catalog-api", Caller: use.Symbols[0], File: "use.go", Line: 3}}}
	got := BuildCallers(wrapperCorpus([]FileText{api, use}, sites), ExtractCalls(api))
	if len(got) != 1 || got[0].URLExpr != `"/items"` || got[0].Wrapper == nil || got[0].Wrapper.Param != "path" {
		t.Fatalf("go = %+v", got)
	}
}

func TestBuildCallersUniqueIDs(t *testing.T) {
	// (b) one wrapper, two raw calls using the parameter.
	client := FileText{Member: "storefront", Path: "client.py", Language: "python",
		Lines:   strings.Split("def fetch(path, m):\n    if m:\n        return session.get(path)\n    return session.post(path)", "\n"),
		Symbols: []SymbolSpan{{ID: 1, Name: "fetch", Signature: "def fetch(path, m)", Start: 1, End: 4}}}
	use := FileText{Member: "storefront", Path: "use.py", Language: "python",
		Lines:   strings.Split("def run():\n    fetch(\"/items\", 1)", "\n"),
		Symbols: []SymbolSpan{{ID: 2, Name: "run", Signature: "def run()", Start: 1, End: 2}}}
	site := CallSite{Member: "storefront", Caller: use.Symbols[0], File: "use.py", Line: 2}
	got := BuildCallers(wrapperCorpus([]FileText{client, use}, map[symKey][]CallSite{{"storefront", 1}: {site}}), ExtractCalls(client))
	if len(got) != 1 || got[0].Method != "GET" || got[0].Wrapper == nil {
		t.Fatalf("two raw calls = %+v", got)
	}

	// (a) an ambiguous edge into two wrappers named fetch.
	other := FileText{Member: "storefront", Path: "other.py", Language: "python",
		Lines:   strings.Split("def fetch(path):\n    return session.get(path)", "\n"),
		Symbols: []SymbolSpan{{ID: 3, Name: "fetch", Signature: "def fetch(path)", Start: 1, End: 2}}}
	two := map[symKey][]CallSite{{"storefront", 1}: {site}, {"storefront", 3}: {site}}
	raw := append(ExtractCalls(other), ExtractCalls(client)...)
	got = BuildCallers(wrapperCorpus([]FileText{client, other, use}, two), raw)
	ids := map[string]bool{}
	for _, g := range got {
		if ids[g.ID()] {
			t.Errorf("duplicate id %s", g.ID())
		}
		ids[g.ID()] = true
	}
	if len(got) != 1 || got[0].Wrapper.File != "other.py" {
		t.Fatalf("ambiguous = %+v", got)
	}
	// The caller kept for the shared id may call either wrapper: its set is
	// open, never the first wrapper's values.
	if got[0].vals == nil || got[0].vals.Closed || got[0].vals.Reason != ReasonAmbiguousCall || got[0].vq != nil {
		t.Errorf("kept caller's set = %+v (query %+v), want open ambiguous_call", got[0].vals, got[0].vq)
	}
	// (b) again: two raw calls of one wrapper with the same URL expression
	// give the same values, so the kept caller keeps its query.
	got = BuildCallers(wrapperCorpus([]FileText{client, use}, map[symKey][]CallSite{{"storefront", 1}: {site}}), ExtractCalls(client))
	if got[0].vals != nil || got[0].vq == nil {
		t.Errorf("one wrapper, same URL: set %+v, query %+v, want the query kept", got[0].vals, got[0].vq)
	}
}

// TestBuildCallersAmbiguousSite: a call site reached only through an
// ambiguous edge may call another wrapper of the name, so its set is open
// (ambiguous_call), not bound to this wrapper's parameter.
func TestBuildCallersAmbiguousSite(t *testing.T) {
	client := FileText{Member: "storefront", Path: "client.py", Language: "python",
		Lines:   strings.Split("def fetch(path):\n    return session.get(path)", "\n"),
		Symbols: []SymbolSpan{{ID: 1, Name: "fetch", Signature: "def fetch(path)", Start: 1, End: 2}}}
	use := FileText{Member: "storefront", Path: "use.py", Language: "python",
		Lines:   strings.Split("def run():\n    fetch(\"/items\")\n\ndef sure():\n    fetch(\"/orders\")", "\n"),
		Symbols: []SymbolSpan{{ID: 2, Name: "run", Signature: "def run()", Start: 1, End: 2}, {ID: 3, Name: "sure", Signature: "def sure()", Start: 4, End: 5}}}
	sites := map[symKey][]CallSite{{"storefront", 1}: {
		{Member: "storefront", Caller: use.Symbols[0], File: "use.py", Line: 2, Ambiguous: true},
		{Member: "storefront", Caller: use.Symbols[1], File: "use.py", Line: 5},
	}}
	got := BuildCallers(wrapperCorpus([]FileText{client, use}, sites), ExtractCalls(client))
	if len(got) != 2 {
		t.Fatalf("callers = %+v", got)
	}
	if g := got[0]; g.Line != 2 || g.URLExpr != `"/items"` || g.vals == nil || g.vals.Reason != ReasonAmbiguousCall || g.vq != nil {
		t.Errorf("ambiguous site = %+v (set %+v)", g, g.vals)
	}
	if g := got[1]; g.Line != 5 || g.vals != nil || g.vq == nil {
		t.Errorf("certain site = %+v (set %+v), want a query", g, g.vals)
	}
}

func TestBuildCallersCSharpExtensionAndGeneric(t *testing.T) {
	api := FileText{Member: "billing-api", Path: "Ext.cs", Language: "csharp",
		Lines:   strings.Split("static class Ext {\n  static Task<T> GetJson<T>(this HttpClient http, string route, int ct) {\n    return http.GetAsync(route);\n  }\n}", "\n"),
		Symbols: []SymbolSpan{{ID: 1, Name: "GetJson", Signature: "static Task<T> GetJson<T>(this HttpClient http, string route, int ct)", Start: 2, End: 4}}}
	use := FileText{Member: "billing-api", Path: "Use.cs", Language: "csharp",
		Lines:   strings.Split("class U {\n  void Go() {\n    http.GetJson<Item>(\"/items\", 5);\n  }\n}", "\n"),
		Symbols: []SymbolSpan{{ID: 2, Name: "Go", Signature: "void Go()", Start: 2, End: 4}}}
	sites := map[symKey][]CallSite{{"billing-api", 1}: {{Member: "billing-api", Caller: use.Symbols[0], File: "Use.cs", Line: 3}}}
	got := BuildCallers(wrapperCorpus([]FileText{api, use}, sites), ExtractCalls(api))
	if len(got) != 1 || got[0].URLExpr != `"/items"` || got[0].Wrapper == nil || got[0].Wrapper.Param != "route" {
		t.Fatalf("csharp ext = %+v", got)
	}
}

func TestBuildCallersUnbindableSiteKept(t *testing.T) {
	client := FileText{Member: "storefront", Path: "client.py", Language: "python",
		Lines:   strings.Split("def fetch(path):\n    return session.get(path)", "\n"),
		Symbols: []SymbolSpan{{ID: 1, Name: "fetch", Signature: "def fetch(path)", Start: 1, End: 2}}}
	use := FileText{Member: "storefront", Path: "use.py", Language: "python",
		Lines:   strings.Split("def run(args):\n    return fetch()\n\ndef other():\n    return 1", "\n"),
		Symbols: []SymbolSpan{{ID: 2, Name: "run", Signature: "def run(args)", Start: 1, End: 2}, {ID: 3, Name: "other", Signature: "def other()", Start: 4, End: 5}}}
	sites := map[symKey][]CallSite{{"storefront", 1}: {
		{Member: "storefront", Caller: use.Symbols[0], File: "use.py", Line: 2},
		{Member: "storefront", Caller: use.Symbols[1], File: "use.py", Line: 5}, // no call in the span
	}}
	got := BuildCallers(wrapperCorpus([]FileText{client, use}, sites), ExtractCalls(client))
	if len(got) != 2 {
		t.Fatalf("callers = %+v", got)
	}
	for _, g := range got {
		if g.Wrapper == nil || g.Wrapper.File != "client.py" || g.URLExpr != "path" || g.File != "use.py" {
			t.Errorf("caller = %+v", g)
		}
		if g.vq != nil || g.vals == nil || g.vals.Closed || g.vals.Reason != ReasonNoCallSite {
			t.Errorf("%s: vq %+v vals %+v, want open no_call_site and no query", g.ID(), g.vq, g.vals)
		}
	}
	if got[0].Line != 2 || got[1].Line != 5 {
		t.Errorf("lines = %d, %d", got[0].Line, got[1].Line)
	}
}
