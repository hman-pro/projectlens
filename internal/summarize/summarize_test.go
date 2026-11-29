package summarize

import (
	"testing"

	"github.com/hman-pro/projectlens/internal/storage"
)

// TestExportedSignatures checks that package summaries pick symbols by the
// stored exported flag, not by the name's case (research R6), and fall back
// to "<kind> <name>" when a signature is empty.
func TestExportedSignatures(t *testing.T) {
	syms := []storage.SymbolRecord{
		{Name: "Run", Kind: "func", Signature: "func Run()", Exported: true},
		{Name: "helper", Kind: "func", Signature: "func helper()", Exported: false},
		{Name: "make_report", Kind: "func", Signature: "def make_report():", Exported: true},
		{Name: "Helper", Kind: "class", Signature: "class Helper:", Exported: false},
		{Name: "Config", Kind: "struct", Exported: true},
	}
	got := exportedSignatures(syms)
	want := []string{"func Run()", "def make_report():", "struct Config"}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("sig[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

// TestMissingPackages checks that summaries are keyed by (language,
// package): a Go "util" summary does not cover a Python "util" module.
func TestMissingPackages(t *testing.T) {
	all := []storage.PackageKey{
		{Language: "go", Package: "util"},
		{Language: "python", Package: "util"},
		{Language: "csharp", Package: "Acme.Billing"},
	}
	existing := []storage.PackageKey{{Language: "go", Package: "util"}}
	got := missingPackages(all, existing)
	want := []storage.PackageKey{{Language: "python", Package: "util"}, {Language: "csharp", Package: "Acme.Billing"}}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("missing[%d] = %v, want %v", i, got[i], want[i])
		}
	}
}
