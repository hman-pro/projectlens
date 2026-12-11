//go:build smoke

package smoketest

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	"gopkg.in/yaml.v3"

	"github.com/hman-pro/projectlens/internal/mcpserver"
	"github.com/hman-pro/projectlens/internal/workspace"
)

// linksExpect is testdata/http-workspace/links-expect.yaml.
type linksExpect struct {
	Model []struct {
		Match  string  `yaml:"match"`
		Choose string  `yaml:"choose"`
		Prob   float64 `yaml:"prob"`
	} `yaml:"model"`
	Calls []struct {
		Caller   string `yaml:"caller"`
		Outcome  string `yaml:"outcome"`
		Endpoint string `yaml:"endpoint"`
		Host     string `yaml:"host"`
	} `yaml:"calls"`
}

// cliLinkSummary mirrors `lens index-links --json` (contracts/cli.md).
type cliLinkSummary struct {
	Workspace string `json:"workspace"`
	RunID     int64  `json:"run_id"`
	Trigger   string `json:"trigger"`
	Counts    struct {
		Matched     int `json:"matched"`
		ModelLinked int `json:"model_linked"`
		Possible    int `json:"possible"`
		Unresolved  int `json:"unresolved"`
		External    int `json:"external"`
	} `json:"counts"`
	Decisions struct {
		Sent   int `json:"sent"`
		Reused int `json:"reused"`
		Errors int `json:"errors"`
	} `json:"decisions"`
	Model struct {
		Name      string   `json:"name"`
		Digest    string   `json:"digest"`
		Enabled   bool     `json:"enabled"`
		Available bool     `json:"available"`
		Reason    string   `json:"reason"`
		Cutoff    *float64 `json:"cutoff"`
	} `json:"model"`
	HostMap struct {
		Declared bool `json:"declared"`
		Entries  int  `json:"entries"`
	} `json:"host_map"`
	Redaction struct {
		ConfigDropped int `json:"config_dropped"`
		Stripped      int `json:"stripped"`
		Masked        int `json:"masked"`
	} `json:"redaction"`
	Members    map[string]map[string]any `json:"members"`
	DurationMS int64                     `json:"duration_ms"`
}

// observedCall is what the MCP dependencies answers say about one call.
type observedCall struct {
	label, endpoint, host, note string
}

// writeLinksConfig sets the workspace config's http_links.decider block.
func writeLinksConfig(t *testing.T, path, endpoint string, enabled bool) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	if err := yaml.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	cfg["http_links"] = map[string]any{"decider": map[string]any{
		"enabled": enabled, "endpoint": endpoint, "model": FakeNimbleModel, "timeout_seconds": 30,
	}}
	out, err := yaml.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, out, 0o644); err != nil {
		t.Fatal(err)
	}
}

// callID is member:file:line of an HTTP caller.
func callID(c mcpserver.HTTPCaller) string { return fmt.Sprintf("%s:%s:%d", c.Repo, c.File, c.Line) }

// endpointID is member:file:line of an HTTP endpoint (the fixture's naming).
func endpointID(e mcpserver.HTTPEndpoint) string {
	return fmt.Sprintf("%s:%s:%d", e.Repo, e.File, e.Line)
}

func callIDs(cs []mcpserver.HTTPCaller) []string {
	var out []string
	for _, c := range cs {
		out = append(out, callID(c))
	}
	sort.Strings(out)
	return out
}

// TestSmoke_HTTPLinks indexes the HTTP fixture workspace with the real
// binaries against the stand-in model, runs the link step and checks the CLI
// and MCP answers (spec 009 SC-001, SC-003 to SC-007, US2 scenario 7, US4).
func TestSmoke_HTTPLinks(t *testing.T) {
	ollama := NewFakeOllama(1024)
	defer ollama.Close()
	db := freshDatabase(t)

	src := filepath.Join(repoRoot(t), "testdata", "http-workspace")
	var expect linksExpect
	rawExpect, err := os.ReadFile(filepath.Join(src, "links-expect.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal(rawExpect, &expect); err != nil {
		t.Fatalf("parse links-expect.yaml: %v", err)
	}
	if len(expect.Calls) != 24 || len(expect.Model) == 0 {
		t.Fatalf("links-expect.yaml: %d calls and %d model rules, want 24 and at least 1", len(expect.Calls), len(expect.Model))
	}
	for _, m := range expect.Model {
		ollama.SetChoice(m.Match, m.Choose, m.Prob)
	}
	wantCounts := map[string]int{}
	for _, c := range expect.Calls {
		wantCounts[c.Outcome]++
	}

	root := t.TempDir()
	var repos []any
	for _, slug := range []string{"catalog-api", "billing-api", "storefront"} {
		dir := filepath.Join(root, slug)
		makeRepo(t, dir, readTree(t, filepath.Join(src, slug)))
		repos = append(repos, map[string]any{"slug": slug, "path": dir})
	}
	// An untracked config file is never read.
	if err := os.WriteFile(filepath.Join(root, "storefront", "untracked.yaml"),
		[]byte("hidden:\n  url: http://hidden-host:9999/never\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := writeConfig(t, ollama.URL)
	writeLinksConfig(t, cfg, ollama.URL, true)
	reg := writeRegistry(t, t.TempDir(), map[string]any{
		"workspaces": []any{map[string]any{"slug": "http-demo", "config_path": cfg, "repos": repos}},
	})
	env := smokeEnv(ollama.URL, db, reg)
	lens := func(args ...string) []string { return append(args, "--registry", reg, "--db", db) }

	// Everything the test sees on a command's streams or an MCP answer is kept
	// for the privacy scan (SC-006).
	var capMu sync.Mutex
	captured := map[string]string{}
	capture := func(what, text string) {
		capMu.Lock()
		defer capMu.Unlock()
		captured[fmt.Sprintf("%03d %s", len(captured), what)] = text
	}
	run := func(args ...string) (string, string, int) {
		stdout, stderr, code := runLensCode(t, env, lens(args...)...)
		capture("lens "+strings.Join(args, " ")+" stdout", stdout)
		capture("lens "+strings.Join(args, " ")+" stderr", stderr)
		return stdout, stderr, code
	}
	mustRun := func(args ...string) (string, string) {
		t.Helper()
		stdout, stderr, code := run(args...)
		if code != 0 {
			t.Fatalf("lens %s: exit %d\nstdout:\n%s\nstderr:\n%s", strings.Join(args, " "), code, stdout, stderr)
		}
		return stdout, stderr
	}
	linksJSON := func(args ...string) cliLinkSummary {
		t.Helper()
		stdout, _ := mustRun(append([]string{"index-links", "--json"}, args...)...)
		var s cliLinkSummary
		dec := json.NewDecoder(strings.NewReader(stdout))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&s); err != nil {
			t.Fatalf("decode index-links --json: %v\n%s", err, stdout)
		}
		return s
	}

	catalog := workspace.CatalogSchemaName("http-demo")
	memberSchema := func(slug string) string { return workspace.MemberSchemaName("http-demo", slug) }
	// lastSummary is the stored summary of the latest link run, the same object
	// `index-links --json` prints (contracts/cli.md).
	lastSummary := func() cliLinkSummary {
		t.Helper()
		rows := queryStrings(t, db, "SELECT summary::text FROM "+table(catalog, "http_link_runs")+" ORDER BY id DESC LIMIT 1")
		if len(rows) != 1 {
			t.Fatalf("http_link_runs has %d rows, want at least one", len(rows))
		}
		var s cliLinkSummary
		if err := json.Unmarshal([]byte(rows[0]), &s); err != nil {
			t.Fatalf("decode stored summary: %v\n%s", err, rows[0])
		}
		return s
	}

	// SC-001 set-up: bootstrap indexes every member, then runs the link step.
	_, bootErr := mustRun("bootstrap")
	if !strings.Contains(bootErr, "http links:") {
		t.Fatalf("bootstrap stderr lacks the http links line:\n%s", bootErr)
	}
	asked := ollama.Calls("/v1/systemone")
	if asked == 0 {
		t.Fatalf("bootstrap sent no model request; stderr:\n%s", bootErr)
	}

	base := startMCP(t, reg, env)
	ws := mcpClient(t, base+"/http-demo/mcp")
	dependencies := func(repo string) mcpserver.HTTPDependenciesPayload {
		t.Helper()
		p := callTool[mcpserver.HTTPDependenciesPayload](t, ws, "get_http_links", map[string]any{"mode": "dependencies", "repo": repo})
		b, _ := json.Marshal(p)
		capture("get_http_links dependencies "+repo, string(b))
		return p
	}
	callers := func(args map[string]any) mcpserver.HTTPCallersPayload {
		t.Helper()
		args["mode"] = "callers"
		p := callTool[mcpserver.HTTPCallersPayload](t, ws, "get_http_links", args)
		b, _ := json.Marshal(p)
		capture(fmt.Sprintf("get_http_links callers %v", args), string(b))
		return p
	}
	// observe lists every call of the workspace as the dependencies answers
	// show it, keyed member:file:line.
	observe := func() map[string]observedCall {
		t.Helper()
		out := map[string]observedCall{}
		for _, repo := range []string{"catalog-api", "billing-api", "storefront"} {
			p := dependencies(repo)
			for _, e := range p.Endpoints {
				for _, c := range e.Calls {
					if c.Endpoint != e.Endpoint.Identity {
						t.Errorf("call %s lists endpoint %q under %q", callID(c), c.Endpoint, e.Endpoint.Identity)
					}
					out[callID(c)] = observedCall{label: c.Label, endpoint: endpointID(e.Endpoint), note: c.ModelNote}
				}
			}
			for _, x := range p.External {
				for _, c := range x.Calls {
					out[callID(c)] = observedCall{label: c.Label, host: x.Host, note: c.ModelNote}
				}
			}
			for _, u := range p.Unresolved {
				out[callID(u.Call)] = observedCall{label: u.Call.Label, note: u.Call.ModelNote}
			}
		}
		return out
	}

	var firstSummary cliLinkSummary

	t.Run("SC-001 outcomes", func(t *testing.T) {
		s := linksJSON()
		firstSummary = s
		got := map[string]int{"matched": s.Counts.Matched, "model_linked": s.Counts.ModelLinked, "possible": s.Counts.Possible,
			"unresolved": s.Counts.Unresolved, "external": s.Counts.External}
		for _, l := range []string{"matched", "model_linked", "possible", "unresolved", "external"} {
			if got[l] != wantCounts[l] {
				t.Errorf("counts[%s] = %d, want %d (all %v)", l, got[l], wantCounts[l], got)
			}
		}
		if s.Workspace != "http-demo" || s.Trigger != "index-links" || s.RunID == 0 {
			t.Errorf("summary workspace %q trigger %q run %d", s.Workspace, s.Trigger, s.RunID)
		}
		if !s.Model.Enabled || !s.Model.Available || s.Model.Name != FakeNimbleModel || !strings.Contains(s.Model.Digest, FakeNimbleDigest) || s.Model.Cutoff != nil {
			t.Errorf("model = %+v, want nimble:9b enabled and available, digest %s, no cutoff", s.Model, FakeNimbleDigest)
		}
		// The bootstrap run asked the model; this run reuses every decision.
		if s.Decisions.Sent != 0 || s.Decisions.Reused != asked || s.Decisions.Errors != 0 {
			t.Errorf("decisions = %+v, want 0 sent, %d reused, 0 errors (the bootstrap run asked %d)", s.Decisions, asked, asked)
		}
		if _, ok := s.Members["storefront"]["facts_commit"]; !ok || len(s.Members) != 3 {
			t.Errorf("members = %v, want facts_commit for all three", s.Members)
		}

		seen := observe()
		for _, c := range expect.Calls {
			o, ok := seen[c.Caller]
			if !ok {
				t.Errorf("call %s: not in any dependencies answer", c.Caller)
				continue
			}
			if o.label != c.Outcome || o.endpoint != c.Endpoint || o.host != c.Host {
				t.Errorf("call %s: label %q endpoint %q host %q, want %q %q %q", c.Caller, o.label, o.endpoint, o.host, c.Outcome, c.Endpoint, c.Host)
			}
		}
		if len(seen) != len(expect.Calls) {
			t.Errorf("dependencies answers show %d calls, want %d: %v", len(seen), len(expect.Calls), seen)
		}
		is := callTool[mcpserver.IndexStatusPayload](t, ws, "index_status", nil)
		if is.HTTPLinks == nil || is.HTTPLinks.Status != "completed" || is.HTTPLinks.Counts == nil || is.HTTPLinks.Counts.Matched != wantCounts["matched"] {
			t.Errorf("index_status.http_links = %+v, want a completed run with %d matched", is.HTTPLinks, wantCounts["matched"])
		}
		st := lensJSON[map[string]any](t, env, lens("status", "--json")...)
		if hl, ok := st["http_links"].(map[string]any); !ok || hl["status"] != "completed" {
			t.Errorf("lens status --json http_links = %v, want a completed run", st["http_links"])
		}
	})

	var getItem mcpserver.HTTPEndpoint
	t.Run("callers", func(t *testing.T) {
		p := callers(map[string]any{"repo": "catalog-api", "method": "GET", "route": "/items/42"})
		if p.Endpoint == nil || p.Ambiguous || endpointID(*p.Endpoint) != "catalog-api:main.go:10" {
			t.Fatalf("callers /items/42 = endpoint %+v ambiguous %v, want the template endpoint catalog-api:main.go:10", p.Endpoint, p.Ambiguous)
		}
		getItem = *p.Endpoint
		if p.Endpoint.Route != "/items/{id}" || !slices.Equal(p.Endpoint.Methods, []string{"GET"}) {
			t.Errorf("endpoint route %q methods %v, want /items/{id} GET", p.Endpoint.Route, p.Endpoint.Methods)
		}
		wantMatched := []string{"catalog-api:selfcheck.go:7", "storefront:shop/catalog_client.py:13"}
		if got := callIDs(p.Callers.Matched); !slices.Equal(got, wantMatched) {
			t.Errorf("matched callers = %v, want %v", got, wantMatched)
		}
		if len(p.Callers.ModelLinked) != 0 {
			t.Errorf("model_linked callers = %v, want none (no cutoff for the stand-in's digest)", callIDs(p.Callers.ModelLinked))
		}
		if got := callIDs(p.Callers.Possible); !slices.Equal(got, []string{"storefront:shop/catalog_client.py:9"}) {
			t.Fatalf("possible callers = %v, want the wrapper-chain call", got)
		}
		pc := p.Callers.Possible[0]
		if pc.Provenance != "http_model" || pc.ConfidenceClass != "ambiguous" || pc.Model != FakeNimbleModel ||
			!strings.Contains(pc.ModelDigest, FakeNimbleDigest) || pc.Evidence == "" ||
			pc.Confidence == nil || math.Abs(*pc.Confidence-0.95) > 0.01 || pc.Endpoint != getItem.Identity {
			t.Errorf("possible caller = %+v, want http_model, ambiguous, model %s with its digest, evidence, confidence 0.95, endpoint %s", pc, FakeNimbleModel, getItem.Identity)
		}
		for _, mc := range p.Callers.Matched {
			if mc.Provenance != "http_rule" || mc.ConfidenceClass != "inferred" || mc.Model != "" || mc.Endpoint != getItem.Identity {
				t.Errorf("matched caller %s = %+v, want http_rule, inferred, no model, endpoint %s", callID(mc), mc, getItem.Identity)
			}
		}
		if p.LinkRun == nil || p.LinkRun.Status != "completed" || len(p.MembersWithoutFacts) != 0 {
			t.Errorf("link_run %+v members_without_facts %v", p.LinkRun, p.MembersWithoutFacts)
		}

		// By handler: a name, and the SCIP id read from the member's symbols table.
		byName := callers(map[string]any{"repo": "catalog-api", "symbol": "getItem"})
		if byName.Endpoint == nil || byName.Endpoint.Identity != getItem.Identity {
			t.Errorf("callers by handler name = %+v, want %s", byName.Endpoint, getItem.Identity)
		}
		scip := queryStrings(t, db, "SELECT scip_symbol FROM "+table(memberSchema("catalog-api"), "symbols")+" WHERE name = 'getItem' AND scip_symbol IS NOT NULL")
		if len(scip) != 1 {
			t.Fatalf("symbols table has %d getItem rows, want 1", len(scip))
		}
		byScip := callers(map[string]any{"repo": "catalog-api", "symbol": scip[0]})
		if byScip.Endpoint == nil || byScip.Endpoint.Identity != getItem.Identity || byScip.Endpoint.ScipSymbol != scip[0] {
			t.Errorf("callers by SCIP id %q = %+v, want %s with that handler id", scip[0], byScip.Endpoint, getItem.Identity)
		}
		if got := callIDs(byScip.Callers.Matched); !slices.Equal(got, wantMatched) {
			t.Errorf("callers by SCIP id matched = %v, want %v", got, wantMatched)
		}
		nf := callers(map[string]any{"repo": "catalog-api", "method": "GET", "route": "/nowhere/at/all"})
		if !nf.NotFound || nf.Endpoint != nil {
			t.Errorf("unknown route = %+v, want not_found", nf)
		}
	})

	// Spec 010 US1: the cannot-be-ruled-out part of GET /items/{id}. The field
	// and parameter callers have opaque paths and their shortlists (filled by
	// the bulk routes) do not hold it; the contradict caller's literal path
	// cannot reach it; the item-reviews call is linked possible to the reviews
	// route and lists it among its candidates. The local caller's path is a
	// closed set (*/bulk, spec 011) that cannot reach it either.
	t.Run("not ruled out", func(t *testing.T) {
		p := callers(map[string]any{"repo": "catalog-api", "method": "GET", "route": "/items/42"})
		const dyn = "storefront:shop/dynamic_client.py:"
		want := []string{dyn + "22", dyn + "26", dyn + "9"}
		if got := callIDs(p.NotRuledOut); !slices.Equal(got, want) {
			t.Fatalf("not_ruled_out = %v, want the field, parameter and item-reviews calls %v", got, want)
		}
		if p.NotRuledOutTotal != 3 || p.NotRuledOutCapped || !reflect.DeepEqual(p.NotRuledOutByMember, map[string]int{"storefront": 3}) || p.HostMapDeclared {
			t.Errorf("total %d capped %v by member %v host map %v", p.NotRuledOutTotal, p.NotRuledOutCapped, p.NotRuledOutByMember, p.HostMapDeclared)
		}
		for _, c := range p.NotRuledOut {
			switch callID(c) {
			case dyn + "22":
				if c.PathState != "partial" {
					t.Errorf("item-reviews path state = %q, want partial", c.PathState)
				}
				if c.Label != "possible" || c.Endpoint == getItem.Identity || c.Endpoint == "" || c.Symbol != "item_reviews" || c.Line != 22 {
					t.Errorf("item-reviews = %+v, want its current link (possible, reviews route)", c)
				}
			default:
				if c.Label != "unresolved" || c.Endpoint != "" {
					t.Errorf("%s = label %q endpoint %q, want unresolved and unlinked", callID(c), c.Label, c.Endpoint)
				}
			}
		}
		for _, c := range p.NotRuledOut {
			if callID(c) == dyn+"26" && (c.Label != "unresolved" || c.Endpoint != "") {
				t.Errorf("parameter caller = %+v, want unresolved and unlinked", c)
			}
		}
		// Spec 010 US2: each caller says why its path is open (the local
		// caller :18 is several now and not listed here).
		wantPath := map[string][3]string{
			dyn + "9":  {"partial", "field", "url"},
			dyn + "26": {"partial", "parameter", "base"},
		}
		for _, c := range p.NotRuledOut {
			if w, ok := wantPath[callID(c)]; ok {
				if got := [3]string{c.PathState, c.PathSource, c.PathSourceName}; got != w {
					t.Errorf("%s path = %v, want %v", callID(c), got, w)
				}
				delete(wantPath, callID(c))
			}
		}
		if len(wantPath) != 0 {
			t.Errorf("callers without a path-source check: %v", wantPath)
		}
		if len(p.Callers.Matched) == 0 {
			t.Error("no matched caller to check for a resolved path")
		}
		for _, c := range p.Callers.Matched {
			if c.PathState != "resolved" || c.PathSource != "" || c.PathSourceName != "" {
				t.Errorf("matched caller %s path = %q %q %q, want resolved with no source", callID(c), c.PathState, c.PathSource, c.PathSourceName)
			}
		}
		// The wrapper-chain call (a parameter its callers pass) is linked possible
		// to this endpoint: it is in callers.possible only.
		const wrapper = "storefront:shop/catalog_client.py:9"
		inPart := map[string]int{}
		for part, cs := range map[string][]mcpserver.HTTPCaller{"matched": p.Callers.Matched, "model_linked": p.Callers.ModelLinked,
			"possible": p.Callers.Possible, "unresolved": p.Unresolved, "not_ruled_out": p.NotRuledOut} {
			for _, c := range cs {
				if callID(c) == wrapper {
					inPart[part]++
				}
			}
		}
		if !reflect.DeepEqual(inPart, map[string]int{"possible": 1}) {
			t.Errorf("wrapper-chain call parts = %v, want once in possible", inPart)
		}
		for _, c := range p.Unresolved {
			if strings.Contains(callID(c), "dynamic_client.py:13") {
				t.Errorf("the contradict call is in the unresolved part")
			}
		}
		if len(p.MembersWithoutPathState) != 0 {
			t.Errorf("members_without_path_state = %v, want none", p.MembersWithoutPathState)
		}
		// The contradict call (a literal /orders/bulk/refunds tail) cannot reach
		// GET /items/{id}, but the bulk routes it can reach list it: its path is
		// partial there.
		bulk := callers(map[string]any{"repo": "catalog-api", "method": "GET", "route": "/bulk/1/n01"})
		var contradict *mcpserver.HTTPCaller
		for i, c := range bulk.Unresolved {
			if callID(c) == dyn+"13" {
				contradict = &bulk.Unresolved[i]
			}
		}
		if contradict == nil || contradict.PathState != "partial" {
			t.Errorf("contradict call in the bulk route answer = %+v, want it listed with path state partial", contradict)
		}
		out := callTool[mcpserver.HTTPCallersPayload](t, ws, "get_http_links", map[string]any{"mode": "callers", "repo": "catalog-api", "method": "GET", "route": "/items/42", "unresolved_repo": "storefront"})
		if out.NotRuledOutTotal != 3 || len(out.NotRuledOut) != 3 {
			t.Errorf("unresolved_repo storefront: total %d listed %d", out.NotRuledOutTotal, len(out.NotRuledOut))
		}
	})

	// Spec 011 US1: value_sets.py and StockClient.cs hold the shapes whose path
	// is a closed set; each site's values reach GET /api/reports/{id} (Python),
	// GET /items/{id} (C#) or nothing. A site whose values reach an endpoint is
	// listed for it; one that reaches nothing is in unresolved when the endpoint
	// is on its shortlist (read from http_link_candidates, a call is in one
	// part) and counted as not_fit, listed with not_fit_repo, otherwise.
	// This subtest must run before "US4 host map": the map places calls and
	// changes every answer.
	t.Run("not fit", func(t *testing.T) {
		closed := queryStrings(t, db, "SELECT count(*)::text FROM "+table(catalog, "http_link_calls")+
			" WHERE file_path = 'shop/value_sets.py' AND path_values > 0")
		if closed[0] == "0" {
			t.Fatal("no value_sets.py call has a closed value set: the indexer records none")
		}
		const vs, cs = "storefront:shop/value_sets.py:", "billing-api:Clients/StockClient.cs:"
		// Per site, the values' reach: py sites 49 and 53 are one-value call sites
		// (reports, archive); cs 33 and 38 are direct calls with one value each.
		reports := []string{vs + "10", vs + "21", vs + "29", vs + "49", vs + "61"}
		items := []string{cs + "23", cs + "33"}
		all := []string{vs + "10", vs + "21", vs + "29", vs + "49", vs + "53", vs + "61", cs + "23", cs + "33", cs + "38"}
		listed := func(p mcpserver.HTTPCallersPayload) []string {
			var out []string
			for _, part := range [][]mcpserver.HTTPCaller{p.Callers.Matched, p.Callers.ModelLinked, p.Callers.Possible, p.Unresolved, p.NotRuledOut} {
				out = append(out, callIDs(part)...)
			}
			sort.Strings(out)
			return out
		}
		for _, tc := range []struct {
			repo, route string
			reach       []string
		}{
			{"billing-api", "/api/reports/1", reports},
			{"catalog-api", "/items/42", items},
			{"billing-api", "/api/invoices/42", nil},
		} {
			p := callers(map[string]any{"repo": tc.repo, "method": "GET", "route": tc.route, "not_fit_repo": "*"})
			if p.Endpoint == nil {
				t.Fatalf("%s: no endpoint: %+v", tc.route, p)
			}
			if len(p.MembersWithoutValueSets) != 0 {
				t.Errorf("%s: members_without_value_sets = %v, want none (every member is indexed with value sets)", tc.route, p.MembersWithoutValueSets)
			}
			shortlisted := queryStrings(t, db, "SELECT c.repo||':'||c.file_path||':'||c.line FROM "+table(catalog, "http_link_calls")+
				" c JOIN "+table(catalog, "http_link_candidates")+" k ON k.call_id = c.id WHERE k.endpoint_identity = $1", p.Endpoint.Identity)
			got, unresolved, fit := listed(p), callIDs(p.Unresolved), callIDs(p.NotFit)
			wantFit := 0
			for _, id := range all {
				switch {
				case slices.Contains(tc.reach, id):
					if !slices.Contains(got, id) || slices.Contains(fit, id) {
						t.Errorf("%s: %s reaches it: want it listed and not in not_fit (listed %v, not_fit %v)", tc.route, id, got, fit)
					}
				case slices.Contains(shortlisted, id):
					if !slices.Contains(unresolved, id) || slices.Contains(fit, id) {
						t.Errorf("%s: %s is on the shortlist and reaches nothing: want it in unresolved only (unresolved %v, not_fit %v)", tc.route, id, unresolved, fit)
					}
				default:
					wantFit++
					if !slices.Contains(fit, id) || slices.Contains(got, id) {
						t.Errorf("%s: %s reaches nothing and is not shortlisted: want it in not_fit only (not_fit %v, listed %v)", tc.route, id, fit, got)
					}
				}
			}
			if p.NotFitTotal < wantFit || len(p.NotFit) != p.NotFitTotal {
				t.Errorf("%s: not_fit_total %d, listed %d, want every call listed and at least %d", tc.route, p.NotFitTotal, len(p.NotFit), wantFit)
			}
			bare := callers(map[string]any{"repo": tc.repo, "method": "GET", "route": tc.route})
			if len(bare.NotFit) != 0 || bare.NotFitTotal != p.NotFitTotal {
				t.Errorf("%s without not_fit_repo: %d listed, total %d, want none listed and total %d", tc.route, len(bare.NotFit), bare.NotFitTotal, p.NotFitTotal)
			}
		}
	})

	t.Run("symbol context", func(t *testing.T) {
		// A real handler and a real calling function, found through the member's
		// symbols table: the SCIP ids the facts step stored must be the ids the
		// symbols table holds (R-o).
		scipOf := func(repo, name string) string {
			t.Helper()
			rows := queryStrings(t, db, "SELECT scip_symbol FROM "+table(memberSchema(repo), "symbols")+" WHERE name = $1 AND scip_symbol IS NOT NULL", name)
			if len(rows) != 1 {
				t.Fatalf("%s symbols named %s: %d rows, want 1", repo, name, len(rows))
			}
			return rows[0]
		}
		ctxOf := func(repo, scip string) mcpserver.SymbolContextPayload {
			t.Helper()
			p := callTool[mcpserver.SymbolContextPayload](t, ws, "get_symbol_context", map[string]any{"repo": repo, "scip_symbol": scip})
			b, _ := json.Marshal(p)
			capture("get_symbol_context "+scip, string(b))
			if p.NotFound || p.HTTP == nil {
				t.Fatalf("get_symbol_context %s in %s: not_found %v http %+v, want an http block", scip, repo, p.NotFound, p.HTTP)
			}
			return p
		}

		h := ctxOf("catalog-api", scipOf("catalog-api", "getItem"))
		if len(h.HTTP.Serves) != 1 {
			t.Fatalf("getItem serves %d endpoints, want 1", len(h.HTTP.Serves))
		}
		sv := h.HTTP.Serves[0]
		if sv.Endpoint.Identity != getItem.Identity || sv.Counts.Matched != 2 || sv.Counts.Possible != 1 || sv.Counts.ModelLinked != 0 || sv.Counts.NotRuledOut != 3 {
			t.Errorf("getItem serves %s counts %+v, want %s with 2 matched, 1 possible, 3 not ruled out", sv.Endpoint.Identity, sv.Counts, getItem.Identity)
		}
		if len(sv.Callers) != 3 || sv.Callers[0].Label != "matched" || sv.Callers[2].Label != "possible" {
			t.Errorf("getItem callers = %v, want 2 matched then 1 possible", callIDs(sv.Callers))
		}
		if len(h.HTTP.Calls) != 0 {
			t.Errorf("getItem makes calls %v, want none", callIDs(h.HTTP.Calls))
		}
		if lr := ctxOf("catalog-api", scipOf("catalog-api", "listReviews")); len(lr.HTTP.Serves) != 1 || lr.HTTP.Serves[0].Counts.Matched != 1 {
			t.Errorf("listReviews serves = %+v, want one endpoint with 1 matched caller", lr.HTTP.Serves)
		}

		fn := ctxOf("storefront", scipOf("storefront", "show_item"))
		if len(fn.HTTP.Calls) != 1 || len(fn.HTTP.Serves) != 0 {
			t.Fatalf("show_item http = %+v, want one call and no serves", fn.HTTP)
		}
		if c := fn.HTTP.Calls[0]; callID(c) != "storefront:shop/catalog_client.py:13" || c.Label != "matched" || c.Endpoint != getItem.Identity {
			t.Errorf("show_item call = %s label %s endpoint %q, want catalog_client.py:13 matched to %s", callID(c), c.Label, c.Endpoint, getItem.Identity)
		}
		wrap := ctxOf("storefront", scipOf("storefront", "fetch_catalog"))
		if len(wrap.HTTP.Calls) != 1 || wrap.HTTP.Calls[0].Label != "possible" || wrap.HTTP.Calls[0].Endpoint != getItem.Identity {
			t.Errorf("fetch_catalog calls = %+v, want one possible call carrying endpoint %s", wrap.HTTP.Calls, getItem.Identity)
		}
	})

	t.Run("map", func(t *testing.T) {
		p := callTool[mcpserver.HTTPMapPayload](t, ws, "get_http_links", map[string]any{"mode": "map"})
		b, _ := json.Marshal(p)
		capture("get_http_links map", string(b))
		edges := map[string]mcpserver.HTTPLinkedCounts{}
		for _, e := range p.Edges {
			edges[e.From+"->"+e.To] = e.Counts
		}
		if got := edges["storefront->catalog-api"]; got != (mcpserver.HTTPLinkedCounts{Matched: 2, Possible: 2}) {
			t.Errorf("storefront->catalog-api = %+v, want 2 matched, 2 possible", got)
		}
		// billing_client.py:11, the wrapper call site, is several (spec 011) and
		// not matched by rules.
		if got := edges["storefront->billing-api"]; got != (mcpserver.HTTPLinkedCounts{Matched: 2}) {
			t.Errorf("storefront->billing-api = %+v, want 2 matched", got)
		}
		if len(p.Edges) != 2 {
			t.Errorf("edges = %+v, want exactly the two storefront edges (self calls apart)", p.Edges)
		}
		if len(p.Self) != 1 || p.Self[0].Repo != "catalog-api" || p.Self[0].Counts.Matched != 1 {
			t.Errorf("self = %+v, want catalog-api with 1 matched", p.Self)
		}
		if len(p.External) != 1 || p.External[0].From != "storefront" || p.External[0].Host != "api.example.com" || p.External[0].Calls != 1 {
			t.Errorf("external = %+v, want storefront -> api.example.com, 1 call", p.External)
		}
		// billing-api's three StockClient.cs calls are unresolved too.
		if len(p.Unresolved) != 2 || p.Unresolved[0].Repo != "billing-api" || p.Unresolved[0].Calls != 3 ||
			p.Unresolved[1].Repo != "storefront" || p.Unresolved[1].Calls != wantCounts["unresolved"]-3 {
			t.Errorf("unresolved = %+v, want billing-api with 3 and storefront with %d", p.Unresolved, wantCounts["unresolved"]-3)
		}
		dep := callTool[mcpserver.HTTPDependentsPayload](t, ws, "get_http_links", map[string]any{"mode": "dependents", "repo": "billing-api"})
		if len(dep.Members) != 1 || dep.Members[0].Repo != "storefront" || dep.Members[0].Counts.Matched != 2 {
			t.Errorf("dependents of billing-api = %+v, want storefront with 2 matched", dep.Members)
		}
	})

	t.Run("SC-003 candidate order", func(t *testing.T) {
		// The labelling file's shortlist (retrieval) and the stored candidate
		// list (the link step) agree, in order, for every call the link step
		// left unresolved or possible.
		out := filepath.Join(t.TempDir(), "candidates.yaml")
		mustRun("eval-http", "candidates", "--out", out)
		body, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		shortlist := map[string][]string{}
		var pending []string
		for _, l := range strings.Split(string(body), "\n") {
			switch {
			case strings.HasPrefix(l, "  # call:"), strings.HasPrefix(l, "  # path:"):
				pending = nil
			case strings.HasPrefix(l, "  # "):
				pending = append(pending, strings.Fields(strings.TrimPrefix(l, "  # "))[0])
			case strings.HasPrefix(l, "  - caller: "):
				id := strings.TrimPrefix(l, "  - caller: ")
				var dedup []string
				for _, e := range pending {
					if !slices.Contains(dedup, e) {
						dedup = append(dedup, e)
					}
				}
				shortlist[id] = dedup
				pending = nil
			}
		}
		stored := map[string][]string{}
		rows := queryStrings(t, db, `SELECT c.repo || ':' || c.file_path || ':' || c.line || '='
				|| string_agg(e.repo || ':' || e.file_path || ':' || e.line, ',' ORDER BY k.rank)
			FROM `+table(catalog, "http_link_calls")+` c
			JOIN `+table(catalog, "http_link_candidates")+` k ON k.call_id = c.id
			JOIN `+table(catalog, "http_link_endpoints")+` e ON e.identity = k.endpoint_identity
			WHERE c.outcome IN ('unresolved', 'possible') GROUP BY c.id`)
		for _, r := range rows {
			id, list, _ := strings.Cut(r, "=")
			stored[id] = strings.Split(list, ",")
		}
		if len(stored) == 0 {
			t.Fatal("no unresolved or possible call has stored candidates")
		}
		for id, want := range stored {
			if got := shortlist[id]; !slices.Equal(got, want) {
				t.Errorf("call %s: eval-http shortlist %v, stored candidates %v", id, got, want)
			}
		}
		for _, c := range expect.Calls {
			if (c.Outcome == "unresolved" || c.Outcome == "possible") && len(stored[c.Caller]) == 0 {
				t.Errorf("call %s (%s) has no stored candidates", c.Caller, c.Outcome)
			}
		}
	})

	t.Run("SC-004 cache", func(t *testing.T) {
		before := ollama.Calls("/v1/systemone")
		_, stderr := mustRun("reindex", "--repo", "billing-api")
		if !strings.Contains(stderr, "http links:") {
			t.Errorf("reindex stderr lacks the http links line:\n%s", stderr)
		}
		if s := lastSummary(); s.Trigger != "reindex" || s.Decisions.Sent != 0 || s.Decisions.Reused != asked {
			t.Errorf("reindex link run = trigger %q decisions %+v, want reindex, 0 sent, %d reused", s.Trigger, s.Decisions, asked)
		}
		if n := ollama.Calls("/v1/systemone") - before; n != 0 {
			t.Errorf("reindex of an unchanged member made %d model requests, want 0", n)
		}

		// An edit that leaves every endpoint as it was (a comment) re-asks nothing.
		billing := filepath.Join(root, "billing-api")
		appendCommit(t, billing, "comment only", "Program.cs")
		before = ollama.Calls("/v1/systemone")
		mustRun("reindex", "--repo", "billing-api")
		if s, n := lastSummary(), ollama.Calls("/v1/systemone")-before; s.Decisions.Sent != 0 || n != 0 {
			t.Errorf("comment-only change: decisions %+v, %d model requests, want none sent", s.Decisions, n)
		}

		// Change a billing-api route: the calls whose candidate lists include
		// that endpoint are asked again. The shortlist of this small workspace
		// holds every endpoint (at most 15), so that is every call the model is
		// asked about.
		prog := filepath.Join(billing, "Program.cs")
		raw, err := os.ReadFile(prog)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(raw), `"/health"`) {
			t.Fatalf("Program.cs lacks the /health route:\n%s", raw)
		}
		if err := os.WriteFile(prog, []byte(strings.Replace(string(raw), `"/health"`, `"/healthz"`, 1)), 0o644); err != nil {
			t.Fatal(err)
		}
		git(t, billing, fixtureGitEnv(), "commit", "-q", "-am", "rename health route")
		before = ollama.Calls("/v1/systemone")
		mustRun("reindex", "--repo", "billing-api")
		s := lastSummary()
		n := ollama.Calls("/v1/systemone") - before
		renamed := queryStrings(t, db, "SELECT identity FROM "+table(catalog, "http_link_endpoints")+" WHERE repo = 'billing-api' AND norm = '/healthz'")
		if len(renamed) != 1 {
			t.Fatalf("catalog has %d billing-api endpoints at /healthz, want 1", len(renamed))
		}
		naming := queryStrings(t, db, "SELECT count(*)::text FROM "+table(catalog, "http_link_calls")+" c WHERE c.outcome IN ('unresolved', 'possible', 'model_linked') AND EXISTS (SELECT 1 FROM "+
			table(catalog, "http_link_candidates")+" k WHERE k.call_id = c.id AND k.endpoint_identity = $1)", renamed[0])[0]
		t.Logf("after the route change: decisions %+v, %d model requests; %s model-asked calls name the endpoint", s.Decisions, n, naming)
		if s.Decisions.Sent == 0 || s.Decisions.Sent != n || strconv.Itoa(s.Decisions.Sent) != naming {
			t.Errorf("decisions.sent = %d with %d model requests; %s calls name the changed endpoint as a candidate: want all equal and > 0", s.Decisions.Sent, n, naming)
		}
	})

	t.Run("SC-005 model down", func(t *testing.T) {
		ollama.SetDown(true)
		defer ollama.SetDown(false)
		before := ollama.Calls("/v1/systemone")
		_, stderr := mustRun("index-all")
		if !strings.Contains(stderr, "http links:") || !strings.Contains(stderr, "unavailable") {
			t.Errorf("index-all stderr lacks an http links line naming the model unavailable:\n%s", stderr)
		}
		s := linksJSON()
		if s.Model.Available || !s.Model.Enabled || s.Model.Reason == "" {
			t.Errorf("model = %+v, want enabled, unavailable, with a reason", s.Model)
		}
		if s.Counts.Possible != 0 || s.Counts.ModelLinked != 0 || s.Counts.Matched+s.Counts.External+s.Counts.Unresolved != len(expect.Calls) {
			t.Errorf("counts = %+v, want every call matched, external or unresolved", s.Counts)
		}
		if s.Counts.Unresolved <= wantCounts["unresolved"] {
			t.Errorf("unresolved = %d, want more than the %d the model leaves with it up", s.Counts.Unresolved, wantCounts["unresolved"])
		}
		if n := ollama.Calls("/v1/systemone") - before; n != 0 {
			t.Errorf("%d decision requests while the model was down, want 0", n)
		}
		for id, o := range observe() {
			if o.label == "unresolved" && o.note != "model_unavailable" && o.note != "none" {
				t.Errorf("call %s unresolved with model_note %q, want model_unavailable", id, o.note)
			}
		}
		wrapper := observe()["storefront:shop/catalog_client.py:9"]
		if wrapper.label != "unresolved" || wrapper.note != "model_unavailable" {
			t.Errorf("wrapper-chain call with the model down = %+v, want unresolved, model_unavailable", wrapper)
		}
	})

	t.Run("US2 concurrent index-links", func(t *testing.T) {
		var wg sync.WaitGroup
		codes := make([]int, 2)
		errs := make([]string, 2)
		execErrs := make([]error, 2)
		bin, dir, args := binPath(t, "lens"), repoRoot(t), lens("index-links")
		for i := range codes {
			wg.Add(1)
			go func() {
				defer wg.Done()
				// No t.Fatal off the test goroutine: the error is reported below.
				_, stderr, code, err := execLens(bin, dir, env, args...)
				codes[i], errs[i], execErrs[i] = code, stderr, err
			}()
		}
		wg.Wait()
		for i := range codes {
			if execErrs[i] != nil {
				t.Errorf("concurrent index-links %d: %v", i, execErrs[i])
				continue
			}
			capture(fmt.Sprintf("concurrent index-links %d stderr", i), errs[i])
			if codes[i] != 0 {
				t.Errorf("concurrent index-links %d: exit %d\n%s", i, codes[i], errs[i])
			}
		}
		st := lensJSON[map[string]any](t, env, lens("status", "--json")...)
		if hl, ok := st["http_links"].(map[string]any); !ok || hl["status"] != "completed" || hl["error"] != nil {
			t.Errorf("status http_links after concurrent runs = %v, want completed without error", st["http_links"])
		}
		if n := queryStrings(t, db, "SELECT count(*)::text FROM "+table(catalog, "http_link_calls")); n[0] != strconv.Itoa(len(expect.Calls)) {
			t.Errorf("http_link_calls has %s rows after concurrent runs, want %d", n[0], len(expect.Calls))
		}
	})

	t.Run("off switch", func(t *testing.T) {
		writeLinksConfig(t, cfg, ollama.URL, false)
		before := ollama.Calls("/v1/systemone")
		s := linksJSON()
		if s.Model.Enabled || s.Model.Available {
			t.Errorf("model = %+v, want disabled", s.Model)
		}
		if n := ollama.Calls("/v1/systemone") - before; n != 0 {
			t.Errorf("%d decision requests with the decider off, want 0", n)
		}
		if s.Counts.Possible != 0 || s.Counts.ModelLinked != 0 {
			t.Errorf("counts = %+v, want no model outcomes", s.Counts)
		}
		for id, o := range observe() {
			if o.label == "unresolved" && o.note != "model_off" {
				t.Errorf("call %s unresolved with model_note %q, want model_off", id, o.note)
			}
		}
		if o := observe()["storefront:shop/catalog_client.py:9"]; o.label != "unresolved" || o.note != "model_off" {
			t.Errorf("wrapper-chain call with the decider off = %+v, want unresolved, model_off", o)
		}
	})

	t.Run("index-links contract", func(t *testing.T) {
		_, stderr, code := run("index-links", "--repo", "billing-api")
		if code == 0 || !strings.Contains(stderr, "workspace-wide") {
			t.Errorf("index-links --repo: exit %d stderr %q, want non-zero naming workspace-wide", code, stderr)
		}
		stdout, _ := mustRun("index-links", "--json")
		var top map[string]json.RawMessage
		if err := json.Unmarshal([]byte(stdout), &top); err != nil {
			t.Fatal(err)
		}
		keys := func(raw json.RawMessage) []string {
			var m map[string]json.RawMessage
			if err := json.Unmarshal(raw, &m); err != nil {
				t.Fatalf("decode %s: %v", raw, err)
			}
			var out []string
			for k := range m {
				out = append(out, k)
			}
			sort.Strings(out)
			return out
		}
		want := map[string][]string{
			"":          {"counts", "decisions", "duration_ms", "host_map", "members", "model", "redaction", "run_id", "trigger", "workspace"},
			"host_map":  {"declared", "entries"},
			"counts":    {"external", "matched", "model_linked", "possible", "unresolved"},
			"decisions": {"errors", "reused", "sent"},
			"model":     {"available", "cutoff", "digest", "enabled", "name", "reason"},
			"redaction": {"config_dropped", "masked", "stripped"},
		}
		if got := keys(json.RawMessage(stdout)); !reflect.DeepEqual(got, want[""]) {
			t.Errorf("summary keys = %v, want %v", got, want[""])
		}
		for k, w := range want {
			if k == "" {
				continue
			}
			if got := keys(top[k]); !reflect.DeepEqual(got, w) {
				t.Errorf("summary %s keys = %v, want %v", k, got, w)
			}
		}
		var members map[string]json.RawMessage
		if err := json.Unmarshal(top["members"], &members); err != nil {
			t.Fatal(err)
		}
		for slug, m := range members {
			if got := keys(m); !reflect.DeepEqual(got, []string{"facts_commit", "open_reasons", "path_sources", "path_states", "value_sets"}) && !reflect.DeepEqual(got, []string{"no_facts"}) {
				t.Errorf("member %s keys = %v, want facts_commit, path_sources and path_states, or no_facts", slug, got)
			}
		}
	})

	t.Run("ambiguous route", func(t *testing.T) {
		// A second action on the same route, under another handler: a route
		// lookup cannot tell them apart and says so.
		dir := filepath.Join(root, "billing-api")
		ctl := filepath.Join(dir, "Controllers", "InvoicesController.cs")
		raw, err := os.ReadFile(ctl)
		if err != nil {
			t.Fatal(err)
		}
		added := strings.Replace(string(raw), "    [HttpPost]", "    [HttpGet(\"{id}\")]\n    public IActionResult Archive(int id)\n    {\n        return Ok(new { id });\n    }\n\n    [HttpPost]", 1)
		if added == string(raw) {
			t.Fatal("InvoicesController.cs has no [HttpPost] to anchor the second action")
		}
		if err := os.WriteFile(ctl, []byte(added), 0o644); err != nil {
			t.Fatal(err)
		}
		git(t, dir, fixtureGitEnv(), "commit", "-q", "-am", "second action on the invoice route")
		mustRun("reindex", "--repo", "billing-api")
		p := callers(map[string]any{"repo": "billing-api", "method": "GET", "route": "/api/invoices/42"})
		if !p.Ambiguous || p.Endpoint != nil || len(p.Candidates) != 2 || len(p.Callers.Matched)+len(p.Callers.ModelLinked)+len(p.Callers.Possible) != 0 {
			t.Errorf("callers on a doubly served route = %+v, want ambiguous with 2 candidates and no callers", p)
		}
	})

	t.Run("US4 host map", func(t *testing.T) {
		// The open calls billing-api's GET /healthz cannot rule out, without a
		// map: the catalog-host wrapper call is among them.
		open := func(route, repo string) []string {
			t.Helper()
			p := callers(map[string]any{"repo": repo, "method": "GET", "route": route})
			return append(callIDs(p.Unresolved), callIDs(p.NotRuledOut)...)
		}
		const wrapper = "storefront:shop/catalog_client.py:9"
		before := open("/healthz", "billing-api")
		if !slices.Contains(before, wrapper) {
			t.Fatalf("without a host map the open calls of GET /healthz = %v, want %s among them", before, wrapper)
		}
		if p := callers(map[string]any{"repo": "billing-api", "method": "GET", "route": "/healthz"}); p.HostMapDeclared {
			t.Error("host_map_declared = true without a host map")
		}

		// The fixture's declared map is merged into the workspace config.
		writeHostMap(t, cfg, filepath.Join(src, "index-hostmap.yaml"))
		s := linksJSON()
		if !s.HostMap.Declared || s.HostMap.Entries != 2 {
			t.Errorf("index-links host_map = %+v, want declared with 2 entries", s.HostMap)
		}
		if got := lastSummary().HostMap; got != s.HostMap {
			t.Errorf("stored summary host_map = %+v, printed %+v", got, s.HostMap)
		}
		placedRows := queryStrings(t, db, "SELECT repo||':'||file_path||':'||line||'='||placed_repo FROM "+table(catalog, "http_link_calls")+
			" WHERE placed_repo IS NOT NULL ORDER BY 1")
		wantPlaced := []string{
			// StockClient.cs names the catalog host.
			"billing-api:Clients/StockClient.cs:23=catalog-api", "billing-api:Clients/StockClient.cs:33=catalog-api", "billing-api:Clients/StockClient.cs:38=catalog-api",
			"catalog-api:selfcheck.go:7=catalog-api", "storefront:shop/billing_client.py:11=billing-api", "storefront:shop/billing_client.py:15=billing-api",
			"storefront:shop/billing_client.py:23=billing-api", "storefront:shop/catalog_client.py:13=catalog-api",
			"storefront:shop/catalog_client.py:17=catalog-api", "storefront:shop/catalog_client.py:21=catalog-api",
			"storefront:shop/catalog_client.py:9=catalog-api",
			// value_sets.py names the billing host; every value of the wrapper
			// call sites :49 and :53 names it too (FR-013).
			"storefront:shop/value_sets.py:10=billing-api", "storefront:shop/value_sets.py:21=billing-api",
			"storefront:shop/value_sets.py:29=billing-api", "storefront:shop/value_sets.py:49=billing-api",
			"storefront:shop/value_sets.py:53=billing-api", "storefront:shop/value_sets.py:61=billing-api",
		}
		if !slices.Equal(placedRows, wantPlaced) {
			t.Errorf("placed calls = %v, want %v (the calls whose host or key the map names; billing_client.py:19 names none, :27 is external)", placedRows, wantPlaced)
		}

		// Placed in catalog-api, the wrapper call is ruled out for billing-api's
		// endpoint (it no longer lists it as a candidate) and stays for catalog-api's.
		after := open("/healthz", "billing-api")
		for _, id := range after {
			if strings.Contains(id, "catalog_client.py") {
				t.Errorf("GET /healthz still lists the placed call %s: %v", id, after)
			}
		}
		if len(after) >= len(before) {
			t.Errorf("open calls of GET /healthz = %v, want fewer than the %v without a map", after, before)
		}
		if got := open("/items/42", "catalog-api"); !slices.Contains(got, wrapper) {
			t.Errorf("open calls of GET /items/42 = %v, want the call placed in catalog-api still among them", got)
		}
		p := callers(map[string]any{"repo": "billing-api", "method": "GET", "route": "/healthz"})
		if !p.HostMapDeclared {
			t.Error("host_map_declared = false after the map was linked")
		}

		// Status and index-links show the map and the per-member path states.
		stdout, _ := mustRun("status")
		for _, want := range []string{"host map: declared, 2 entries", "storefront: paths 6 resolved, 9 several, 5 partial, 0 unresolved; open: 8 no_call_site\n"} {
			if !strings.Contains(stdout, want) {
				t.Errorf("lens status lacks %q:\n%s", want, stdout)
			}
		}
		st := lensJSON[map[string]any](t, env, lens("status", "--json")...)
		hl, _ := st["http_links"].(map[string]any)
		hm, _ := hl["host_map"].(map[string]any)
		if hm["declared"] != true || hm["entries"] != float64(2) {
			t.Errorf("status --json http_links.host_map = %v", hl["host_map"])
		}
		sf, _ := hl["members"].(map[string]any)["storefront"].(map[string]any)
		if ps, _ := sf["path_states"].(map[string]any); ps["resolved"] != float64(6) || ps["several"] != float64(9) || ps["partial"] != float64(5) || ps["unresolved"] != float64(0) || sf["path_sources"] != true || sf["value_sets"] != true {
			t.Errorf("status --json storefront member = %v", sf)
		}
		text, _ := mustRun("index-links")
		for _, want := range []string{"host map: declared, 2 entries\n", "storefront: paths 6 resolved, 9 several, 5 partial, 0 unresolved; open: 8 no_call_site\n"} {
			if !strings.Contains(text, want) {
				t.Errorf("lens index-links lacks %q:\n%s", want, text)
			}
		}
	})

	t.Run("SC-006 privacy", func(t *testing.T) {
		if firstSummary.Redaction.ConfigDropped == 0 || firstSummary.Redaction.Stripped == 0 {
			t.Errorf("redaction = %+v, want config_dropped and stripped > 0 (the fixture has a secret key and a URL with credentials)", firstSummary.Redaction)
		}
		// Requests reached only the stand-in (the only server running), and every
		// decision the link runs report as sent was one request.
		sent := queryStrings(t, db, "SELECT coalesce(sum((summary->'decisions'->>'sent')::int), 0)::text FROM "+table(catalog, "http_link_runs"))[0]
		if got := strconv.Itoa(ollama.Calls("/v1/systemone")); got != sent {
			t.Errorf("stand-in saw %s decision requests, the stored link runs report %s sent", got, sent)
		}
		known := []string{"/api/embed", "/api/tags", "/v1/systemone"}
		for _, r := range ollama.Requests() {
			if !slices.Contains(known, r.Path) {
				t.Errorf("stand-in got an unexpected request %s %s", r.Method, r.Path)
			}
		}
		if len(ollama.Bodies("/v1/systemone")) == 0 {
			t.Fatal("no decision request to scan")
		}

		// Text of everything seen: stand-in bodies, command output, MCP answers.
		// Plain "9999" is scanned only in request bodies: elsewhere it can occur
		// in a timestamp or a duration by chance, so ":9999" stands for the port.
		secret := []string{
			"sk-fixture-0123456789abcdef0123456789abcdef", "sk-fixture", "user:pass@", "user:pass", "abc123",
			"hidden-host", ":9999", "9999/never",
		}
		scan := func(where, text string, extra ...string) {
			for _, leak := range append(append([]string{}, secret...), extra...) {
				if strings.Contains(text, leak) {
					t.Errorf("%s contains %q", where, leak)
				}
			}
		}
		for i, r := range ollama.Requests() {
			scan(fmt.Sprintf("stand-in request %d %s %s body", i, r.Method, r.Path), string(r.Body), "9999")
		}
		for where, text := range captured {
			scan(where, text)
		}

		// Every http_* table of the member schemas and the catalog.
		ctx := context.Background()
		conn, err := pgx.Connect(ctx, db)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close(ctx)
		tables := 0
		for _, schema := range []string{catalog, memberSchema("catalog-api"), memberSchema("billing-api"), memberSchema("storefront")} {
			names := queryStrings(t, db, `SELECT table_name::text FROM information_schema.tables WHERE table_schema = $1 AND table_name LIKE 'http\_%' ORDER BY 1`, schema)
			for _, name := range names {
				tables++
				var dump string
				q := fmt.Sprintf(`SELECT coalesce(string_agg(t::text, E'\n'), '') FROM %s t`, table(schema, name))
				if err := conn.QueryRow(ctx, q).Scan(&dump); err != nil {
					t.Fatalf("dump %s.%s: %v", schema, name, err)
				}
				// A timestamp can hold 9999 by chance; the credentials and the
				// untracked file's host are what must not be stored.
				scan(schema+"."+name, dump)
			}
		}
		if want := 4*4 + 5; tables != want { // the facts tables of every schema (the catalog is migrated with them), five link tables
			t.Errorf("dumped %d http_* tables, want %d", tables, want)
		}
	})
}

// writeHostMap merges the http_links.members block of the fixture file into
// the workspace config at path.
func writeHostMap(t *testing.T, path, fixture string) {
	t.Helper()
	read := func(p string) map[string]any {
		raw, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := yaml.Unmarshal(raw, &m); err != nil {
			t.Fatalf("parse %s: %v", p, err)
		}
		return m
	}
	cfg, fx := read(path), read(fixture)
	links, _ := cfg["http_links"].(map[string]any)
	fxLinks, _ := fx["http_links"].(map[string]any)
	if links == nil || fxLinks["members"] == nil {
		t.Fatalf("config http_links %v, fixture members %v", links, fxLinks)
	}
	links["members"] = fxLinks["members"]
	out, err := yaml.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, out, 0o644); err != nil {
		t.Fatal(err)
	}
}
