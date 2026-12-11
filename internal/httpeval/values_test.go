package httpeval

import (
	"reflect"
	"strings"
	"testing"
)

func fileOf(lang, path string, src string) FileText {
	return FileText{Member: "m", Path: path, Language: lang, Lines: strings.Split(src, "\n")}
}

func TestURLArgPositions(t *testing.T) {
	tests := []struct {
		name, lang, src string
		want            []Pos
	}{
		{"python positional", "python", `x = requests.get(url)`, []Pos{{1, 17}}},
		{"python url keyword", "python", `requests.get(url = u)`, []Pos{{1, 19}}},
		{"python spans lines", "python", "requests.post(\n    base\n    + path,\n    json=1)", []Pos{{2, 4}}},
		{"python two on a line", "python", `a = requests.get(u1); b = requests.get(u2)`, []Pos{{1, 17}, {1, 39}}},
		{"python tab", "python", "def f():\n\treturn requests.get(u)", []Pos{{2, 21}}},
		{"python request method", "python", `requests.request("GET", u)`, []Pos{{1, 24}}},
		{"csharp positional", "csharp", `var r = http.GetAsync(route);`, []Pos{{1, 22}}},
		{"csharp named", "csharp", `http.GetAsync(requestUri: route);`, []Pos{{1, 26}}},
		{"csharp request message", "csharp", `var m = new HttpRequestMessage(HttpMethod.Get, url);`, []Pos{{1, 47}}},
		{"commented line before", "python", "# note: é\nrequests.get(u)", []Pos{{2, 13}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var got []Pos
			for _, c := range ExtractCalls(fileOf(tc.lang, "f", tc.src)) {
				got = append(got, c.urlPos)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("positions = %v, want %v", got, tc.want)
			}
		})
	}
}

type fakeSource struct {
	qs   []ValueQuery
	sets []ValueSet
}

func (f *fakeSource) ValueSets(qs []ValueQuery) []ValueSet {
	f.qs = append(f.qs, qs...)
	out := make([]ValueSet, len(qs))
	for i := range qs {
		out[i] = ValueSet{Closed: true, Values: []Value{{Parts: []Part{{Kind: PartLit, Text: "v"}}}}}
	}
	return out
}

func TestAttachValueSets(t *testing.T) {
	client := FileText{Member: "m", Path: "client.py", Language: "python",
		Lines:   strings.Split("class Api:\n    def fetch(self, path, q=None):\n        return self.client.get(path)\n\ndef ping():\n    return requests.get(\"/ping\")", "\n"),
		Symbols: []SymbolSpan{{ID: 10, Name: "fetch", Signature: "def fetch(self, path, q=None)", Start: 2, End: 3}, {ID: 11, Name: "ping", Signature: "def ping()", Start: 5, End: 6}}}
	svc := FileText{Member: "m", Path: "svc.py", Language: "python",
		Lines:   strings.Split("def a(api):\n    return api.fetch(\"/x\")\n\ndef b(api):\n    return api.fetch(q=1,\n        path=\"/y\")\n\ndef c(api):\n    x = 1", "\n"),
		Symbols: []SymbolSpan{{ID: 20, Name: "a", Start: 1, End: 2}, {ID: 21, Name: "b", Start: 4, End: 6}, {ID: 22, Name: "c", Start: 8, End: 9}}}
	goF := FileText{Member: "m", Path: "g.go", Language: "go", Lines: []string{"package g", "func F() { http.Get(u) }"},
		Symbols: []SymbolSpan{{ID: 30, Name: "F", Signature: "func F()", Start: 2, End: 2}}}
	site := func(i int, line int) CallSite {
		return CallSite{Member: "m", Caller: svc.Symbols[i], File: "svc.py", Line: line}
	}
	c := wrapperCorpus([]FileText{client, svc, goF}, map[symKey][]CallSite{{"m", 10}: {site(0, 2), site(1, 5), site(2, 9)}})
	var raw []RawCall
	for _, f := range c.Files {
		raw = append(raw, ExtractCalls(f)...)
	}
	callers := BuildCallers(c, raw)
	src := &fakeSource{}
	attachValueSets(callers, src)

	byID := map[string]Caller{}
	for _, cl := range callers {
		byID[cl.ID()] = cl
	}
	wantQ := map[string]ValueQuery{
		"m:svc.py:2":    {File: "client.py", Arg: Pos{3, 31}, Bind: map[string]ArgRef{"path": {"svc.py", Pos{2, 21}}}},
		"m:svc.py:5":    {File: "client.py", Arg: Pos{3, 31}, Bind: map[string]ArgRef{"path": {"svc.py", Pos{6, 13}}}},
		"m:client.py:6": {File: "client.py", Arg: Pos{6, 24}},
	}
	if len(src.qs) != len(wantQ) {
		t.Fatalf("queries = %+v", src.qs)
	}
	for id, w := range wantQ {
		cl, ok := byID[id]
		if !ok || cl.vq == nil || !reflect.DeepEqual(*cl.vq, w) {
			t.Errorf("%s query = %+v, want %+v", id, cl.vq, w)
		}
		if cl.vals == nil || !cl.vals.Closed {
			t.Errorf("%s vals = %+v, want the source's answer", id, cl.vals)
		}
	}
	if cl := byID["m:svc.py:9"]; cl.vq != nil || cl.vals == nil || cl.vals.Reason != ReasonNoCallSite || cl.vals.Closed {
		t.Errorf("unbindable = %+v", cl)
	}
	if cl := byID["m:g.go:2"]; cl.vq == nil || cl.vals == nil || cl.vals.Reason != ReasonGo {
		t.Errorf("go = vq %+v vals %+v", cl.vq, cl.vals)
	}
	for _, q := range src.qs {
		if q.File == "g.go" {
			t.Errorf("go caller was queried: %+v", q)
		}
	}
}

func TestAttachValueSetsNilSource(t *testing.T) {
	f := fileOf("python", "a.py", `requests.get(u)`)
	callers := BuildCallers(wrapperCorpus([]FileText{f}, nil), ExtractCalls(f))
	attachValueSets(callers, nil)
	if callers[0].vals != nil {
		t.Errorf("vals = %+v, want none without a source", callers[0].vals)
	}
}
