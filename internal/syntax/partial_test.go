package syntax

import (
	"reflect"
	"testing"

	"github.com/hman-pro/projectlens/internal/parser"
)

const ledgerScip = "csharp . Acme.Billing . Ledger#"

func partSym(name, scip string, partial bool) parser.Symbol {
	return parser.Symbol{Name: name, Kind: "class", Language: "csharp", Scip: scip, Roles: 1, Partial: partial}
}

func TestCanonicalizePartials_FirstSortedPathKeepsRoleOne(t *testing.T) {
	// Input order is deliberately not path order. Paths compare byte-wise, so
	// "Ledger.Posting.cs" sorts before "Ledger.cs" ('P' < 'c').
	files := []FileResult{
		{Path: "services/billing/Ledger.Posting.cs", Language: "csharp", Symbols: []parser.Symbol{
			partSym("Ledger", ledgerScip, true),
			{Name: "Post", Kind: "method", Language: "csharp", Scip: ledgerScip + "Post(Invoice,decimal).", Roles: 1},
		}},
		{Path: "services/billing/Zed.cs", Language: "csharp", Symbols: []parser.Symbol{
			partSym("Ledger", ledgerScip, true),
		}},
		{Path: "services/billing/Ledger.cs", Language: "csharp", Symbols: []parser.Symbol{
			partSym("Ledger", ledgerScip, true),
			{Name: "Balance", Kind: "method", Language: "csharp", Scip: ledgerScip + "Balance().", Roles: 1},
		}},
	}

	parts := CanonicalizePartials(files)

	roles := map[string]int{}
	for _, f := range files {
		roles[f.Path] = f.Symbols[0].Roles
	}
	want := map[string]int{
		"services/billing/Ledger.cs":         0,
		"services/billing/Ledger.Posting.cs": 1,
		"services/billing/Zed.cs":            0,
	}
	if !reflect.DeepEqual(roles, want) {
		t.Errorf("type roles = %v, want %v", roles, want)
	}
	// Members are never demoted.
	if files[0].Symbols[1].Roles != 1 || files[2].Symbols[1].Roles != 1 {
		t.Errorf("member roles changed: Post=%d Balance=%d", files[0].Symbols[1].Roles, files[2].Symbols[1].Roles)
	}

	wantParts := map[string][]string{ledgerScip: {
		"services/billing/Ledger.Posting.cs",
		"services/billing/Ledger.cs",
		"services/billing/Zed.cs",
	}}
	if !reflect.DeepEqual(parts, wantParts) {
		t.Errorf("parts = %v, want %v", parts, wantParts)
	}
}

func TestCanonicalizePartials_IgnoresNonPartialAndKeepsGroupsApart(t *testing.T) {
	other := "csharp . Acme.Billing . Other#"
	plain := "csharp . Acme.Billing . Plain#"
	files := []FileResult{
		{Path: "b.cs", Language: "csharp", Symbols: []parser.Symbol{
			partSym("Other", other, true),
			partSym("Plain", plain, false),
		}},
		{Path: "a.cs", Language: "csharp", Symbols: []parser.Symbol{
			partSym("Other", other, true),
		}},
		{Path: "c.cs", Language: "csharp", Symbols: []parser.Symbol{
			partSym("Single", "csharp . _ . Single#", true),
		}},
	}

	parts := CanonicalizePartials(files)

	if got := files[1].Symbols[0].Roles; got != 1 {
		t.Errorf("a.cs Other roles = %d, want 1", got)
	}
	if got := files[0].Symbols[0].Roles; got != 0 {
		t.Errorf("b.cs Other roles = %d, want 0", got)
	}
	if got := files[0].Symbols[1].Roles; got != 1 {
		t.Errorf("non-partial Plain roles = %d, want 1", got)
	}
	if got := files[2].Symbols[0].Roles; got != 1 {
		t.Errorf("single-part Single roles = %d, want 1", got)
	}
	want := map[string][]string{
		other:                  {"a.cs", "b.cs"},
		"csharp . _ . Single#": {"c.cs"},
	}
	if !reflect.DeepEqual(parts, want) {
		t.Errorf("parts = %v, want %v", parts, want)
	}
}

func TestCanonicalizePartials_SameFileFirstInSourceOrderWins(t *testing.T) {
	files := []FileResult{
		{Path: "x.cs", Language: "csharp", Symbols: []parser.Symbol{
			partSym("Ledger", ledgerScip, true),
			partSym("Ledger", ledgerScip, true),
		}},
	}
	parts := CanonicalizePartials(files)
	if files[0].Symbols[0].Roles != 1 || files[0].Symbols[1].Roles != 0 {
		t.Errorf("roles = %d,%d, want 1,0", files[0].Symbols[0].Roles, files[0].Symbols[1].Roles)
	}
	if want := []string{"x.cs"}; !reflect.DeepEqual(parts[ledgerScip], want) {
		t.Errorf("parts = %v, want %v", parts[ledgerScip], want)
	}
}

func TestCanonicalizePartials_IsIdempotent(t *testing.T) {
	files := []FileResult{
		{Path: "b.cs", Symbols: []parser.Symbol{partSym("Ledger", ledgerScip, true)}},
		{Path: "a.cs", Symbols: []parser.Symbol{partSym("Ledger", ledgerScip, true)}},
	}
	files[1].Symbols[0].Roles = 0 // stale value from an earlier run
	CanonicalizePartials(files)
	CanonicalizePartials(files)
	if files[1].Symbols[0].Roles != 1 || files[0].Symbols[0].Roles != 0 {
		t.Errorf("roles a=%d b=%d, want a=1 b=0", files[1].Symbols[0].Roles, files[0].Symbols[0].Roles)
	}
}
