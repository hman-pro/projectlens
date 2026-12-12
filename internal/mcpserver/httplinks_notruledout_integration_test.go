//go:build integration

package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hman-pro/projectlens/internal/storage"
)

// notRuledOutWorkspace seeds api (the endpoints), web and zed (the calls) with
// the shapes spec 010 US1 names, plus extraWeb and extraZed opaque calls.
func notRuledOutWorkspace(t *testing.T, extraWeb, extraZed int, summary string) *Workspace {
	t.Helper()
	return notRuledOutWorkspaceWith(t, extraWeb, extraZed, summary, nil)
}

// notRuledOutWorkspaceWith is notRuledOutWorkspace plus extra stored calls
// (given by repo, file, line and placed repo, all opaque GET calls).
func notRuledOutWorkspaceWith(t *testing.T, extraWeb, extraZed int, summary string, placed []storage.HTTPLinkCallRow) *Workspace {
	t.Helper()
	ctx := context.Background()
	sw := newScratchWorkspace(t, "mcp_nro", 4)
	api, web, zed := sw.addMember(t, "api", 2), sw.addMember(t, "web", 2), sw.addMember(t, "zed", 2)
	seedHTTPSymbol(t, ctx, api, "GetItem", "scip-get-item")
	for _, slug := range []string{"api", "web", "zed"} {
		if _, err := sw.catalog.UpsertRepoSeen(ctx, slug, "/repos/"+slug, sw.memberSchema(slug)); err != nil {
			t.Fatal(err)
		}
	}
	const item, reviews = "api|/items/{}|GetItem", "api|/items/{}/reviews|Reviews"
	ep := func(ident, norm, tmpl, handler, scip string) storage.HTTPLinkEndpointRow {
		return storage.HTTPLinkEndpointRow{Identity: ident, Repo: "api", Language: "go", Methods: []string{"GET"}, Norm: norm,
			Template: tmpl, ShownTemplate: tmpl, ShownHandler: handler, HandlerScip: scip, FilePath: "ctl.go", Line: 7, FactsCommit: "abc"}
	}
	call := func(repo, file string, line int, method, outcome, state, pattern, ident string, cands ...string) storage.HTTPLinkCallRow {
		c := storage.HTTPLinkCallRow{Repo: repo, FilePath: file, Line: line, SymbolName: "fetch", Language: "python",
			Method: method, URLExpr: "url", Outcome: outcome, EndpointIdentity: ident, FactsCommit: "f1", DecidedAt: time.Now(),
			Candidates: cands, PathState: state, PathPatterns: []string{pattern}}
		switch outcome {
		case "matched":
			c.Provenance, c.ConfidenceClass = "http_rule", "inferred"
		case "possible", "model_linked":
			c.Provenance, c.ConfidenceClass = "http_model", "ambiguous"
		case "external":
			c.ExternalHost, c.Provenance, c.ConfidenceClass = "x.example.com", "http_rule", "inferred"
		}
		return c
	}
	set := storage.HTTPLinkSet{
		Endpoints: []storage.HTTPLinkEndpointRow{
			ep(item, "/items/{}", "/items/{id}", "GetItem", "scip-get-item"),
			ep(reviews, "/items/{}/reviews", "/items/{id}/reviews", "Reviews", ""),
		},
		Calls: []storage.HTTPLinkCallRow{
			call("web", "linked.py", 1, "GET", "matched", "resolved", "", item),
			call("web", "opaque.py", 2, "GET", "unresolved", "unresolved", "*", "", reviews),
			call("web", "shared.py", 3, "GET", "unresolved", "partial", "*/items/*", "", reviews),
			call("web", "contradict.py", 4, "GET", "unresolved", "partial", "*/orders/refunds", "", reviews),
			call("web", "post.py", 5, "POST", "unresolved", "unresolved", "*", "", reviews),
			call("web", "ext.py", 6, "GET", "external", "unresolved", "*", ""),
			call("web", "listed.py", 7, "GET", "unresolved", "unresolved", "*", "", item, reviews),
			call("zed", "elsewhere.py", 8, "GET", "possible", "partial", "*/items/*/reviews", reviews, reviews, item),
			call("web", "rule.py", 9, "GET", "matched", "resolved", "", reviews),
		},
	}
	set.Calls = append(set.Calls, placed...)
	for i := 0; i < extraWeb+extraZed; i++ {
		repo := "web"
		if i >= extraWeb {
			repo = "zed"
		}
		set.Calls = append(set.Calls, call(repo, fmt.Sprintf("x%03d.py", i), i+1, "GET", "unresolved", "unresolved", "*", "", reviews))
	}
	if _, err := sw.catalog.ReplaceHTTPLinks(ctx, set, storage.HTTPLinkRun{StartedAt: time.Now(), CompletedAt: time.Now(),
		Trigger: "index-all", Status: "completed", Summary: json.RawMessage(summary)}); err != nil {
		t.Fatal(err)
	}
	return NewWorkspaceFromParts("acme", sw.catalog, []MemberParts{
		{Slug: "api", StorageSchema: sw.memberSchema("api"), DB: api},
		{Slug: "web", StorageSchema: sw.memberSchema("web"), DB: web},
		{Slug: "zed", StorageSchema: sw.memberSchema("zed"), DB: zed},
	}, nil)
}

const nroSummary = `{"members":{"api":{"facts_commit":"abc","path_sources":true,"value_sets":true},"web":{"facts_commit":"f1","path_sources":true,"value_sets":true},
	"zed":{"facts_commit":"f1","path_sources":false}}}`

func fileList(cs []HTTPCaller) []string {
	var out []string
	for _, c := range cs {
		out = append(out, c.File)
	}
	return out
}

func TestIntegration_CallersNotRuledOut(t *testing.T) {
	w := notRuledOutWorkspace(t, 0, 0, nroSummary)
	p, text := wsCall[HTTPCallersPayload](t, w, "", "get_http_links", map[string]any{"mode": "callers", "symbol": "GetItem"})
	// shared.py and elsewhere.py share the literal "items" (web before zed);
	// opaque.py shares none. elsewhere.py is a model link elsewhere that lists
	// this endpoint.
	if got := fileList(p.NotRuledOut); !slices.Equal(got, []string{"shared.py", "elsewhere.py", "opaque.py"}) {
		t.Fatalf("order = %v, want shared literals descending, then repo, file", got)
	}
	if p.NotRuledOutTotal != 3 || p.NotRuledOutCapped || !reflect.DeepEqual(p.NotRuledOutByMember, map[string]int{"web": 2, "zed": 1}) {
		t.Errorf("total %d capped %v by member %v", p.NotRuledOutTotal, p.NotRuledOutCapped, p.NotRuledOutByMember)
	}
	last := p.NotRuledOut[1]
	if last.Label != "possible" || last.Endpoint != "api|/items/{}/reviews|Reviews" {
		t.Errorf("model link elsewhere = label %q endpoint %q, want its current outcome and target", last.Label, last.Endpoint)
	}
	if first := p.NotRuledOut[0]; first.Label != "unresolved" || first.Endpoint != "" {
		t.Errorf("unlinked call = label %q endpoint %q", first.Label, first.Endpoint)
	}
	// A call appears in exactly one part.
	seen := map[string]string{}
	add := func(part string, cs []HTTPCaller) {
		for _, c := range cs {
			if prev, ok := seen[c.File]; ok {
				t.Errorf("%s is in %s and %s", c.File, prev, part)
			}
			seen[c.File] = part
		}
	}
	add("matched", p.Callers.Matched)
	add("unresolved", p.Unresolved)
	add("not_ruled_out", p.NotRuledOut)
	if seen["listed.py"] != "unresolved" || seen["linked.py"] != "matched" {
		t.Errorf("listed.py in %q, linked.py in %q", seen["listed.py"], seen["linked.py"])
	}
	for _, f := range []string{"contradict.py", "post.py", "ext.py", "rule.py"} {
		if part, ok := seen[f]; ok {
			t.Errorf("%s is in %s, want ruled out", f, part)
		}
	}
	if p.HostMapDeclared || !slices.Equal(p.MembersWithoutPathState, []string{"zed"}) {
		t.Errorf("host_map_declared %v members_without_path_state %v", p.HostMapDeclared, p.MembersWithoutPathState)
	}
	if !slices.Equal(p.MembersWithoutValueSets, []string{"zed"}) {
		t.Errorf("members_without_value_sets %v, want [zed]", p.MembersWithoutValueSets)
	}
	for _, s := range []string{"Cannot be ruled out (3: web 2, zed 1):", "This answer is not closed: 3 calls", "No host map is declared",
		"zed/elsewhere.py:8", "-> possible api|/items/{}/reviews|Reviews", "zed: re-index for path sources"} {
		if !strings.Contains(text, s) {
			t.Errorf("text lacks %q:\n%s", s, text)
		}
	}

	// The reviews endpoint: opaque.py lists it as a candidate, so it is in
	// unresolved there, and the item-linked call is not its caller.
	r, _ := wsCall[HTTPCallersPayload](t, w, "", "get_http_links", map[string]any{"mode": "callers", "repo": "api", "route": "/items/{id}/reviews", "method": "GET"})
	if r.Endpoint == nil || r.Endpoint.Identity != "api|/items/{}/reviews|Reviews" {
		t.Fatalf("reviews endpoint = %+v", r.Endpoint)
	}
	if r.NotRuledOutTotal != 0 || len(r.NotRuledOut) != 0 {
		t.Errorf("reviews not_ruled_out = %v, want none (every open call lists it or is ruled out)", fileList(r.NotRuledOut))
	}
	if got := fileList(r.Callers.Possible); !slices.Equal(got, []string{"elsewhere.py"}) {
		t.Errorf("reviews possible callers = %v, want elsewhere.py", got)
	}
}

func TestIntegration_CallersNotRuledOutCap(t *testing.T) {
	w := notRuledOutWorkspace(t, 55, 10, nroSummary)
	args := func(extra map[string]any) map[string]any {
		m := map[string]any{"mode": "callers", "symbol": "GetItem"}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}
	p, text := wsCall[HTTPCallersPayload](t, w, "", "get_http_links", args(nil))
	// 65 opaque calls plus shared.py, opaque.py and elsewhere.py.
	if p.NotRuledOutTotal != 68 || len(p.NotRuledOut) != 50 || !p.NotRuledOutCapped ||
		p.NotRuledOutByMember["web"] != 57 || p.NotRuledOutByMember["zed"] != 11 {
		t.Errorf("total %d listed %d capped %v by member %v", p.NotRuledOutTotal, len(p.NotRuledOut), p.NotRuledOutCapped, p.NotRuledOutByMember)
	}
	if !strings.Contains(text, "Cannot be ruled out (68: web 57, zed 11; showing 50):") {
		t.Errorf("text header:\n%s", text)
	}
	n, _ := wsCall[HTTPCallersPayload](t, w, "", "get_http_links", args(map[string]any{"unresolved_repo": "zed"}))
	if n.NotRuledOutTotal != 11 || len(n.NotRuledOut) != 11 || n.NotRuledOutCapped || !reflect.DeepEqual(n.NotRuledOutByMember, map[string]int{"zed": 11}) {
		t.Errorf("zed: total %d listed %d capped %v by member %v", n.NotRuledOutTotal, len(n.NotRuledOut), n.NotRuledOutCapped, n.NotRuledOutByMember)
	}
	all, _ := wsCall[HTTPCallersPayload](t, w, "", "get_http_links", args(map[string]any{"unresolved_repo": "*"}))
	if all.NotRuledOutTotal != 68 || len(all.NotRuledOut) != 68 || all.NotRuledOutCapped {
		t.Errorf("*: total %d listed %d capped %v, want the cap lifted for every member", all.NotRuledOutTotal, len(all.NotRuledOut), all.NotRuledOutCapped)
	}
	m, _ := wsCall[HTTPCallersPayload](t, w, "", "get_http_links", args(map[string]any{"unresolved_repo": "web"}))
	if m.NotRuledOutTotal != 57 || len(m.NotRuledOut) != 57 || m.NotRuledOutCapped {
		t.Errorf("web: total %d listed %d capped %v, want the cap lifted", m.NotRuledOutTotal, len(m.NotRuledOut), m.NotRuledOutCapped)
	}
}

func TestIntegration_SymbolContextNotRuledOut(t *testing.T) {
	w := notRuledOutWorkspace(t, 0, 0, nroSummary)
	p, _ := wsCall[SymbolContextPayload](t, w, "", "get_symbol_context", map[string]any{"name": "GetItem", "repo": "api"})
	if p.HTTP == nil || len(p.HTTP.Serves) != 1 || p.HTTP.Serves[0].Counts.NotRuledOut != 3 {
		t.Fatalf("serves = %+v, want counts.not_ruled_out 3", p.HTTP)
	}
	raw, _ := json.Marshal(p.HTTP.Serves[0].Counts)
	if !strings.Contains(string(raw), `"not_ruled_out":3`) {
		t.Errorf("counts json = %s", raw)
	}
}

// TestIntegration_CallersHostMapPlacement (T029, T030): a call the host map
// placed in another member is ruled out for this member's endpoint, one placed
// in this member stays; host_map_declared follows the latest run's summary.
func TestIntegration_CallersHostMapPlacement(t *testing.T) {
	open := func(file, placed string, line int) storage.HTTPLinkCallRow {
		return storage.HTTPLinkCallRow{Repo: "web", FilePath: file, Line: line, SymbolName: "fetch", Language: "python", Method: "GET",
			URLExpr: "url", Outcome: "unresolved", FactsCommit: "f1", DecidedAt: time.Now(),
			PathState: "unresolved", PathPatterns: []string{"*"}, PlacedRepo: placed}
	}
	placed := []storage.HTTPLinkCallRow{open("placed_api.py", "api", 20), open("placed_zed.py", "zed", 21)}
	summary := `{"host_map":{"declared":true,"entries":2},"members":{"api":{"facts_commit":"abc","path_sources":true},"web":{"facts_commit":"f1","path_sources":true},
		"zed":{"facts_commit":"f1","path_sources":false}}}`
	w := notRuledOutWorkspaceWith(t, 0, 0, summary, placed)
	p, text := wsCall[HTTPCallersPayload](t, w, "", "get_http_links", map[string]any{"mode": "callers", "symbol": "GetItem"})
	got := fileList(p.NotRuledOut)
	if !slices.Contains(got, "placed_api.py") || slices.Contains(got, "placed_zed.py") {
		t.Errorf("not_ruled_out = %v, want the call placed in api and not the one placed in zed", got)
	}
	if !p.HostMapDeclared {
		t.Error("host_map_declared = false, want true from the run summary")
	}
	if strings.Contains(text, "No host map is declared") {
		t.Errorf("text keeps the no-host-map hint:\n%s", text)
	}
	// Without a host_map in the summary the answer says so.
	w = notRuledOutWorkspaceWith(t, 0, 0, nroSummary, placed)
	p, _ = wsCall[HTTPCallersPayload](t, w, "", "get_http_links", map[string]any{"mode": "callers", "symbol": "GetItem"})
	if p.HostMapDeclared {
		t.Error("host_map_declared = true with no host map in the summary")
	}
}
