package indexer

import (
	"reflect"
	"testing"

	"github.com/hman-pro/projectlens/internal/httpeval"
	"github.com/hman-pro/projectlens/internal/syntax"
	"github.com/hman-pro/projectlens/internal/syntax/python"
	"github.com/hman-pro/projectlens/internal/syntax/resolve"
)

// TestValueSourceConversion pins the field-for-field conversion between
// httpeval's hand-off types and resolve's (spec 011 research R1). The field
// counts fail the test when either side gains a field the adapter does not
// copy.
func TestValueSourceConversion(t *testing.T) {
	for _, tc := range []struct {
		typ  reflect.Type
		want int
	}{
		{reflect.TypeOf(httpeval.ValueQuery{}), 3}, {reflect.TypeOf(resolve.ValueQuery{}), 3},
		{reflect.TypeOf(httpeval.ArgRef{}), 2}, {reflect.TypeOf(resolve.ArgRef{}), 2},
		{reflect.TypeOf(httpeval.Pos{}), 2}, {reflect.TypeOf(syntax.Pos{}), 2},
		{reflect.TypeOf(httpeval.ValueSet{}), 6}, {reflect.TypeOf(resolve.ValueSet{}), 6},
		{reflect.TypeOf(httpeval.Value{}), 1}, {reflect.TypeOf(resolve.Value{}), 1},
		{reflect.TypeOf(httpeval.Part{}), 3}, {reflect.TypeOf(resolve.Part{}), 3},
	} {
		if n := tc.typ.NumField(); n != tc.want {
			t.Errorf("%s has %d fields, the adapter converts %d", tc.typ, n, tc.want)
		}
	}

	q := httpeval.ValueQuery{File: "app/a.py", Arg: httpeval.Pos{Line: 7, Col: 21},
		Bind: map[string]httpeval.ArgRef{"path": {File: "app/b.py", Pos: httpeval.Pos{Line: 3, Col: 9}}}}
	wantQ := resolve.ValueQuery{File: "app/a.py", Arg: syntax.Pos{Line: 7, Col: 21},
		Bind: map[string]resolve.ArgRef{"path": {File: "app/b.py", Pos: syntax.Pos{Line: 3, Col: 9}}}}
	if got := toResolveQuery(q); !reflect.DeepEqual(got, wantQ) {
		t.Errorf("toResolveQuery = %+v, want %+v", got, wantQ)
	}
	if got := toResolveQuery(httpeval.ValueQuery{File: "x.cs"}); got.Bind != nil {
		t.Errorf("a query without Bind converts to Bind %v, want nil", got.Bind)
	}

	set := resolve.ValueSet{Closed: true, Reason: "r", Form: "parameter", FormName: "path", OwnLocal: true,
		Values: []resolve.Value{{Parts: []resolve.Part{
			{Kind: resolve.PartLit, Text: "/api/"},
			{Kind: resolve.PartLeaf, Text: "settings.BASE", Call: true},
			{Kind: resolve.PartOpaque},
		}}}}
	wantSet := httpeval.ValueSet{Closed: true, Reason: "r", Form: "parameter", FormName: "path", OwnLocal: true,
		Values: []httpeval.Value{{Parts: []httpeval.Part{
			{Kind: httpeval.PartLit, Text: "/api/"},
			{Kind: httpeval.PartLeaf, Text: "settings.BASE", Call: true},
			{Kind: httpeval.PartOpaque},
		}}}}
	if got := fromResolveSet(set); !reflect.DeepEqual(got, wantSet) {
		t.Errorf("fromResolveSet = %+v, want %+v", got, wantSet)
	}
}

// TestPartKindEveryKind maps every resolve part kind, and an unknown one,
// to httpeval's: an unknown kind is opaque, never a literal.
func TestPartKindEveryKind(t *testing.T) {
	want := map[resolve.PartKind]httpeval.PartKind{
		resolve.PartLit:    httpeval.PartLit,
		resolve.PartLeaf:   httpeval.PartLeaf,
		resolve.PartOpaque: httpeval.PartOpaque,
	}
	for k := resolve.PartKind(0); k <= resolve.PartOpaque+1; k++ {
		w, ok := want[k]
		if !ok {
			w = httpeval.PartOpaque
		}
		if got := partKind(k); got != w {
			t.Errorf("partKind(%d) = %d, want %d", k, got, w)
		}
	}
}

// TestValueSourceAnswers: the adapter answers one set per query, in order,
// from a real resolution pass; a nil index answers every query open.
func TestValueSourceAnswers(t *testing.T) {
	py, err := python.New()
	if err != nil {
		t.Fatal(err)
	}
	defer py.Close()
	src := "import requests\n\n\ndef fetch(final):\n    path = \"/a\"\n    if final:\n        path = \"/b\"\n    return requests.get(path)\n"
	fr, err := py.Extract(syntax.FileContext{RelPath: "app/a.py", Module: "app.a"}, []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	var arg syntax.Pos
	for _, c := range fr.Calls {
		if c.Expr.Text == "get" && len(c.ArgPos) > 0 {
			arg = c.ArgPos[0]
		}
	}
	if arg.Line != 8 {
		t.Fatalf("no requests.get argument on line 8 (got %+v)", arg)
	}
	res := resolve.ResolveAll([]syntax.FileResult{fr}, 0, false)
	qs := []httpeval.ValueQuery{
		{File: "app/a.py", Arg: httpeval.Pos{Line: 99, Col: 0}},
		{File: "app/a.py", Arg: httpeval.Pos{Line: arg.Line, Col: arg.Col}},
	}
	got := valueSource{values: res.Values}.ValueSets(qs)
	if len(got) != 2 {
		t.Fatalf("%d answers for 2 queries", len(got))
	}
	if got[0].Closed || got[0].Reason != httpeval.ReasonAmbiguousCall {
		t.Errorf("query matching no argument = %+v, want open ambiguous_call", got[0])
	}
	var vals []string
	for _, v := range got[1].Values {
		vals = append(vals, v.Parts[0].Text)
	}
	if !got[1].Closed || !reflect.DeepEqual(vals, []string{"/a", "/b"}) {
		t.Errorf("local with two literals = %+v, want closed /a, /b", got[1])
	}

	open := valueSource{}.ValueSets(qs)
	if len(open) != 2 || open[0].Closed || open[1].Closed {
		t.Errorf("nil index answers = %+v, want two open sets", open)
	}
}
