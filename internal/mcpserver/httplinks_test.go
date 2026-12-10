package mcpserver

import (
	"strings"
	"testing"
)

// TestRenderHTTPCallersNotRuledOut pins the text form of the "Cannot be ruled
// out" block (spec 010 contracts/mcp-tools.md).
func TestRenderHTTPCallersNotRuledOut(t *testing.T) {
	ep := HTTPEndpoint{Identity: "api|/items/{}|Get", Repo: "api", Methods: []string{"GET"}, Route: "/items/{id}", Handler: "Get", File: "h.go", Line: 7}
	base := HTTPCallersPayload{Mode: "callers", Endpoint: &ep, NotRuledOutByMember: map[string]int{}}
	caller := func(repo, file string, line int, label, endpoint string) HTTPCaller {
		return HTTPCaller{Repo: repo, File: file, Line: line, Symbol: "fetch", Method: "GET", URLExpr: "url", Label: label, Endpoint: endpoint}
	}
	t.Run("capped", func(t *testing.T) {
		p := base
		p.NotRuledOut = []HTTPCaller{caller("storefront", "a.py", 42, "unresolved", ""), caller("billing", "b.py", 3, "possible", "billing|/x|X")}
		p.NotRuledOutTotal = 143
		p.NotRuledOutByMember = map[string]int{"storefront": 120, "billing": 23}
		p.NotRuledOutCapped = true
		want := `Endpoint: GET /items/{id} -> Get [api] h.go:7 (api|/items/{}|Get)

Callers, matched (0):

Callers, model_linked (0):

Callers, possible (0):

Cannot be ruled out (143: storefront 120, billing 23; showing 2):
  - storefront/a.py:42 fetch GET url
  - billing/b.py:3 fetch GET url -> possible billing|/x|X
This answer is not closed: 143 calls with unresolved paths may reach this endpoint.
Follow each path source in the code, or pass unresolved_repo=<member> to list one member in full.
No host map is declared; declaring http_links.members narrows this list (docs/operations.md).

` + noLinkRunText + "\n"
		if got := renderHTTPCallers(p); got != want {
			t.Errorf("text:\n%s\nwant:\n%s", got, want)
		}
	})
	t.Run("uncapped with a host map", func(t *testing.T) {
		p := base
		p.NotRuledOut = []HTTPCaller{caller("web", "a.py", 1, "unresolved", "")}
		p.NotRuledOutTotal, p.NotRuledOutByMember, p.HostMapDeclared = 1, map[string]int{"web": 1}, true
		got := renderHTTPCallers(p)
		for _, want := range []string{"Cannot be ruled out (1: web 1):\n", "This answer is not closed: 1 calls"} {
			if !strings.Contains(got, want) {
				t.Errorf("text lacks %q:\n%s", want, got)
			}
		}
		if strings.Contains(got, "No host map") || strings.Contains(got, "showing") {
			t.Errorf("text has a host-map hint or showing with a map and no cap:\n%s", got)
		}
	})
	t.Run("empty part has no block", func(t *testing.T) {
		got := renderHTTPCallers(base)
		if strings.Contains(got, "Cannot be ruled out") || strings.Contains(got, "not closed") || strings.Contains(got, "No host map") {
			t.Errorf("empty part rendered:\n%s", got)
		}
	})
}
