//go:build integration

package mcpserver

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/hman-pro/projectlens/internal/storage"
)

// TestIntegration_GetHTTPLinksGraphModes: shop and admin call billing, admin
// also calls shop, billing calls itself and an external host.
func TestIntegration_GetHTTPLinksGraphModes(t *testing.T) {
	ctx := context.Background()
	sw := newScratchWorkspace(t, "mcp_httpg", 4)
	billing, shop, admin := sw.addMember(t, "billing", 2), sw.addMember(t, "shop", 2), sw.addMember(t, "admin", 2)
	for _, slug := range []string{"billing", "shop", "admin"} {
		if _, err := sw.catalog.UpsertRepoSeen(ctx, slug, "/repos/"+slug, sw.memberSchema(slug)); err != nil {
			t.Fatal(err)
		}
	}
	w := NewWorkspaceFromParts("acme", sw.catalog, []MemberParts{
		{Slug: "billing", StorageSchema: sw.memberSchema("billing"), DB: billing},
		{Slug: "shop", StorageSchema: sw.memberSchema("shop"), DB: shop},
		{Slug: "admin", StorageSchema: sw.memberSchema("admin"), DB: admin},
	}, nil)

	// Before any link run: empty arrays, no link_run.
	m0, text0 := wsCall[HTTPMapPayload](t, w, "", "get_http_links", map[string]any{"mode": "map"})
	if m0.LinkRun != nil || len(m0.Edges) != 0 || !strings.Contains(text0, "no link run yet") {
		t.Fatalf("map before a run: %+v\n%s", m0, text0)
	}

	const gi, pay, cart = "billing|/invoices/{}|GetInvoice", "billing|/pay|Pay", "shop|/cart|Cart"
	ep := func(repo, norm, handler string) storage.HTTPLinkEndpointRow {
		return storage.HTTPLinkEndpointRow{Identity: repo + "|" + norm + "|" + handler, Repo: repo, Language: "go", Methods: []string{"GET"},
			Norm: norm, ShownTemplate: norm, ShownHandler: handler, FilePath: "h.go", Line: 7, FactsCommit: "abc1234"}
	}
	call := func(repo, file string, outcome, ident string, cands ...string) storage.HTTPLinkCallRow {
		c := storage.HTTPLinkCallRow{Repo: repo, FilePath: file, Line: 1, SymbolName: "Fn", Language: "go", Method: "GET", URLExpr: "/x",
			Outcome: outcome, EndpointIdentity: ident, FactsCommit: "f1", DecidedAt: time.Now(), Candidates: cands}
		conf := 1.0
		switch outcome {
		case "matched":
			c.Provenance, c.ConfidenceClass, c.Confidence = "http_rule", "inferred", &conf
		case "model_linked":
			c.Provenance, c.ConfidenceClass, c.Confidence, c.Model, c.ModelDigest = "http_model", "inferred", &conf, "m", "d"
		case "possible":
			c.Provenance, c.ConfidenceClass, c.Confidence, c.Model, c.ModelDigest = "http_model", "ambiguous", &conf, "m", "d"
		case "external":
			c.Provenance, c.ConfidenceClass, c.ExternalHost = "http_rule", "inferred", "api.example.com"
		}
		return c
	}
	set := storage.HTTPLinkSet{
		Endpoints: []storage.HTTPLinkEndpointRow{ep("billing", "/invoices/{}", "GetInvoice"), ep("billing", "/pay", "Pay"), ep("shop", "/cart", "Cart")},
		Calls: []storage.HTTPLinkCallRow{
			call("shop", "a.go", "matched", gi), call("shop", "b.go", "model_linked", gi), call("shop", "c.go", "possible", pay),
			call("shop", "d.go", "external", ""), call("shop", "e.go", "unresolved", "", pay, gi),
			call("admin", "a.go", "matched", gi), call("admin", "b.go", "matched", cart), call("admin", "c.go", "unresolved", "", pay),
			call("billing", "s.go", "matched", pay), call("billing", "x.go", "external", ""),
		},
	}
	sum, _ := json.Marshal(map[string]any{
		"counts":  map[string]int{"matched": 4, "model_linked": 1, "possible": 1, "unresolved": 2, "external": 2},
		"members": map[string]any{"legacy-api": map[string]any{"no_facts": true}}})
	if _, err := sw.catalog.ReplaceHTTPLinks(ctx, set, storage.HTTPLinkRun{StartedAt: time.Now(), CompletedAt: time.Now(),
		Trigger: "index-all", Status: "completed", Summary: sum}); err != nil {
		t.Fatal(err)
	}

	t.Run("dependencies", func(t *testing.T) {
		p, text := wsCall[HTTPDependenciesPayload](t, w, "", "get_http_links", map[string]any{"mode": "dependencies", "repo": "shop"})
		if p.Mode != "dependencies" || p.Repo != "shop" || p.LinkRun == nil || p.LinkRun.Status != "completed" ||
			!reflect.DeepEqual(p.MembersWithoutFacts, []string{"legacy-api"}) {
			t.Fatalf("header: %+v", p)
		}
		if len(p.Endpoints) != 2 || p.Endpoints[0].Endpoint.Identity != gi || len(p.Endpoints[0].Calls) != 2 ||
			p.Endpoints[0].Calls[0].Label != "matched" || p.Endpoints[0].Calls[1].Label != "model_linked" ||
			p.Endpoints[1].Endpoint.Identity != pay || len(p.Endpoints[1].Calls) != 1 || p.Endpoints[1].Calls[0].Label != "possible" {
			t.Errorf("endpoints: %+v", p.Endpoints)
		}
		if len(p.External) != 1 || p.External[0].Host != "api.example.com" || len(p.External[0].Calls) != 1 || p.External[0].Calls[0].Label != "external" {
			t.Errorf("external: %+v", p.External)
		}
		if len(p.Unresolved) != 1 || p.Unresolved[0].Call.File != "e.go" || len(p.Unresolved[0].Candidates) != 2 ||
			p.Unresolved[0].Candidates[0].Identity != pay || p.Unresolved[0].Candidates[1].Identity != gi {
			t.Errorf("unresolved (candidates in rank order): %+v", p.Unresolved)
		}
		if !strings.Contains(text, "shop") || !strings.Contains(text, gi) || !strings.Contains(text, "api.example.com") ||
			!strings.Contains(text, "legacy-api: no HTTP facts, re-index") {
			t.Errorf("text:\n%s", text)
		}
		// A member that calls nothing: empty arrays, not null.
		res := wsRaw(t, w, "", "get_http_links", map[string]any{"mode": "dependencies", "repo": "billing"})
		if s := resultText(res); res.IsError {
			t.Fatal(s)
		}
		b, _ := json.Marshal(res.StructuredContent)
		if !strings.Contains(string(b), `"unresolved":[]`) {
			t.Errorf("unresolved should be []: %s", b)
		}
	})

	t.Run("dependents", func(t *testing.T) {
		p, text := wsCall[HTTPDependentsPayload](t, w, "", "get_http_links", map[string]any{"mode": "dependents", "repo": "billing"})
		want := []HTTPDependentMember{
			{Repo: "admin", Counts: HTTPLinkedCounts{Matched: 1}},
			{Repo: "shop", Counts: HTTPLinkedCounts{Matched: 1, ModelLinked: 1, Possible: 1}}}
		if p.Mode != "dependents" || p.Repo != "billing" || !reflect.DeepEqual(p.Members, want) || p.UnresolvedCandidates != 2 || p.LinkRun == nil {
			t.Errorf("dependents: %+v", p)
		}
		if !strings.Contains(text, "admin") || !strings.Contains(text, "shop") {
			t.Errorf("text:\n%s", text)
		}
		p, _ = wsCall[HTTPDependentsPayload](t, w, "", "get_http_links", map[string]any{"mode": "dependents", "repo": "admin"})
		if p.Members == nil || len(p.Members) != 0 || p.UnresolvedCandidates != 0 {
			t.Errorf("admin has no dependents: %+v", p)
		}
	})

	t.Run("map", func(t *testing.T) {
		p, text := wsCall[HTTPMapPayload](t, w, "", "get_http_links", map[string]any{"mode": "map"})
		wantEdges := []HTTPMapEdge{
			{From: "admin", To: "billing", Counts: HTTPLinkedCounts{Matched: 1}},
			{From: "admin", To: "shop", Counts: HTTPLinkedCounts{Matched: 1}},
			{From: "shop", To: "billing", Counts: HTTPLinkedCounts{Matched: 1, ModelLinked: 1, Possible: 1}}}
		if !reflect.DeepEqual(p.Edges, wantEdges) {
			t.Errorf("edges: %+v", p.Edges)
		}
		if want := []HTTPMapSelf{{Repo: "billing", Counts: HTTPLinkedCounts{Matched: 1}}}; !reflect.DeepEqual(p.Self, want) {
			t.Errorf("self: %+v", p.Self)
		}
		if want := []HTTPMapExternal{{From: "billing", Host: "api.example.com", Calls: 1}, {From: "shop", Host: "api.example.com", Calls: 1}}; !reflect.DeepEqual(p.External, want) {
			t.Errorf("external: %+v", p.External)
		}
		if want := []HTTPMapUnresolved{{Repo: "admin", Calls: 1}, {Repo: "shop", Calls: 1}}; !reflect.DeepEqual(p.Unresolved, want) {
			t.Errorf("unresolved: %+v", p.Unresolved)
		}
		if p.LinkRun == nil || !reflect.DeepEqual(p.MembersWithoutFacts, []string{"legacy-api"}) || !strings.Contains(text, "shop -> billing") {
			t.Errorf("run/text: %+v\n%s", p.LinkRun, text)
		}
	})

	t.Run("errors", func(t *testing.T) {
		for _, args := range []map[string]any{
			{"mode": "dependencies"}, {"mode": "dependents"}, {"mode": "dependencies", "repo": "*"},
			{"mode": "dependents", "repo": "nope"},
		} {
			if res := wsRaw(t, w, "", "get_http_links", args); !res.IsError {
				t.Errorf("%v: want a tool error, got %s", args, resultText(res))
			}
		}
	})

	t.Run("failed latest run", func(t *testing.T) {
		if _, err := sw.catalog.RecordFailedHTTPLinkRun(ctx, storage.HTTPLinkRun{StartedAt: time.Now(), CompletedAt: time.Now(),
			Trigger: "index-links", Summary: json.RawMessage(`{"error":"boom","counts":{"matched":99}}`)}); err != nil {
			t.Fatal(err)
		}
		p, _ := wsCall[HTTPMapPayload](t, w, "", "get_http_links", map[string]any{"mode": "map"})
		if p.LinkRun == nil || p.LinkRun.Status != "failed" || p.LinkRun.Error != "boom" || p.LinkRun.Counts.Matched != 4 || len(p.Edges) != 3 {
			t.Errorf("failed run: %+v", p.LinkRun)
		}
	})

	t.Run("index_status http_links", func(t *testing.T) {
		p, text := wsCall[IndexStatusPayload](t, w, "", "index_status", map[string]any{})
		if p.HTTPLinks == nil || p.HTTPLinks.Status != "failed" || p.HTTPLinks.Counts == nil || p.HTTPLinks.Counts.Matched != 4 {
			t.Errorf("http_links: %+v", p.HTTPLinks)
		}
		if !strings.Contains(text, "http links: run ") || !strings.Contains(text, "failed") {
			t.Errorf("text:\n%s", text)
		}
	})
}

// TestIntegration_HTTPLinksUnmigratedCatalog: a catalog without the c002
// tables still answers index_status (no http_links) and tells get_http_links
// to migrate.
func TestIntegration_HTTPLinksUnmigratedCatalog(t *testing.T) {
	ctx := context.Background()
	sw := newScratchWorkspace(t, "mcp_httpu", 4)
	if _, err := sw.catalog.Pool.Exec(ctx, `DROP TABLE http_link_candidates, http_link_calls, http_link_endpoints, http_link_runs, http_link_decisions`); err != nil {
		t.Fatal(err)
	}
	w := NewWorkspaceFromParts("acme", sw.catalog, nil, nil)
	p, _ := wsCall[IndexStatusPayload](t, w, "", "index_status", map[string]any{})
	if p.HTTPLinks != nil {
		t.Errorf("http_links = %+v", p.HTTPLinks)
	}
	for _, args := range []map[string]any{{"mode": "map"}, {"mode": "callers", "symbol": "X"}} {
		res := wsRaw(t, w, "", "get_http_links", args)
		if txt := resultText(res); !res.IsError || !strings.Contains(txt, "lens migrate --workspace acme") {
			t.Errorf("%v: error=%v %s", args, res.IsError, txt)
		}
	}
}
