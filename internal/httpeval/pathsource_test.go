package httpeval

import (
	"strings"
	"testing"
)

// callersOf extracts the callers of one member's files (with the given call
// sites for wrappers) and returns them by line.
func callersOf(files []FileText, sites map[symKey][]CallSite, cfg []ConfigValue) map[string]Caller {
	c := &Corpus{Files: files, Redactor: NewRedactor(), sites: sites, Config: cfg}
	_, _, _, callers := extractAll(c, nil)
	out := map[string]Caller{}
	for _, cl := range callers {
		out[cl.File+":"+itoa(cl.Line)] = cl
	}
	return out
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for ; n > 0; n /= 10 {
		b = append([]byte{byte('0' + n%10)}, b...)
	}
	return string(b)
}

func TestSourcePython(t *testing.T) {
	src := strings.Join([]string{
		"def by_param(path):", // 1
		"    return requests.get(path)",
		"def by_local(dag):", // 3
		"    p = \"/x/\" + dag",
		"    return requests.get(p)",
		"def late_local():", // 6
		"    requests.get(q)",
		"    q = \"/y\"",
		"class C:", // 9
		"    def by_field(self):",
		"        return requests.get(self.url)",
		"    def by_call(self):", // 12
		"        return requests.get(self._path(\"xcoms\", 1))",
		"    def fstr(self, item_id):",
		"        return requests.get(f\"{self.base}/items/{item_id}\")",
		"    def done(self):", // 16
		"        return requests.get(\"/orders\")",
		"requests.get(ROOT)", // 18
	}, "\n")
	f := ft("python", "c.py", src,
		SymbolSpan{ID: 1, Name: "by_param", Signature: "def by_param(path)", Start: 1, End: 2},
		SymbolSpan{ID: 2, Name: "by_local", Signature: "def by_local(dag)", Start: 3, End: 5},
		SymbolSpan{ID: 3, Name: "late_local", Signature: "def late_local()", Start: 6, End: 8},
		SymbolSpan{ID: 4, Name: "C", Signature: "class C:", Start: 9, End: 17},
		SymbolSpan{ID: 5, Name: "by_field", Signature: "def by_field(self)", Start: 10, End: 11},
		SymbolSpan{ID: 6, Name: "by_call", Signature: "def by_call(self)", Start: 12, End: 13},
		SymbolSpan{ID: 7, Name: "fstr", Signature: "def fstr(self, item_id)", Start: 14, End: 15},
		SymbolSpan{ID: 8, Name: "done", Signature: "def done(self)", Start: 16, End: 17},
	)
	got := callersOf([]FileText{f}, nil, nil)
	cases := []struct {
		line          string
		state, source string
		name          string
	}{
		{"c.py:2", StateUnresolved, SourceParameter, "path"},
		{"c.py:5", "", SourceLocal, "p"},
		{"c.py:7", StateUnresolved, SourceUnknown, ""}, // assigned after the call
		{"c.py:11", StateUnresolved, SourceField, "url"},
		{"c.py:13", "", SourceCallResult, "_path"},
		{"c.py:15", "", SourceField, "base"},
		{"c.py:17", StateResolved, "", ""},
		{"c.py:18", StateUnresolved, SourceUnknown, ""},
	}
	for _, tc := range cases {
		c, ok := got[tc.line]
		if !ok || c.Res == nil {
			t.Errorf("%s: no caller", tc.line)
			continue
		}
		r := c.Res
		if tc.state != "" && r.State != tc.state {
			t.Errorf("%s: State = %q, want %q", tc.line, r.State, tc.state)
		}
		if r.Source != tc.source || r.SourceName != tc.name {
			t.Errorf("%s: Source = %q/%q, want %q/%q", tc.line, r.Source, r.SourceName, tc.source, tc.name)
		}
		if (r.State == StateResolved) != (r.Pattern == "" && r.Source == "") {
			t.Errorf("%s: resolved calls carry no pattern or source: %+v", tc.line, r)
		}
	}
	if r := got["c.py:15"].Res; r.State != StatePartial || r.Pattern != "*/items/*" {
		t.Errorf("fstr: %+v", r)
	}
	if r := got["c.py:13"].Res; r.Pattern != "*" {
		t.Errorf("by_call pattern = %q", r.Pattern)
	}
}

func TestSourceCSharp(t *testing.T) {
	src := strings.Join([]string{
		"class C {", // 1
		" void P(string path) {",
		"  client.GetAsync(path);",
		" }",
		" void F() {", // 5
		"  client.GetAsync(this._url);",
		" }",
		" void U() {", // 8
		"  client.GetAsync(_baseUrl + \"/x/\" + id);",
		" }",
		" void L() {", // 11
		"  var u = Build();",
		"  client.GetAsync(u);",
		" }",
		" void K() {", // 15
		"  client.GetAsync(BuildPath(\"a\"));",
		" }",
		" void M(int _n) {", // 18
		"  client.GetAsync(_n.ToString());",
		" }",
		"}",
	}, "\n")
	f := ft("csharp", "c.cs", src,
		SymbolSpan{ID: 1, Name: "C", Signature: "public class C", Start: 1, End: 20},
		SymbolSpan{ID: 2, Name: "P", Signature: "void P(string path)", Start: 2, End: 4},
		SymbolSpan{ID: 3, Name: "F", Signature: "void F()", Start: 5, End: 7},
		SymbolSpan{ID: 4, Name: "U", Signature: "void U()", Start: 8, End: 10},
		SymbolSpan{ID: 5, Name: "L", Signature: "void L()", Start: 11, End: 14},
		SymbolSpan{ID: 6, Name: "K", Signature: "void K()", Start: 15, End: 17},
		SymbolSpan{ID: 7, Name: "M", Signature: "void M(int _n)", Start: 18, End: 20},
	)
	got := callersOf([]FileText{f}, nil, nil)
	cases := []struct{ line, source, name string }{
		{"c.cs:3", SourceParameter, "path"},
		{"c.cs:6", SourceField, "_url"},
		{"c.cs:9", SourceField, "_baseUrl"},
		{"c.cs:13", SourceLocal, "u"},
		{"c.cs:16", SourceCallResult, "BuildPath"},
		{"c.cs:19", SourceCallResult, "ToString"}, // a call on a parameter: the callee is the last name
	}
	for _, tc := range cases {
		c, ok := got[tc.line]
		if !ok || c.Res == nil {
			t.Errorf("%s: no caller", tc.line)
			continue
		}
		if c.Res.Source != tc.source || c.Res.SourceName != tc.name {
			t.Errorf("%s: Source = %q/%q, want %q/%q", tc.line, c.Res.Source, c.Res.SourceName, tc.source, tc.name)
		}
	}
}

// TestSourceWrapperBoundArgument: a wrapper caller is classified at the
// argument bound at its call site, read in the calling function.
func TestSourceWrapperBoundArgument(t *testing.T) {
	client := FileText{Member: "m", Path: "client.py", Language: "python",
		Lines:   strings.Split("class Api:\n    def fetch(self, path):\n        return self.client.get(self.base + path)\n", "\n"),
		Symbols: []SymbolSpan{{ID: 10, Name: "fetch", Signature: "def fetch(self, path)", Start: 2, End: 3}}}
	svc := FileText{Member: "m", Path: "svc.py", Language: "python",
		Lines: strings.Split(strings.Join([]string{
			"def get_item(api, item_path):", // 1
			"    return api.fetch(item_path)",
			"def list_items(api):", // 3
			"    return api.fetch(\"/items\")",
		}, "\n"), "\n"),
		Symbols: []SymbolSpan{
			{ID: 20, Name: "get_item", Signature: "def get_item(api, item_path)", Start: 1, End: 2},
			{ID: 21, Name: "list_items", Signature: "def list_items(api)", Start: 3, End: 4},
		}}
	sites := map[symKey][]CallSite{{"m", 10}: {
		{Member: "m", Caller: svc.Symbols[0], File: "svc.py", Line: 2},
		{Member: "m", Caller: svc.Symbols[1], File: "svc.py", Line: 4},
	}}
	got := callersOf([]FileText{client, svc}, sites, nil)
	if r := got["svc.py:2"].Res; r == nil || r.Source != SourceParameter || r.SourceName != "item_path" {
		t.Errorf("get_item: %+v", r)
	}
	// The bound argument is a literal: the wrapper's own opaque self.base is
	// not the bound argument, so there is no source to name.
	if r := got["svc.py:4"].Res; r == nil || r.Source != SourceUnknown {
		t.Errorf("list_items: %+v", r)
	}
}
