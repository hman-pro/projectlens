//go:build integration

package mcpserver

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hman-pro/projectlens/internal/storage"
)

// notFitWorkspace seeds api (two endpoints) and calls with closed value sets.
func notFitWorkspace(t *testing.T) *Workspace {
	t.Helper()
	ctx := context.Background()
	sw := newScratchWorkspace(t, "mcp_nf", 4)
	api, web, zed := sw.addMember(t, "api", 2), sw.addMember(t, "web", 2), sw.addMember(t, "zed", 2)
	seedHTTPSymbol(t, ctx, api, "GetItem", "scip-get-item")
	for _, slug := range []string{"api", "web", "zed"} {
		if _, err := sw.catalog.UpsertRepoSeen(ctx, slug, "/repos/"+slug, sw.memberSchema(slug)); err != nil {
			t.Fatal(err)
		}
	}
	const item, orders = "api|/items/{}|GetItem", "api|/orders|Orders"
	ep := func(ident, norm, tmpl, handler, scip string) storage.HTTPLinkEndpointRow {
		return storage.HTTPLinkEndpointRow{Identity: ident, Repo: "api", Language: "go", Methods: []string{"GET"}, Norm: norm,
			Template: tmpl, ShownTemplate: tmpl, ShownHandler: handler, HandlerScip: scip, FilePath: "ctl.go", Line: 7, FactsCommit: "abc"}
	}
	call := func(repo, file string, line int, outcome, state string, patterns []string, values int, cands ...string) storage.HTTPLinkCallRow {
		return storage.HTTPLinkCallRow{Repo: repo, FilePath: file, Line: line, SymbolName: "fetch", Language: "python", Method: "GET",
			URLExpr: "url", Outcome: outcome, FactsCommit: "f1", DecidedAt: time.Now(), Candidates: cands,
			PathState: state, PathPatterns: patterns, PathValues: values}
	}
	set := storage.HTTPLinkSet{
		Endpoints: []storage.HTTPLinkEndpointRow{ep(item, "/items/{}", "/items/{id}", "GetItem", "scip-get-item"), ep(orders, "/orders", "/orders", "Orders", "")},
		Calls: []storage.HTTPLinkCallRow{
			// closed, one value reaches /items/{id}: not_ruled_out
			call("web", "reaches.py", 1, "unresolved", "several", []string{"/items/*", "/orders"}, 2),
			// closed, none reaches: not_fit
			call("web", "fit_orders.py", 2, "unresolved", "several", []string{"/orders", "/invoices"}, 2),
			call("zed", "fit_other.py", 3, "unresolved", "several", []string{"/a", "/b"}, 2),
			// open: opaque, not_ruled_out
			call("web", "open.py", 4, "unresolved", "unresolved", []string{"*"}, 0),
		},
	}
	if _, err := sw.catalog.ReplaceHTTPLinks(ctx, set, storage.HTTPLinkRun{StartedAt: time.Now(), CompletedAt: time.Now(),
		Trigger: "index-all", Status: "completed", Summary: json.RawMessage(nroSummary)}); err != nil {
		t.Fatal(err)
	}
	return NewWorkspaceFromParts("acme", sw.catalog, []MemberParts{
		{Slug: "api", StorageSchema: sw.memberSchema("api"), DB: api},
		{Slug: "web", StorageSchema: sw.memberSchema("web"), DB: web},
		{Slug: "zed", StorageSchema: sw.memberSchema("zed"), DB: zed},
	}, nil)
}

func TestIntegration_CallersNotFit(t *testing.T) {
	w := notFitWorkspace(t)
	args := func(extra map[string]any) map[string]any {
		m := map[string]any{"mode": "callers", "symbol": "GetItem"}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}
	p, text := wsCall[HTTPCallersPayload](t, w, "", "get_http_links", args(nil))
	if got := fileList(p.NotRuledOut); !slices.Equal(got, []string{"reaches.py", "open.py"}) {
		t.Errorf("not_ruled_out = %v, want reaches.py and open.py only", got)
	}
	if p.NotFitTotal != 2 || !reflect.DeepEqual(p.NotFitByMember, map[string]int{"web": 1, "zed": 1}) {
		t.Errorf("not_fit_total %d by member %v", p.NotFitTotal, p.NotFitByMember)
	}
	if p.NotFit == nil || len(p.NotFit) != 0 {
		t.Errorf("not_fit = %#v, want [] without not_fit_repo", p.NotFit)
	}
	if !strings.Contains(text, "Visible values do not fit (2: web 1, zed 1):") {
		t.Errorf("text lacks the not-fit block:\n%s", text)
	}
	raw := wsRaw(t, w, "", "get_http_links", args(nil))
	b, _ := json.Marshal(raw.StructuredContent)
	if !strings.Contains(string(b), `"not_fit":[]`) {
		t.Errorf("payload has no not_fit []: %s", b)
	}

	one, text := wsCall[HTTPCallersPayload](t, w, "", "get_http_links", args(map[string]any{"not_fit_repo": "web"}))
	if got := fileList(one.NotFit); !slices.Equal(got, []string{"fit_orders.py"}) || one.NotFitTotal != 2 {
		t.Errorf("not_fit_repo=web: listed %v total %d", got, one.NotFitTotal)
	}
	if !strings.Contains(text, "web/fit_orders.py:2") {
		t.Errorf("text lacks the listed call:\n%s", text)
	}
	all, _ := wsCall[HTTPCallersPayload](t, w, "", "get_http_links", args(map[string]any{"not_fit_repo": "*"}))
	if got := fileList(all.NotFit); !slices.Equal(got, []string{"fit_orders.py", "fit_other.py"}) {
		t.Errorf("not_fit_repo=*: listed %v", got)
	}
	// A call is in one part.
	for _, c := range all.NotFit {
		if slices.Contains(fileList(all.NotRuledOut), c.File) {
			t.Errorf("%s is in not_ruled_out and not_fit", c.File)
		}
	}
	// unresolved_repo narrows not_ruled_out, never the not-fit counts.
	nw, _ := wsCall[HTTPCallersPayload](t, w, "", "get_http_links", args(map[string]any{"unresolved_repo": "web"}))
	if nw.NotFitTotal != 2 || !reflect.DeepEqual(nw.NotFitByMember, map[string]int{"web": 1, "zed": 1}) {
		t.Errorf("unresolved_repo=web: not_fit_total %d by member %v, want every member counted", nw.NotFitTotal, nw.NotFitByMember)
	}
	if res := wsRaw(t, w, "", "get_http_links", args(map[string]any{"not_fit_repo": "nope"})); !res.IsError {
		t.Error("unknown not_fit_repo: want a tool error")
	}
}

func TestIntegration_SymbolContextNotFit(t *testing.T) {
	w := notFitWorkspace(t)
	p, _ := wsCall[SymbolContextPayload](t, w, "", "get_symbol_context", map[string]any{"name": "GetItem", "repo": "api"})
	if p.HTTP == nil || len(p.HTTP.Serves) != 1 || p.HTTP.Serves[0].Counts.NotFit != 2 || p.HTTP.Serves[0].Counts.NotRuledOut != 2 {
		t.Fatalf("serves = %+v, want counts not_fit 2 not_ruled_out 2", p.HTTP)
	}
}
