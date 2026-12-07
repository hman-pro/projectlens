package httpeval

import "testing"

func TestRefID(t *testing.T) {
	r := Ref{Member: "billing-api", File: "Controllers/InvoicesController.cs", Line: 22}
	if got, want := r.ID(), "billing-api:Controllers/InvoicesController.cs:22"; got != want {
		t.Fatalf("ID() = %q, want %q", got, want)
	}
}

func TestEnclosingInnermost(t *testing.T) {
	f := FileText{Symbols: []SymbolSpan{
		{ID: 1, Name: "Outer", Start: 1, End: 20},
		{ID: 2, Name: "Inner", Start: 5, End: 10},
		{ID: 3, Name: "Later", Start: 12, End: 15},
	}}
	cases := []struct {
		line int
		want string
		ok   bool
	}{
		{1, "Outer", true}, {7, "Inner", true}, {10, "Inner", true},
		{11, "Outer", true}, {13, "Later", true}, {21, "", false}, {0, "", false},
	}
	for _, c := range cases {
		got, ok := f.Enclosing(c.line)
		if ok != c.ok || got.Name != c.want {
			t.Errorf("Enclosing(%d) = %q,%v want %q,%v", c.line, got.Name, ok, c.want, c.ok)
		}
	}
}
