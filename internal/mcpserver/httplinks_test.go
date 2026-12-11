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
This answer is not closed: 143 calls may reach this endpoint and are not linked to it.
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
		for _, want := range []string{"Cannot be ruled out (1: web 1):\n", "This answer is not closed: 1 calls may reach"} {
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
		{"parameter", row("unresolved", "parameter", "base"), "unresolved", "parameter", "base", "web/a.py:3 f GET u [unresolved; parameter base; no_value_sets]"},
		{"no name", row("partial", "call_result", ""), "partial", "call_result", "", "web/a.py:3 f GET u [partial; call_result; no_value_sets]"},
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

// TestToHTTPCallerMeasured pins the measured precision of a linked caller's
// label for its decider: present on matched, model_linked and possible, absent
// on unresolved and external calls.
func TestToHTTPCallerMeasured(t *testing.T) {
	const nimble = "13ae0a50610239c7cc52589608fc86f8405c5cf1daddd98798771a159e549792"
	row := func(label, prov, model, digest string) storage.HTTPLinkCallRow {
		return storage.HTTPLinkCallRow{Repo: "web", FilePath: "a.py", Line: 3, SymbolName: "f", Method: "GET", URLExpr: "u",
			Outcome: label, Provenance: prov, Model: model, ModelDigest: digest, PathState: "resolved"}
	}
	t.Run("rules matched", func(t *testing.T) {
		got := toHTTPCaller(row("matched", "http_rule", "", ""))
		m := got.Measured
		if m == nil || m.Precision == nil || *m.Precision != 0.84 || m.N != 19 || *m.Low != 0.62 || *m.High != 0.94 ||
			m.Source != "bench/eval-http-oss CUTOFF.md, 2026-12-10" {
			t.Fatalf("measured = %+v", m)
		}
		if text := callerText(got); !strings.HasSuffix(text, " measured 0.84 [0.62-0.94] n=19") {
			t.Errorf("text %q", text)
		}
	})
	t.Run("model possible", func(t *testing.T) {
		m := toHTTPCaller(row("possible", "http_model", "nimble:9b", nimble)).Measured
		if m == nil || m.Precision == nil || *m.Precision != 0.77 || m.N != 57 {
			t.Fatalf("measured = %+v", m)
		}
	})
	t.Run("model_linked has no entry", func(t *testing.T) {
		got := toHTTPCaller(row("model_linked", "http_model", "nimble:9b", nimble))
		if got.Measured == nil || got.Measured.Status != "not_measured" || got.Measured.Precision != nil {
			t.Fatalf("measured = %+v", got.Measured)
		}
		if text := callerText(got); !strings.HasSuffix(text, " not measured") {
			t.Errorf("text %q", text)
		}
		raw, _ := json.Marshal(got.Measured)
		if string(raw) != `{"status":"not_measured"}` {
			t.Errorf("json %s", raw)
		}
	})
	t.Run("other digest is not measured", func(t *testing.T) {
		got := toHTTPCaller(row("possible", "http_model", "nimble:9b", "other"))
		if got.Measured == nil || got.Measured.Status != "not_measured" {
			t.Fatalf("measured = %+v", got.Measured)
		}
	})
	t.Run("unlinked calls carry none", func(t *testing.T) {
		for _, l := range []string{"unresolved", "external"} {
			if got := toHTTPCaller(row(l, "http_rule", "", "")); got.Measured != nil {
				t.Errorf("%s: measured = %+v", l, got.Measured)
			}
		}
	})
}

// TestRenderSymbolHTTPNotRuledOut: the symbol context text says how many calls
// cannot be ruled out, so a reader does not take the linked counts as the whole.
func TestRenderSymbolHTTPNotRuledOut(t *testing.T) {
	ep := HTTPEndpoint{Identity: "api|/items/{}|Get", Repo: "api", Methods: []string{"GET"}, Route: "/items/{id}", Handler: "Get", File: "h.go", Line: 7}
	h := &SymbolHTTP{Serves: []HTTPServed{{Endpoint: ep, Counts: HTTPServedCounts{Matched: 1, NotRuledOut: 4}}}}
	if got := renderSymbolHTTP(h); !strings.Contains(got, "4 cannot be ruled out (get_http_links mode=callers lists them)") {
		t.Errorf("text lacks the not-ruled-out count:\n%s", got)
	}
	h.Serves[0].Counts.NotRuledOut = 0
	if got := renderSymbolHTTP(h); strings.Contains(got, "cannot be ruled out") {
		t.Errorf("text mentions not-ruled-out with none:\n%s", got)
	}
}

// TestRenderHTTPCallersNotFit pins the "Visible values do not fit" block (spec
// 011 contracts/mcp-tools.md): shown only with a count, listing only on request.
func TestRenderHTTPCallersNotFit(t *testing.T) {
	ep := HTTPEndpoint{Identity: "api|/items/{}|Get", Repo: "api", Methods: []string{"GET"}, Route: "/items/{id}", Handler: "Get", File: "h.go", Line: 7}
	base := HTTPCallersPayload{Mode: "callers", Endpoint: &ep, NotRuledOutByMember: map[string]int{}, NotFit: []HTTPCaller{}, NotFitByMember: map[string]int{}}
	t.Run("counts only", func(t *testing.T) {
		p := base
		p.NotFitTotal, p.NotFitByMember = 37, map[string]int{"storefront": 30, "billing-api": 7}
		got := renderHTTPCallers(p)
		want := `
Visible values do not fit (37: storefront 30, billing-api 7):
  These calls' values in their own member's code cannot reach this endpoint; they could still
  reach it through a value set outside that code. Pass not_fit_repo=<member> to list them.
`
		if !strings.Contains(got, want) {
			t.Errorf("text lacks the block:\n%s", got)
		}
	})
	t.Run("listed", func(t *testing.T) {
		p := base
		p.NotFitTotal, p.NotFitByMember = 1, map[string]int{"web": 1}
		p.NotFit = []HTTPCaller{{Repo: "web", File: "a.py", Line: 4, Symbol: "f", Method: "GET", URLExpr: "p", Label: "unresolved", PathState: "several"}}
		got := renderHTTPCallers(p)
		if !strings.Contains(got, "Visible values do not fit (1: web 1):\n") || !strings.Contains(got, "  - web/a.py:4 f GET p [several]\n") {
			t.Errorf("text:\n%s", got)
		}
	})
	t.Run("none has no block", func(t *testing.T) {
		if got := renderHTTPCallers(base); strings.Contains(got, "do not fit") {
			t.Errorf("empty part rendered:\n%s", got)
		}
	})
}

func TestRenderSymbolHTTPNotFit(t *testing.T) {
	ep := HTTPEndpoint{Identity: "api|/items/{}|Get", Repo: "api", Methods: []string{"GET"}, Route: "/items/{id}", Handler: "Get", File: "h.go", Line: 7}
	h := &SymbolHTTP{Serves: []HTTPServed{{Endpoint: ep, Counts: HTTPServedCounts{NotFit: 5}}}}
	if got := renderSymbolHTTP(h); !strings.Contains(got, "5 visible values do not fit") {
		t.Errorf("text lacks the not-fit count:\n%s", got)
	}
	h.Serves[0].Counts.NotFit = 0
	if got := renderSymbolHTTP(h); strings.Contains(got, "do not fit") {
		t.Errorf("text mentions not-fit with none:\n%s", got)
	}
}

// TestToHTTPCallerValueSets pins the value-set keys and their text form.
func TestToHTTPCallerValueSets(t *testing.T) {
	base := storage.HTTPLinkCallRow{Repo: "web", FilePath: "a.py", Line: 3, SymbolName: "f", Method: "GET", URLExpr: "u", Outcome: "unresolved"}
	with := func(f func(*storage.HTTPLinkCallRow)) storage.HTTPLinkCallRow { r := base; f(&r); return r }
	cases := []struct {
		name     string
		row      storage.HTTPLinkCallRow
		values   int
		patterns []string
		reason   string
		text     string
	}{
		{"several", with(func(r *storage.HTTPLinkCallRow) {
			r.PathState, r.PathSource, r.PathSourceName, r.PathValues, r.PathPatterns = "several", "field", "orders_path", 2, []string{"/b/*", "/a/*"}
		}), 2, []string{"/a/*", "/b/*"}, "", "web/a.py:3 f GET u [several 2; field orders_path] /a/*, /b/*"},
		{"resolved from set", with(func(r *storage.HTTPLinkCallRow) {
			r.PathState, r.PathValues, r.PathPatterns = "resolved", 1, []string{"/a/*"}
		}), 1, []string{"/a/*"}, "", "web/a.py:3 f GET u [resolved 1] /a/*"},
		{"resolved plain", with(func(r *storage.HTTPLinkCallRow) {
			r.PathState, r.PathPatterns = "resolved", []string{"/a/*"}
		}), 0, nil, "", "web/a.py:3 f GET u [resolved]"},
		{"open with reason", with(func(r *storage.HTTPLinkCallRow) {
			r.PathState, r.PathSource, r.PathSourceName, r.PathOpenReason = "unresolved", "parameter", "url", "no_call_site"
		}), 0, nil, "no_call_site", "web/a.py:3 f GET u [unresolved; parameter url; no_call_site]"},
		{"open partial with pattern", with(func(r *storage.HTTPLinkCallRow) {
			r.PathState, r.PathSource, r.PathPatterns, r.PathOpenReason = "partial", "local", []string{"/a/*"}, "unknown_binding"
		}), 0, []string{"/a/*"}, "unknown_binding", "web/a.py:3 f GET u [partial; local; unknown_binding] /a/*"},
		{"open older facts", with(func(r *storage.HTTPLinkCallRow) { r.PathState = "partial" }), 0, nil, "no_value_sets", "web/a.py:3 f GET u [partial; no_value_sets]"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := toHTTPCaller(c.row)
			if got.PathValues != c.values || got.PathOpenReason != c.reason || strings.Join(got.PathPatterns, ",") != strings.Join(c.patterns, ",") {
				t.Errorf("values %d patterns %v reason %q, want %d %v %q", got.PathValues, got.PathPatterns, got.PathOpenReason, c.values, c.patterns, c.reason)
			}
			if text := callerText(got); text != c.text {
				t.Errorf("text %q, want %q", text, c.text)
			}
		})
	}
}

// TestListedPartsShowPatterns pins that the listed not_fit and not_ruled_out
// lines carry the call's patterns.
func TestListedPartsShowPatterns(t *testing.T) {
	c := HTTPCaller{Repo: "web", File: "a.py", Line: 3, Symbol: "f", Method: "GET", URLExpr: "u", Label: "unresolved",
		PathState: "several", PathValues: 2, PathSource: "field", PathSourceName: "p", PathPatterns: []string{"/a/*", "/b/*"}}
	p := HTTPCallersPayload{NotFit: []HTTPCaller{c}, NotFitTotal: 1, NotFitByMember: map[string]int{"web": 1},
		NotRuledOut: []HTTPCaller{c}, NotRuledOutTotal: 1, NotRuledOutByMember: map[string]int{"web": 1}}
	want := "[several 2; field p] /a/*, /b/*"
	for name, text := range map[string]string{"not_fit": notFitText(p), "not_ruled_out": notRuledOutText(p)} {
		if !strings.Contains(text, want) {
			t.Errorf("%s block lacks %q:\n%s", name, want, text)
		}
	}
}
