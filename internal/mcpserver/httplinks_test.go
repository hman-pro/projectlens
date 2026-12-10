package mcpserver

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/hman-pro/projectlens/internal/storage"
)

// TestRenderHTTPCallersNotRuledOut pins the text form of the "Cannot be ruled
// out" block (spec 010 contracts/mcp-tools.md).
func TestRenderHTTPCallersNotRuledOut(t *testing.T) {
	ep := HTTPEndpoint{Identity: "api|/items/{}|Get", Repo: "api", Methods: []string{"GET"}, Route: "/items/{id}", Handler: "Get", File: "h.go", Line: 7}
	base := HTTPCallersPayload{Mode: "callers", Endpoint: &ep, NotRuledOutByMember: map[string]int{}}
	caller := func(repo, file string, line int, label, endpoint string) HTTPCaller {
		return HTTPCaller{Repo: repo, File: file, Line: line, Symbol: "fetch", Method: "GET", URLExpr: "url", Label: label, Endpoint: endpoint, PathState: "unresolved", PathSource: "parameter", PathSourceName: "base"}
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
  - storefront/a.py:42 fetch GET url [unresolved; parameter base]
  - billing/b.py:3 fetch GET url [unresolved; parameter base] -> possible billing|/x|X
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

// TestToHTTPCallerPathState pins the path fields every caller list shares
// (callers, dependencies, dependents, the symbol context): path_state always,
// path_source and path_source_name only when the state is not resolved.
func TestToHTTPCallerPathState(t *testing.T) {
	row := func(state, source, name string) storage.HTTPLinkCallRow {
		return storage.HTTPLinkCallRow{Repo: "web", FilePath: "a.py", Line: 3, SymbolName: "f", Method: "GET", URLExpr: "u",
			Outcome: "unresolved", PathState: state, PathSource: source, PathSourceName: name}
	}
	cases := []struct {
		name                  string
		row                   storage.HTTPLinkCallRow
		state, source, srcNam string
		text                  string
	}{
		{"parameter", row("unresolved", "parameter", "base"), "unresolved", "parameter", "base", "web/a.py:3 f GET u [unresolved; parameter base]"},
		{"no name", row("partial", "call_result", ""), "partial", "call_result", "", "web/a.py:3 f GET u [partial; call_result]"},
		{"resolved reads back unknown", row("resolved", "unknown", ""), "resolved", "", "", "web/a.py:3 f GET u [resolved]"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := toHTTPCaller(c.row)
			if got.PathState != c.state || got.PathSource != c.source || got.PathSourceName != c.srcNam {
				t.Errorf("caller path fields = %q %q %q, want %q %q %q", got.PathState, got.PathSource, got.PathSourceName, c.state, c.source, c.srcNam)
			}
			if text := callerText(got); text != c.text {
				t.Errorf("text %q, want %q", text, c.text)
			}
			raw, err := json.Marshal(got)
			if err != nil {
				t.Fatal(err)
			}
			var m map[string]any
			_ = json.Unmarshal(raw, &m)
			if m["path_state"] != c.state {
				t.Errorf("json path_state = %v, want %q", m["path_state"], c.state)
			}
			if _, ok := m["path_source"]; ok != (c.source != "") {
				t.Errorf("json path_source present = %v, want %v", ok, c.source != "")
			}
			if _, ok := m["path_source_name"]; ok != (c.srcNam != "") {
				t.Errorf("json path_source_name present = %v, want %v", ok, c.srcNam != "")
			}
		})
	}
}
