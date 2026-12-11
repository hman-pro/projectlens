package httpeval

import (
	"reflect"
	"strings"
	"testing"
)

func TestPreparePatternAndBase(t *testing.T) {
	cfg := []ConfigValue{{Member: "m", Key: "services.orders.base_url", Value: "http://Orders-Svc:8080/api"}}
	cases := []struct {
		name                          string
		c                             Caller
		state, pattern                string
		baseKey, baseHost, resolvedTo string
	}{
		{"literal absolute resolved", Caller{URLExpr: `"http://a.example.com/items/" + id`}, StateResolved, "", "", "a.example.com", "http://a.example.com/items/{}"},
		{"relative resolved", Caller{URLExpr: `"/orders"`}, StateResolved, "", "", "", "/orders"},
		{"fstring drops host and query", Caller{Language: "python", URLExpr: `f"http://a/{kind}?x={y}#z"`}, StateUnresolved, "/*", "", "a", ""},
		{"opaque base and literal", Caller{URLExpr: `self.base + "/xcoms/" + x`}, StatePartial, "*/xcoms/*", "", "", ""},
		{"relative joined path is partial", Caller{URLExpr: `"pools/" + id`}, StatePartial, "*/pools/*", "", "", "pools/{}"},
		{"absolute with host stays resolved", Caller{URLExpr: `"http://h/x"`}, StateResolved, "", "", "h", "http://h/x"},
		{"fully opaque", Caller{URLExpr: `url`}, StateUnresolved, "*", "", "", ""},
		{"adjacent opaque parts collapse", Caller{URLExpr: `a + b + "/z"`}, StatePartial, "*/z", "", "", ""},
		{"config base resolved", Caller{URLExpr: `ORDERS_BASE_URL + "/items/" + id`}, StateResolved, "", "services.orders.base_url", "orders-svc", "http://Orders-Svc:8080/api/items/{}"},
		{"config base with opaque tail", Caller{URLExpr: `ORDERS_BASE_URL + tail`}, StateUnresolved, "/api*", "services.orders.base_url", "orders-svc", ""},
	}
	for _, tc := range cases {
		r := prepare(tc.c, cfg, nil)
		if r.State != tc.state && !(tc.state == StateUnresolved && r.State == StatePartial && len(r.Segments) > 0) {
			t.Errorf("%s: State = %q, want %q (%+v)", tc.name, r.State, tc.state, r)
		}
		if r.Pattern != tc.pattern {
			t.Errorf("%s: Pattern = %q, want %q", tc.name, r.Pattern, tc.pattern)
		}
		if r.BaseKey != tc.baseKey || r.BaseHost != tc.baseHost {
			t.Errorf("%s: BaseKey/BaseHost = %q/%q, want %q/%q", tc.name, r.BaseKey, r.BaseHost, tc.baseKey, tc.baseHost)
		}
		if tc.resolvedTo != "" && r.Full != tc.resolvedTo {
			t.Errorf("%s: Full = %q, want %q", tc.name, r.Full, tc.resolvedTo)
		}
	}
}

// TestPrepareState: resolved when Full is set, partial when only literal
// segments are known, unresolved otherwise.
func TestPrepareState(t *testing.T) {
	cases := []struct {
		expr, state string
	}{
		{`"/orders/" + id`, StateResolved},
		{`prefix + "/orders/" + id`, StatePartial},
		{`url`, StateUnresolved},
	}
	for _, tc := range cases {
		if r := prepare(Caller{URLExpr: tc.expr}, nil, nil); r.State != tc.state {
			t.Errorf("%s: State = %q, want %q", tc.expr, r.State, tc.state)
		}
	}
}

func lit(s string) Part      { return Part{Kind: PartLit, Text: s} }
func vleaf(s string) Part    { return Part{Kind: PartLeaf, Text: s} }
func opaque() Part           { return Part{Kind: PartOpaque} }
func callLeaf(s string) Part { return Part{Kind: PartLeaf, Text: s, Call: true} }
func val(ps ...Part) Value   { return Value{Parts: ps} }

func closedSet(own bool, form string, vs ...Value) *ValueSet {
	return &ValueSet{Closed: true, Values: vs, OwnLocal: own, Form: form, FormName: form + "_name"}
}

func pyCaller(vs *ValueSet) Caller {
	return Caller{Language: "python", Method: "GET", URLExpr: "url", vals: vs}
}

func TestPrepareValueSets(t *testing.T) {
	cfg := []ConfigValue{{Member: "m", Key: "services.orders.base_url", Value: "http://orders-svc:8080/api"}}

	t.Run("two literals are several with two patterns", func(t *testing.T) {
		r := prepare(pyCaller(closedSet(true, "local", val(lit("/b/x")), val(lit("/a/y")))), cfg, nil)
		if r.State != StateSeveral || !r.Closed || !r.ValueSets || !r.OwnLocal {
			t.Fatalf("res = %+v", r)
		}
		if !reflect.DeepEqual(r.Patterns, []string{"/a/y", "/b/x"}) || len(r.Values) != 2 {
			t.Errorf("patterns = %v values = %+v", r.Patterns, r.Values)
		}
		if r.Values[0].Full != "/b/x" || r.Values[0].Pattern != "/b/x" {
			t.Errorf("value 0 = %+v", r.Values[0])
		}
		if r.Source != SourceLocal || r.SourceName != "local_name" {
			t.Errorf("source = %q %q", r.Source, r.SourceName)
		}
	})
	t.Run("one own-local literal resolves", func(t *testing.T) {
		r := prepare(pyCaller(closedSet(true, "local", val(lit("http://h/items/"), opaque()))), cfg, nil)
		if r.State != StateSeveral {
			t.Errorf("computed part: State = %q, want several", r.State)
		}
		r = prepare(pyCaller(closedSet(true, "local", val(lit("http://H/items")))), cfg, nil)
		if r.State != StateResolved || r.Full != "http://H/items" || r.Host != "h" || r.Pattern != "" || r.Source != "" {
			t.Errorf("res = %+v", r)
		}
		if !r.Closed || !reflect.DeepEqual(r.Patterns, []string{"/items"}) {
			t.Errorf("closed/patterns = %v %v", r.Closed, r.Patterns)
		}
	})
	t.Run("one field value is several", func(t *testing.T) {
		r := prepare(pyCaller(closedSet(false, "field", val(lit("/orders")))), cfg, nil)
		if r.State != StateSeveral || len(r.Values) != 1 || r.Source != SourceField || r.OwnLocal {
			t.Errorf("res = %+v", r)
		}
	})
	t.Run("leaf through config base", func(t *testing.T) {
		r := prepare(pyCaller(closedSet(true, "local", val(vleaf("ORDERS_BASE_URL"), lit("/items")))), cfg, nil)
		if r.State != StateResolved || r.Full != "http://orders-svc:8080/api/items" || r.BaseKey != "services.orders.base_url" || r.BaseHost != "orders-svc" {
			t.Errorf("res = %+v", r)
		}
	})
	t.Run("leaf through path constant", func(t *testing.T) {
		c := pyCaller(closedSet(true, "local", val(vleaf("ITEMS_PATH"), lit("/list"))))
		c.consts = newPathConsts()
		c.consts.add("ITEMS_PATH", "/items")
		r := prepare(c, cfg, nil)
		if r.State != StateResolved || r.Full != "/items/list" {
			t.Errorf("res = %+v", r)
		}
	})
	t.Run("computed part is a star", func(t *testing.T) {
		r := prepare(pyCaller(closedSet(true, "local", val(lit("/users/"), vleaf("uid"), lit("/posts")))), cfg, nil)
		if r.State != StateSeveral || !reflect.DeepEqual(r.Patterns, []string{"/users/*/posts"}) {
			t.Errorf("res = %+v", r)
		}
	})
	t.Run("all opaque value opens the set", func(t *testing.T) {
		r := prepare(pyCaller(closedSet(true, "local", val(lit("/a")), val(opaque()))), cfg, nil)
		if r.Closed || r.OpenReason != ReasonUnknownBinding || len(r.Values) != 0 || len(r.Patterns) != 0 || !r.ValueSets {
			t.Errorf("res = %+v", r)
		}
		if r.State != StateUnresolved || r.Pattern != "*" {
			t.Errorf("text state lost: %+v", r)
		}
	})
	t.Run("unresolved leaf opens the set", func(t *testing.T) {
		r := prepare(pyCaller(closedSet(true, "local", val(vleaf("some_name")))), cfg, nil)
		if r.Closed || r.OpenReason != ReasonUnknownBinding {
			t.Errorf("res = %+v", r)
		}
	})
	t.Run("unresolved call leaf is a library call", func(t *testing.T) {
		r := prepare(pyCaller(closedSet(true, "local", val(callLeaf("get_url()")))), cfg, nil)
		if r.Closed || r.OpenReason != ReasonLibraryCall {
			t.Errorf("res = %+v", r)
		}
	})
	t.Run("open set keeps text state", func(t *testing.T) {
		c := Caller{Language: "python", URLExpr: `base + "/xcoms/" + x`, vals: &ValueSet{Reason: ReasonNoCallSite}}
		r := prepare(c, cfg, nil)
		if r.Closed || r.OpenReason != ReasonNoCallSite || r.State != StatePartial || r.Pattern != "*/xcoms/*" || !r.ValueSets {
			t.Errorf("res = %+v", r)
		}
	})
	t.Run("go caller", func(t *testing.T) {
		r := prepare(Caller{Language: "go", URLExpr: `"/x"`, vals: &ValueSet{Reason: ReasonGo}}, cfg, nil)
		if r.OpenReason != ReasonGo || !r.ValueSets || r.State != StateResolved {
			t.Errorf("res = %+v", r)
		}
	})
	t.Run("no value set", func(t *testing.T) {
		r := prepare(Caller{Language: "python", URLExpr: `"/x"`}, cfg, nil)
		if r.ValueSets || r.OpenReason != "" || r.Closed {
			t.Errorf("res = %+v", r)
		}
	})
	t.Run("token-like literal is masked", func(t *testing.T) {
		tok := strings.Repeat("a1B2", 10)
		red := NewRedactor()
		r := prepare(pyCaller(closedSet(true, "local", val(lit("/hooks/"+tok), lit("/x")), val(lit("/ok")))), cfg, red)
		for _, p := range append(append([]string{}, r.Patterns...), r.Values[0].Pattern) {
			if strings.Contains(p, tok) {
				t.Errorf("token leaked: %q", p)
			}
		}
		if !reflect.DeepEqual(r.Patterns, []string{"/hooks/*/x", "/ok"}) {
			t.Errorf("patterns = %v", r.Patterns)
		}
		if r.Values[0].Full != "/hooks/"+tok+"/x" {
			t.Errorf("Full must stay raw for matching: %q", r.Values[0].Full)
		}
		if n := red.Counts().ExcerptRedactions; n != 1 {
			t.Errorf("redactions = %d, want 1", n)
		}
	})
	t.Run("token with trailing star is masked", func(t *testing.T) {
		tok := strings.Repeat("a1B2", 10)
		r := prepare(pyCaller(closedSet(true, "local", val(lit("/hooks/"+tok), vleaf("x")))), cfg, NewRedactor())
		if !reflect.DeepEqual(r.Patterns, []string{"/hooks/*"}) {
			t.Errorf("patterns = %v", r.Patterns)
		}
	})
	t.Run("resolved value keeps raw full, segments and tail", func(t *testing.T) {
		tok := strings.Repeat("a1B2", 10)
		r := prepare(pyCaller(closedSet(true, "local", val(lit("/hooks/"+tok+"/run")))), cfg, NewRedactor())
		if r.State != StateResolved || r.Full != "/hooks/"+tok+"/run" || len(r.Segments) == 0 || r.Tail != "" && r.Tail != r.Values[0].Tail {
			t.Errorf("res = %+v", r)
		}
		if !reflect.DeepEqual(r.Segments, r.Values[0].Segments) || r.Patterns[0] != "/hooks/*/run" {
			t.Errorf("segments/patterns = %v %v", r.Segments, r.Patterns)
		}
	})
	t.Run("no literal path segment opens the set", func(t *testing.T) {
		for _, v := range []Value{
			val(opaque(), lit("?page=1")),
			val(lit("http://"), opaque(), lit(":"), opaque()),
			val(opaque(), lit("/"), opaque()),
		} {
			r := prepare(pyCaller(closedSet(true, "local", v)), cfg, nil)
			if r.Closed || r.OpenReason != ReasonUnknownBinding {
				t.Errorf("%+v: res = %+v", v, r)
			}
		}
	})
	t.Run("root path is known", func(t *testing.T) {
		r := prepare(pyCaller(closedSet(true, "local", val(lit("/")))), cfg, nil)
		if !r.Closed {
			t.Errorf("res = %+v", r)
		}
	})
	t.Run("deduplicated patterns", func(t *testing.T) {
		r := prepare(pyCaller(closedSet(true, "local", val(lit("/a"), vleaf("x")), val(lit("/a"), vleaf("y")))), cfg, nil)
		if !reflect.DeepEqual(r.Patterns, []string{"/a*"}) || len(r.Values) != 2 {
			t.Errorf("res = %+v", r)
		}
	})
	t.Run("more than 16 values opens the set", func(t *testing.T) {
		var vs []Value
		for i := 0; i < 17; i++ {
			vs = append(vs, val(lit("/p"+strings.Repeat("x", i))))
		}
		r := prepare(pyCaller(closedSet(true, "local", vs...)), cfg, nil)
		if r.Closed || r.OpenReason != ReasonTooManyValues {
			t.Errorf("res = %+v", r)
		}
	})
}

func TestAttachValueSetsShortAnswer(t *testing.T) {
	f := fileOf("python", "a.py", "requests.get(u)\nrequests.get(v)")
	callers := BuildCallers(wrapperCorpus([]FileText{f}, nil), ExtractCalls(f))
	attachValueSets(callers, shortSource{})
	for _, c := range callers {
		if c.vals == nil {
			t.Fatalf("%s has no set", c.ID())
		}
	}
	if !callers[0].vals.Closed {
		t.Errorf("first = %+v", callers[0].vals)
	}
	if v := callers[1].vals; v.Closed || v.Reason != ReasonUnknownBinding {
		t.Errorf("second = %+v", v)
	}
}

type shortSource struct{}

func (shortSource) ValueSets(qs []ValueQuery) []ValueSet {
	return []ValueSet{{Closed: true, Values: []Value{{Parts: []Part{lit("/x")}}}}}
}

func TestCallAtNamedArgLanguage(t *testing.T) {
	tests := []struct {
		name, lang, src string
		want            Pos
	}{
		{"python lambda not skipped", "python", `requests.get(lambda: x)`, Pos{1, 13}},
		{"csharp global alias not skipped", "csharp", `http.GetAsync(global::X.Url);`, Pos{1, 14}},
		{"csharp named still skipped", "csharp", `http.GetAsync(requestUri: route);`, Pos{1, 26}},
	}
	for _, tc := range tests {
		got := ExtractCalls(fileOf(tc.lang, "f", tc.src))
		if len(got) != 1 || got[0].urlPos != tc.want {
			t.Errorf("%s: calls = %+v, want pos %v", tc.name, got, tc.want)
		}
	}
}

func TestAttachValueSetsNilSourceClearsPreset(t *testing.T) {
	callers := []Caller{{Language: "python", vals: &ValueSet{Reason: ReasonNoCallSite}}, {Language: "go"}}
	attachValueSets(callers, nil)
	for _, c := range callers {
		if c.vals != nil {
			t.Errorf("vals = %+v", c.vals)
		}
	}
	if r := prepare(callers[0], nil, nil); r.ValueSets || r.OpenReason != "" {
		t.Errorf("res = %+v", r)
	}
}
