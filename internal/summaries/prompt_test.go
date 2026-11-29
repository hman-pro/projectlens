package summaries

import (
	"strings"
	"testing"
)

func TestBuildPackageSummaryPrompt_ContainsPackageName(t *testing.T) {
	prompt := BuildPackageSummaryPrompt("go", "mypackage", []string{"Foo", "Bar"})
	if !strings.Contains(prompt, "mypackage") {
		t.Errorf("prompt missing package name: %s", prompt)
	}
}

func TestBuildPackageSummaryPrompt_ContainsAllSymbols(t *testing.T) {
	syms := []string{"func New() *Client", "func (c *Client) Do()"}
	prompt := BuildPackageSummaryPrompt("go", "config", syms)
	for _, s := range syms {
		if !strings.Contains(prompt, s) {
			t.Errorf("prompt missing symbol %q", s)
		}
	}
}

func TestBuildPackageSummaryPrompt_EmptySymbols(t *testing.T) {
	prompt := BuildPackageSummaryPrompt("go", "empty", nil)
	if prompt == "" {
		t.Error("prompt empty for empty symbols")
	}
}

func TestBuildPackageSummaryPrompt_ContainsSystemInstruction(t *testing.T) {
	prompt := BuildPackageSummaryPrompt("go", "pkg", []string{"X"})

	if !strings.Contains(prompt, "Go package documentation expert") {
		t.Error("expected prompt to contain system instruction about Go package documentation expert")
	}
	if !strings.Contains(prompt, "2-4 sentence summary") {
		t.Error("expected prompt to mention 2-4 sentence summary")
	}
	if !strings.Contains(prompt, "Exported symbols:") {
		t.Error("expected prompt to contain 'Exported symbols:' header")
	}
	if !strings.Contains(prompt, "concise summary focused on purpose and usage") {
		t.Error("expected prompt to contain closing instruction")
	}
}

func TestBuildPackageSummaryPrompt_SymbolsOnSeparateLines(t *testing.T) {
	symbols := []string{"Alpha", "Beta", "Gamma"}
	prompt := BuildPackageSummaryPrompt("go", "test", symbols)

	// Each symbol should be on its own line.
	for _, sym := range symbols {
		if !strings.Contains(prompt, "\n"+sym+"\n") {
			t.Errorf("expected symbol %q to be on its own line in prompt:\n%s", sym, prompt)
		}
	}
}

// TestBuildPackageSummaryPrompt_NamesLanguageAndUnit: the prompt names the
// language and its unit (Go package, C# namespace, Python module), and the
// Go prompt is unchanged from before multi-language support (T028).
func TestBuildPackageSummaryPrompt_NamesLanguageAndUnit(t *testing.T) {
	syms := []string{"X"}
	goWant := "You are a Go package documentation expert. Given the following exported symbols from a Go package, write a 2-4 sentence summary of what this package does, when a developer would use it, and its main responsibilities.\n\n" +
		"Package: widget\n\nExported symbols:\nX\n\nWrite a concise summary focused on purpose and usage, not implementation details."
	if got := BuildPackageSummaryPrompt("go", "widget", syms); got != goWant {
		t.Errorf("Go prompt changed:\n got: %q\nwant: %q", got, goWant)
	}
	if got := BuildPackageSummaryPrompt("", "widget", syms); got != goWant {
		t.Errorf("empty language must mean Go:\n got: %q", got)
	}

	cases := []struct {
		lang, unit string
		want       []string
		notWant    []string
	}{
		{"csharp", "Acme.Billing", []string{
			"C# namespace documentation expert",
			"exported symbols from a C# namespace",
			"what this namespace does",
			"Namespace: Acme.Billing\n",
		}, []string{"Go package", "Package: "}},
		{"python", "reports.service", []string{
			"Python module documentation expert",
			"exported symbols from a Python module",
			"what this module does",
			"Module: reports.service\n",
		}, []string{"Go package", "Package: "}},
	}
	for _, tc := range cases {
		got := BuildPackageSummaryPrompt(tc.lang, tc.unit, syms)
		for _, w := range tc.want {
			if !strings.Contains(got, w) {
				t.Errorf("%s prompt missing %q:\n%s", tc.lang, w, got)
			}
		}
		for _, nw := range tc.notWant {
			if strings.Contains(got, nw) {
				t.Errorf("%s prompt should not contain %q:\n%s", tc.lang, nw, got)
			}
		}
	}
}
