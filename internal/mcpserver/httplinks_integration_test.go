//go:build integration

package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/hman-pro/projectlens/internal/storage"
)

// seedHTTPSymbol adds one function with a SCIP id to a member.
func seedHTTPSymbol(t *testing.T, ctx context.Context, db *storage.DB, name, scip string) {
	t.Helper()
	fileID, err := db.UpsertFile(ctx, &storage.FileRecord{
		Path: name + ".go", PackageName: "p", Checksum: "c-" + name, Language: "go", CommitSHA: "sha",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.InsertSymbols(ctx, []storage.SymbolRecord{{
		FileID: fileID, Name: name, Kind: "func", PackageName: "p", Signature: "func " + name + "()",
		LineStart: 1, LineEnd: 5, Checksum: "s-" + name, Roles: 1, Language: "go", Exported: true, ScipSymbol: &scip,
	}}); err != nil {
		t.Fatal(err)
	}
	runID, err := db.StartRun(ctx, "sha", storage.RunProviders{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.CompleteRun(ctx, runID, map[string]any{"files": 1, "symbols": 1}); err != nil {
		t.Fatal(err)
	}
}

func TestIntegration_GetHTTPLinks(t *testing.T) {
	ctx := context.Background()
	sw := newScratchWorkspace(t, "mcp_http", 4)
	api, web := sw.addMember(t, "api", 2), sw.addMember(t, "web", 2)
	seedHTTPSymbol(t, ctx, api, "GetInvoice", "scip-get-invoice")
	seedHTTPSymbol(t, ctx, web, "Fetch", "scip-fetch")
	seedHTTPSymbol(t, ctx, web, "Plain", "scip-plain")
	for _, slug := range []string{"api", "web"} {
		if _, err := sw.catalog.UpsertRepoSeen(ctx, slug, "/repos/"+slug, sw.memberSchema(slug)); err != nil {
			t.Fatal(err)
		}
	}
	w := NewWorkspaceFromParts("acme", sw.catalog, []MemberParts{
		{Slug: "api", StorageSchema: sw.memberSchema("api"), DB: api},
		{Slug: "web", StorageSchema: sw.memberSchema("web"), DB: web},
	}, nil)

	// Before any link run.
	p0, text0 := wsCall[HTTPCallersPayload](t, w, "", "get_http_links", map[string]any{"mode": "callers", "symbol": "GetInvoice"})
	if !p0.NotFound || p0.LinkRun != nil || !strings.Contains(text0, "no link run yet; run lens index-links or index the workspace") {
		t.Fatalf("no run: %+v\n%s", p0, text0)
	}

	const inv = "api|/invoices/{}|GetInvoice"
	ep := func(norm, handler, scip string, methods ...string) storage.HTTPLinkEndpointRow {
		return storage.HTTPLinkEndpointRow{Identity: "api|" + norm + "|" + handler, Repo: "api", Language: "go", Methods: methods,
			Norm: norm, ShownTemplate: norm, ShownHandler: handler, HandlerScip: scip, FilePath: "ctl.go", Line: 7, FactsCommit: "abc1234"}
	}
	call := func(repo, file string, line int, scip, outcome, ident string, cands ...string) storage.HTTPLinkCallRow {
		c := storage.HTTPLinkCallRow{Repo: repo, FilePath: file, Line: line, SymbolName: "Fetch", SymbolScip: scip, Language: "go",
			Method: "GET", URLExpr: "/invoices/42", Outcome: outcome, EndpointIdentity: ident, FactsCommit: "f1",
			DecidedAt: time.Now(), Candidates: cands}
		switch outcome {
		case "matched":
			c.Provenance, c.ConfidenceClass = "http_rule", "inferred"
			conf := 1.0
			c.Confidence = &conf
		case "model_linked", "possible":
			c.Provenance, c.ConfidenceClass = "http_model", "inferred"
			if outcome == "possible" {
				c.ConfidenceClass = "ambiguous"
			}
			conf := 0.7
			c.Confidence, c.Model, c.ModelDigest, c.Evidence = &conf, "nimble:9b", "sha256:1", "shown evidence"
		}
		return c
	}
	set := storage.HTTPLinkSet{
		Endpoints: []storage.HTTPLinkEndpointRow{
			ep("/invoices/{}", "GetInvoice", "scip-get-invoice", "GET"),
			ep("/orders/{}", "GetOrder", "", "GET"),
			ep("/orders/{}/lines", "GetLines", ""), // any method
			ep("/things/{}", "ThingA", "", "GET"), ep("/things/{}", "ThingB", "", "GET"),
		},
		Calls: []storage.HTTPLinkCallRow{
			call("web", "b.go", 3, "scip-fetch", "matched", inv),
			call("web", "a.go", 4, "scip-other", "model_linked", inv),
			call("web", "c.go", 5, "scip-other", "possible", inv),
		},
	}
	for i := 0; i < 60; i++ {
		repo := "web"
		if i >= 55 {
			repo = "zed"
		}
		set.Calls = append(set.Calls, call(repo, fmt.Sprintf("u%02d.go", i), i+1, "", "unresolved", "", inv))
	}
	sum, _ := json.Marshal(map[string]any{
		"counts": map[string]int{"matched": 1, "model_linked": 1, "possible": 1, "unresolved": 60, "external": 0},
		"model":  map[string]any{"name": "nimble:9b", "digest": "sha256:1", "enabled": true, "available": true, "cutoff": nil},
		"members": map[string]any{"api": map[string]any{"facts_commit": "abc1234"},
			"web": map[string]any{"facts_commit": "f1"}, "legacy-api": map[string]any{"no_facts": true}}})
	if _, err := sw.catalog.ReplaceHTTPLinks(ctx, set, storage.HTTPLinkRun{StartedAt: time.Now(), CompletedAt: time.Now(),
		Trigger: "index-all", Status: "completed", Summary: sum}); err != nil {
		t.Fatal(err)
	}

	t.Run("by handler symbol name", func(t *testing.T) {
		p, text := wsCall[HTTPCallersPayload](t, w, "", "get_http_links", map[string]any{"mode": "callers", "symbol": "GetInvoice"})
		if p.Mode != "callers" || p.Ambiguous || p.NotFound || p.Endpoint == nil || p.Endpoint.Identity != inv ||
			p.Endpoint.Route != "/invoices/{}" || p.Endpoint.Handler != "GetInvoice" || p.Endpoint.ScipSymbol != "scip-get-invoice" {
			t.Fatalf("endpoint: %+v", p)
		}
		if len(p.Callers.Matched) != 1 || len(p.Callers.ModelLinked) != 1 || len(p.Callers.Possible) != 1 {
			t.Fatalf("callers: %+v", p.Callers)
		}
		m := p.Callers.Matched[0]
		if m.Repo != "web" || m.File != "b.go" || m.Label != "matched" || m.Provenance != "http_rule" || m.Confidence == nil {
			t.Errorf("matched caller: %+v", m)
		}
		if pm := p.Callers.Possible[0]; pm.Label != "possible" || pm.ConfidenceClass != "ambiguous" || pm.Model != "nimble:9b" || pm.Evidence == "" {
			t.Errorf("possible caller: %+v", pm)
		}
		if len(p.Unresolved) != 50 || p.UnresolvedTotal != 60 || !p.UnresolvedCapped || p.Unresolved[0].Rank != 1 {
			t.Errorf("unresolved %d total %d capped %v", len(p.Unresolved), p.UnresolvedTotal, p.UnresolvedCapped)
		}
		if len(p.MembersWithoutFacts) != 1 || p.MembersWithoutFacts[0] != "legacy-api" {
			t.Errorf("members_without_facts = %v", p.MembersWithoutFacts)
		}
		lr := p.LinkRun
		if lr == nil || lr.Status != "completed" || lr.Trigger != "index-all" || lr.Counts == nil || lr.Counts.Unresolved != 60 ||
			lr.Model == nil || lr.Model.Name != "nimble:9b" || lr.Members["legacy-api"].NoFacts != true {
			t.Errorf("link_run = %+v", lr)
		}
		for _, want := range []string{inv, "web/b.go:3", "legacy-api: no HTTP facts, re-index", "50 of 60"} {
			if !strings.Contains(text, want) {
				t.Errorf("text lacks %q:\n%s", want, text)
			}
		}
	})

	t.Run("by scip id", func(t *testing.T) {
		p, _ := wsCall[HTTPCallersPayload](t, w, "", "get_http_links", map[string]any{"mode": "callers", "symbol": "scip-get-invoice", "repo": "api"})
		if p.Endpoint == nil || p.Endpoint.Identity != inv {
			t.Fatalf("%+v", p)
		}
	})

	t.Run("unresolved_repo lists one member uncapped", func(t *testing.T) {
		p, _ := wsCall[HTTPCallersPayload](t, w, "", "get_http_links",
			map[string]any{"mode": "callers", "symbol": "GetInvoice", "unresolved_repo": "web"})
		if len(p.Unresolved) != 55 || p.UnresolvedTotal != 55 || p.UnresolvedCapped {
			t.Errorf("unresolved %d total %d capped %v", len(p.Unresolved), p.UnresolvedTotal, p.UnresolvedCapped)
		}
	})

	t.Run("by method and concrete path", func(t *testing.T) {
		p, _ := wsCall[HTTPCallersPayload](t, w, "", "get_http_links",
			map[string]any{"mode": "callers", "repo": "api", "method": "get", "route": "/invoices/42"})
		if p.Endpoint == nil || p.Endpoint.Identity != inv {
			t.Fatalf("concrete: %+v", p)
		}
		p, _ = wsCall[HTTPCallersPayload](t, w, "", "get_http_links",
			map[string]any{"mode": "callers", "repo": "api", "method": "GET", "route": "/invoices/{id}"})
		if p.Endpoint == nil || p.Endpoint.Identity != inv {
			t.Fatalf("template: %+v", p)
		}
		// An endpoint without methods matches any method.
		p, _ = wsCall[HTTPCallersPayload](t, w, "", "get_http_links",
			map[string]any{"mode": "callers", "repo": "api", "method": "DELETE", "route": "/orders/9/lines"})
		if p.Endpoint == nil || p.Endpoint.Handler != "GetLines" {
			t.Fatalf("any method: %+v", p)
		}
		// A method the endpoint does not serve.
		p, _ = wsCall[HTTPCallersPayload](t, w, "", "get_http_links",
			map[string]any{"mode": "callers", "repo": "api", "method": "POST", "route": "/invoices/42"})
		if !p.NotFound {
			t.Fatalf("method mismatch should not be found: %+v", p)
		}
	})

	t.Run("ambiguous", func(t *testing.T) {
		p, text := wsCall[HTTPCallersPayload](t, w, "", "get_http_links",
			map[string]any{"mode": "callers", "repo": "api", "method": "GET", "route": "/things/1"})
		if !p.Ambiguous || p.Endpoint != nil || len(p.Candidates) != 2 || len(p.Callers.Matched) != 0 {
			t.Fatalf("%+v", p)
		}
		if !strings.Contains(text, "ThingA") || !strings.Contains(text, "ThingB") || !strings.Contains(text, "SCIP id") {
			t.Errorf("text: %s", text)
		}
	})

	t.Run("not found", func(t *testing.T) {
		p, text := wsCall[HTTPCallersPayload](t, w, "", "get_http_links",
			map[string]any{"mode": "callers", "repo": "api", "method": "GET", "route": "/nope"})
		if !p.NotFound || p.Endpoint != nil || p.Ambiguous {
			t.Fatalf("%+v", p)
		}
		if !strings.Contains(text, "No endpoint") {
			t.Errorf("text: %s", text)
		}
		_, homeText := wsCall[HTTPCallersPayload](t, w, "api", "get_http_links", map[string]any{"mode": "callers", "symbol": "Zzz"})
		if !strings.Contains(homeText, `repo="*"`) {
			t.Errorf("home not_found text lacks the repo hint: %s", homeText)
		}
		p, _ = wsCall[HTTPCallersPayload](t, w, "", "get_http_links", map[string]any{"mode": "callers", "symbol": "Zzz"})
		if !p.NotFound {
			t.Fatalf("symbol: %+v", p)
		}
	})

	t.Run("argument errors", func(t *testing.T) {
		for _, args := range []map[string]any{
			{"mode": "callers"},
			{"mode": "callers", "method": "GET", "route": "/x"},
			{"mode": "bogus"},
			{"mode": "callers", "symbol": "x", "repo": "nope"},
			{"mode": "callers", "symbol": "GetInvoice", "unresolved_repo": "nope"},
		} {
			if res := wsRaw(t, w, "", "get_http_links", args); !res.IsError {
				t.Errorf("%v: want a tool error, got %s", args, resultText(res))
			}
		}
	})

	t.Run("symbol context http block", func(t *testing.T) {
		p, text := wsCall[SymbolContextPayload](t, w, "", "get_symbol_context", map[string]any{"name": "GetInvoice", "repo": "api"})
		if p.HTTP == nil || len(p.HTTP.Serves) != 1 || len(p.HTTP.Calls) != 0 {
			t.Fatalf("serves: %+v", p.HTTP)
		}
		s := p.HTTP.Serves[0]
		if s.Endpoint.Identity != inv || s.Counts != (HTTPServedCounts{Matched: 1, ModelLinked: 1, Possible: 1, Unresolved: 60}) ||
			len(s.Callers) != 3 || s.Callers[0].Label != "matched" {
			t.Errorf("served: %+v", s)
		}
		if len(p.HTTP.MembersWithoutFacts) != 1 || p.HTTP.MembersWithoutFacts[0] != "legacy-api" {
			t.Errorf("members_without_facts = %v", p.HTTP.MembersWithoutFacts)
		}
		if !strings.Contains(text, "HTTP") || !strings.Contains(text, inv) {
			t.Errorf("text lacks the http block:\n%s", text)
		}
		p, _ = wsCall[SymbolContextPayload](t, w, "", "get_symbol_context", map[string]any{"name": "Fetch", "repo": "web"})
		if p.HTTP == nil || len(p.HTTP.Serves) != 0 || len(p.HTTP.Calls) != 1 || p.HTTP.Calls[0].Label != "matched" || p.HTTP.Calls[0].Endpoint != inv {
			t.Fatalf("calls: %+v", p.HTTP)
		}
	})

	t.Run("failed latest run changes status only", func(t *testing.T) {
		if _, err := sw.catalog.RecordFailedHTTPLinkRun(ctx, storage.HTTPLinkRun{StartedAt: time.Now(), CompletedAt: time.Now(),
			Trigger: "index-links", Summary: json.RawMessage(`{"error":"boom","counts":{"matched":99},"members":{"api":{"no_facts":true}}}`)}); err != nil {
			t.Fatal(err)
		}
		p, _ := wsCall[HTTPCallersPayload](t, w, "", "get_http_links", map[string]any{"mode": "callers", "symbol": "GetInvoice"})
		lr := p.LinkRun
		if lr == nil || lr.Status != "failed" || lr.Error != "boom" || lr.Trigger != "index-links" ||
			lr.Counts == nil || lr.Counts.Matched != 1 || lr.Members["legacy-api"].NoFacts != true {
			t.Errorf("link_run = %+v", lr)
		}
		if len(p.MembersWithoutFacts) != 1 || p.MembersWithoutFacts[0] != "legacy-api" {
			t.Errorf("members_without_facts = %v", p.MembersWithoutFacts)
		}
	})

	t.Run("symbol context without http data omits the block", func(t *testing.T) {
		p, _ := wsCall[SymbolContextPayload](t, w, "", "get_symbol_context", map[string]any{"name": "Plain", "repo": "web"})
		if p.Target.Name != "Plain" || p.HTTP != nil {
			t.Errorf("http = %+v", p.HTTP)
		}
	})
}

func TestIntegration_FailedRunWithoutCompletedSaysNoLinkSet(t *testing.T) {
	ctx := context.Background()
	sw := newScratchWorkspace(t, "mcp_httpf", 4)
	api := sw.addMember(t, "api", 2)
	if _, err := sw.catalog.UpsertRepoSeen(ctx, "api", "/repos/api", sw.memberSchema("api")); err != nil {
		t.Fatal(err)
	}
	if _, err := sw.catalog.RecordFailedHTTPLinkRun(ctx, storage.HTTPLinkRun{StartedAt: time.Now(), CompletedAt: time.Now(),
		Trigger: "index-links", Summary: json.RawMessage(`{"error":"boom"}`)}); err != nil {
		t.Fatal(err)
	}
	w := NewWorkspaceFromParts("acme", sw.catalog, []MemberParts{{Slug: "api", StorageSchema: sw.memberSchema("api"), DB: api}}, nil)
	_, text := wsCall[HTTPCallersPayload](t, w, "", "get_http_links", map[string]any{"mode": "callers", "symbol": "x"})
	if !strings.Contains(text, "no link set yet") || strings.Contains(text, "last completed run") {
		t.Errorf("text: %s", text)
	}
}
