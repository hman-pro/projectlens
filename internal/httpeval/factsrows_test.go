package httpeval

import (
	"reflect"
	"testing"

	"github.com/hman-pro/projectlens/internal/storage"
)

func sampleMemberFacts() MemberFacts {
	return MemberFacts{
		Endpoints: []FactEndpoint{
			{Key: "/users/{}|UserHandler.get", Methods: []string{"GET", "POST"}, Language: "csharp",
				Template: "/Users/{id}", Norm: "/users/{}", Handler: "UserHandler.get",
				ShownTemplate: "/Users/{id}", ShownHandler: "UserHandler.get", HandlerScip: "scip h", File: "a.cs", Line: 3},
			{Key: "/any|h", Language: "go", Template: "/any", Norm: "/any", Handler: "h",
				ShownTemplate: "/any", ShownHandler: "h", File: "b.go", Line: 9},
		},
		Calls: []Caller{{
			Ref: Ref{File: "c.go", Line: 4}, Language: "go", Method: "GET", URLExpr: "/users/1",
			Symbol: "Fetch", SymbolScip: "scip f", Snippet: "x", SnippetStart: 3,
			Res:     &Resolution{Full: "/users/1", Segments: []string{"users"}, State: StateResolved},
			Wrapper: &WrapperSite{Ref: Ref{File: "w.go", Line: 8}, Symbol: "Wrap", URLExpr: "u", SymbolScip: "scip w"},
		}, {
			Ref: Ref{File: "d.go", Line: 1}, Language: "go", Method: "POST", URLExpr: "/x", Symbol: "<top-level>",
		}},
		Config:  []ConfigValue{{File: "cfg.yaml", Line: 2, Key: "base", Value: "http://h"}},
		Metrics: FactsMetrics{Calls: 2, Endpoints: 2, Redaction: RedactionCounts{URLsStripped: 1}},
	}
}

func TestFactsRowsRoundTrip(t *testing.T) {
	f := sampleMemberFacts()
	rows, err := FactsToRows(f, "abc123")
	if err != nil {
		t.Fatal(err)
	}
	if rows.Meta.CommitSHA != "abc123" || rows.Meta.ExtractorVersion != FactsVersion() || rows.Meta.ExtractedAt.IsZero() {
		t.Fatalf("meta %+v", rows.Meta)
	}
	if len(rows.Endpoints) != 2 || rows.Endpoints[0].Identity != f.Endpoints[0].Key || rows.Endpoints[0].FilePath != "a.cs" {
		t.Fatalf("endpoint rows %+v", rows.Endpoints)
	}
	if rows.Calls[0].SymbolName != "Fetch" || rows.Calls[0].SymbolScip != "scip f" || rows.Calls[0].FilePath != "c.go" || rows.Calls[0].Line != 4 {
		t.Fatalf("call row %+v", rows.Calls[0])
	}
	got, err := FactsFromRows("svc", rows)
	if err != nil {
		t.Fatal(err)
	}
	// Member is set on every ref and config value.
	want := sampleMemberFacts()
	for i := range want.Calls {
		want.Calls[i].Member = "svc"
		if want.Calls[i].Wrapper != nil {
			want.Calls[i].Wrapper.Member = "svc"
		}
	}
	want.Calls[1].Res = &Resolution{State: StateUnresolved, Source: SourceUnknown} // no stored resolution (version 1)
	want.Config[0].Member = "svc"
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("round trip:\n got %+v\nwant %+v", got, want)
	}
}

func TestFactsFromRowsBadCallerJSON(t *testing.T) {
	rows, _ := FactsToRows(sampleMemberFacts(), "c")
	rows.Calls[0].Caller = []byte(`{bad`)
	if _, err := FactsFromRows("m", rows); err == nil {
		t.Fatal("bad caller JSON accepted")
	}
}

func TestExpandEndpoints(t *testing.T) {
	f := sampleMemberFacts()
	eps := ExpandEndpoints("svc", f.Endpoints)
	if len(eps) != 3 {
		t.Fatalf("got %d endpoints: %+v", len(eps), eps)
	}
	if eps[0].Method != "GET" || eps[1].Method != "POST" || eps[2].Method != "" {
		t.Fatalf("methods %q %q %q", eps[0].Method, eps[1].Method, eps[2].Method)
	}
	if eps[0].Ref != (Ref{Member: "svc", File: "a.cs", Line: 3}) {
		t.Fatalf("ref %+v", eps[0].Ref)
	}
	for i, e := range eps {
		fe := f.Endpoints[0]
		if i == 2 {
			fe = f.Endpoints[1]
		}
		if got := EndpointIdentity("svc", EndpointKey(e)); got != EndpointIdentity("svc", fe.Key) {
			t.Errorf("endpoint %d identity %q, want %q", i, got, EndpointIdentity("svc", fe.Key))
		}
		if e.Template != fe.Template || e.Handler != fe.Handler || e.ShownTemplate != fe.ShownTemplate || e.Language != fe.Language {
			t.Errorf("endpoint %d fields %+v", i, e)
		}
	}
}

// TestFactsFromRowsVersion1Fallback: version-1 callers get the derived state
// and source "unknown" when not resolved; one without a stored resolution is
// unresolved (research R9).
func TestFactsFromRowsVersion1Fallback(t *testing.T) {
	rows := storage.HTTPFacts{Calls: []storage.HTTPCallRow{
		{Caller: []byte(`{"File":"a.py","Line":1}`)},
		{Caller: []byte(`{"File":"a.py","Line":2,"res":{"segments":["x"]}}`)},
		{Caller: []byte(`{"File":"a.py","Line":3,"res":{"full":"/x/1","segments":["x"]}}`)},
		{Caller: []byte(`{"File":"a.py","Line":4,"res":{"full":"pools/{}","segments":["pools"]}}`)},
	}}
	f, err := FactsFromRows("m", rows)
	if err != nil {
		t.Fatal(err)
	}
	want := []Resolution{
		{State: StateUnresolved, Source: SourceUnknown},
		{Segments: []string{"x"}, State: StatePartial, Source: SourceUnknown},
		{Full: "/x/1", Segments: []string{"x"}, State: StateResolved},
		{Full: "pools/{}", Segments: []string{"pools"}, State: StatePartial, Pattern: "*/pools/*", Source: SourceUnknown},
	}
	for i, c := range f.Calls {
		if c.Res == nil || !reflect.DeepEqual(*c.Res, want[i]) {
			t.Errorf("call %d: Res = %+v, want %+v", i, c.Res, want[i])
		}
	}
}
