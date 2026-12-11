//go:build integration

package httplink_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hman-pro/projectlens/internal/httpeval"
	"github.com/hman-pro/projectlens/internal/httplink"
	"github.com/hman-pro/projectlens/internal/storage"
	"github.com/hman-pro/projectlens/internal/testdb"
	"github.com/hman-pro/projectlens/migrations"
)

// Fixture callers (testdata/http-workspace, no wrapper call edges: each raw
// call is its own caller).
const (
	cDirect   = "storefront:shop/catalog_client.py:13" // rules: GET /items/{id}
	cConfig   = "storefront:shop/billing_client.py:15" // rules: config base
	cHealth   = "storefront:shop/billing_client.py:23" // rules: /health
	cExternal = "storefront:shop/billing_client.py:27" // api.example.com
	cStats    = "storefront:shop/catalog_client.py:21" // /admin/stats: model
	cShipping = "storefront:shop/billing_client.py:19" // unresolved base: model
	cCatJSON  = "storefront:shop/catalog_client.py:5"  // variable path: model
	cGetJSON  = "storefront:shop/billing_client.py:7"  // variable path: model
)

// modelCalls are the calls that reach the model, sorted.
var modelCalls = []string{cShipping, cGetJSON, cStats, cCatJSON}

func sym(name string, start, end int) httpeval.SymbolSpan {
	return httpeval.SymbolSpan{Name: name, Start: start, End: end, Scip: "scip " + name}
}

func fixtureText(t *testing.T, lang, member, rel string, syms ...httpeval.SymbolSpan) httpeval.FileText {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "testdata", "http-workspace", member, rel))
	if err != nil {
		t.Fatal(err)
	}
	return httpeval.FileText{Member: member, Path: rel, Language: lang, Lines: strings.Split(string(b), "\n"), Symbols: syms}
}

// shifted is f with n blank lines after its first line: every later line,
// and every symbol, moves down by n.
func shifted(f httpeval.FileText, n int) httpeval.FileText {
	lines := append([]string{f.Lines[0]}, make([]string, n)...)
	f.Lines = append(lines, f.Lines[1:]...)
	syms := make([]httpeval.SymbolSpan, len(f.Symbols))
	for i, s := range f.Symbols {
		s.Start, s.End = s.Start+n, s.End+n
		syms[i] = s
	}
	f.Symbols = syms
	return f
}

func corpus(cfg []httpeval.ConfigValue, dropped int, files ...httpeval.FileText) *httpeval.Corpus {
	return &httpeval.Corpus{Files: files, Config: cfg, Stats: httpeval.CorpusStats{ConfigDropped: dropped}, Redactor: httpeval.NewRedactor()}
}

func storefrontCorpus(t *testing.T) *httpeval.Corpus {
	return corpus([]httpeval.ConfigValue{
		{Member: "storefront", File: "config.yaml", Line: 3, Key: "services.billing.base_url", Value: "http://billing-api:5000/api"},
		{Member: "storefront", File: "config.yaml", Line: 6, Key: "services.catalog.url", Value: "http://catalog-api:8080/v1"},
	}, 1,
		fixtureText(t, "python", "storefront", "shop/billing_client.py",
			sym("get_json", 6, 7), sym("show_invoice", 10, 11), sym("invoice_from_config", 14, 15),
			sym("shipment_status", 18, 19), sym("billing_health", 22, 23), sym("exchange_rate", 26, 27)),
		fixtureText(t, "python", "storefront", "shop/catalog_client.py",
			sym("get_catalog_json", 4, 5), sym("fetch_catalog", 8, 9), sym("show_item", 12, 13),
			sym("show_reviews", 16, 17), sym("show_stats", 20, 21), sym("show_featured", 24, 25)),
		fixtureText(t, "python", "storefront", "shop/settings.py"))
}

// catalogCorpus is catalog-api with admin.go moved down by shift lines.
func catalogCorpus(t *testing.T, shift int) *httpeval.Corpus {
	return corpus(nil, 0,
		fixtureText(t, "go", "catalog-api", "main.go", sym("main", 8, 15)),
		shifted(fixtureText(t, "go", "catalog-api", "admin.go", sym("adminMux", 6, 10), sym("itemStats", 12, 14)), shift),
		fixtureText(t, "go", "catalog-api", "items.go", sym("getItem", 8, 10), sym("listReviews", 12, 14)))
}

func billingCorpus(t *testing.T) *httpeval.Corpus {
	return corpus([]httpeval.ConfigValue{
		{Member: "billing-api", File: "appsettings.json", Line: 4, Key: "Services.Catalog.BaseAddress", Value: "http://catalog-api:8080/"},
	}, 0,
		fixtureText(t, "csharp", "billing-api", "Program.cs"),
		fixtureText(t, "csharp", "billing-api", "Controllers/InvoicesController.cs",
			sym("InvoicesController", 7, 20), sym("Get", 10, 13), sym("Create", 16, 19)))
}

// inventoryCorpus is a synthetic Go member with 25 routes in routes.go plus
// one route in zz.go, so a shortlist (20) cannot hold every endpoint: the
// zz.go route ranks last by id unless the caller shares its segment.
func inventoryCorpus(zzRoute string) *httpeval.Corpus {
	var b strings.Builder
	b.WriteString("package main\n\nfunc routes() {\n")
	for i := 0; i < 25; i++ {
		fmt.Fprintf(&b, "\tmux.HandleFunc(\"GET /inv/s%02d\", h%02d)\n", i, i)
	}
	b.WriteString("}\n")
	routes := httpeval.FileText{Member: "inventory", Path: "routes.go", Language: "go", Lines: strings.Split(b.String(), "\n"),
		Symbols: []httpeval.SymbolSpan{sym("routes", 3, 29)}}
	zz := httpeval.FileText{Member: "inventory", Path: "zz.go", Language: "go",
		Lines:   []string{"package main", "", "func more() {", "\tmux.HandleFunc(\"GET " + zzRoute + "\", invStats)", "}"},
		Symbols: []httpeval.SymbolSpan{sym("more", 3, 5)}}
	return corpus(nil, 0, routes, zz)
}

func storeFacts(t *testing.T, db *storage.DB, c *httpeval.Corpus, commit string) {
	t.Helper()
	rows, err := httpeval.FactsToRows(httpeval.ExtractFacts(c, nil), commit)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.ReplaceHTTPFacts(context.Background(), rows); err != nil {
		t.Fatal(err)
	}
}

func newCatalog(t *testing.T) *storage.DB {
	t.Helper()
	ctx := context.Background()
	root := testdb.Root(t)
	schema := testdb.SchemaName(t, "ws_hl")
	testdb.DropOnCleanup(t, root, schema)
	if err := root.MigrateCatalog(ctx, migrations.FS, schema); err != nil {
		t.Fatalf("migrate catalog: %v", err)
	}
	db, err := storage.ConnectScoped(ctx, testdb.URL(t), schema, storage.PoolOptions{MaxConns: 4})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	return db
}

// fixtureWorkspace stores the three fixture members' facts and returns them
// with a fresh catalog.
func fixtureWorkspace(t *testing.T) ([]httplink.Member, *storage.DB) {
	t.Helper()
	sf, cat, bill := testdb.Scratch(t, "hl_sf"), testdb.Scratch(t, "hl_cat"), testdb.Scratch(t, "hl_bill")
	storeFacts(t, sf, storefrontCorpus(t), "sf1")
	storeFacts(t, cat, catalogCorpus(t, 0), "cat1")
	storeFacts(t, bill, billingCorpus(t), "bill1")
	return []httplink.Member{{Slug: "storefront", DB: sf}, {Slug: "catalog-api", DB: cat}, {Slug: "billing-api", DB: bill}}, newCatalog(t)
}

// fakeDecider answers from a map by caller id and counts its questions.
type fakeDecider struct {
	mu      sync.Mutex
	answers map[string]httpeval.Answer
	asked   []string
}

func (*fakeDecider) Name() string { return "fake" }

func (d *fakeDecider) Decide(_ context.Context, q httpeval.Question) httpeval.Answer {
	d.mu.Lock()
	defer d.mu.Unlock()
	id := q.Caller.ID()
	d.asked = append(d.asked, id)
	if a, ok := d.answers[id]; ok {
		return a
	}
	return httpeval.Answer{Choice: "none", Probs: map[string]float64{"none": 0.7}}
}

func (d *fakeDecider) reset() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := d.asked
	d.asked = nil
	sort.Strings(out)
	return out
}

func choose(id string, p float64) httpeval.Answer {
	return httpeval.Answer{Choice: id, Probs: map[string]float64{id: p, "none": 1 - p}}
}

func input(members []httplink.Member, catalog *storage.DB, dec httpeval.Decider, cutoff float64, hasCutoff bool) httplink.Input {
	return httplink.Input{
		Workspace: "http-demo", Trigger: "index-links", Members: members, Catalog: catalog,
		Decider:    httplink.DeciderSettings{On: true, Endpoint: "http://model.invalid", Model: "fake:1", Timeout: time.Second},
		NewDecider: func(httplink.DeciderSettings) httpeval.Decider { return dec },
		Digest:     func(context.Context, httplink.DeciderSettings) (string, error) { return "sha256:fake", nil },
		Cutoff:     func(string, string) (float64, bool) { return cutoff, hasCutoff },
	}
}

func run(t *testing.T, in httplink.Input) httplink.Summary {
	t.Helper()
	s, err := httplink.Run(context.Background(), in)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	return s
}

// callRow is a stored http_link_calls row with its candidates.
type callRow struct {
	Outcome, Endpoint, Host, Prov, Class, Model, Digest, Note, Evidence, Commit string
	Confidence                                                                  *float64
	DecidedAt                                                                   time.Time
	Candidates                                                                  []string
}

func str(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// storedCalls reads the link set's calls by caller id (repo:file:line).
func storedCalls(t *testing.T, db *storage.DB) map[string]callRow {
	t.Helper()
	ctx := context.Background()
	rows, err := db.Pool.Query(ctx, `
		SELECT c.repo, c.file_path, c.line, c.outcome, c.endpoint_identity, c.external_host, c.provenance,
		       c.confidence_class, c.model, c.model_digest, c.model_note, c.evidence, c.facts_commit, c.confidence, c.decided_at,
		       coalesce((SELECT array_agg(k.endpoint_identity ORDER BY k.rank) FROM http_link_candidates k WHERE k.call_id = c.id), '{}')
		FROM http_link_calls c`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]callRow{}
	for rows.Next() {
		var repo, file string
		var line int
		var r callRow
		var ep, host, prov, class, model, digest, note, ev *string
		var conf *float32
		if err := rows.Scan(&repo, &file, &line, &r.Outcome, &ep, &host, &prov, &class, &model, &digest, &note, &ev,
			&r.Commit, &conf, &r.DecidedAt, &r.Candidates); err != nil {
			t.Fatal(err)
		}
		r.Endpoint, r.Host, r.Prov, r.Class, r.Model, r.Digest, r.Note, r.Evidence =
			str(ep), str(host), str(prov), str(class), str(model), str(digest), str(note), str(ev)
		if conf != nil {
			f := float64(*conf)
			r.Confidence = &f
		}
		out[fmt.Sprintf("%s:%s:%d", repo, file, line)] = r
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func count(t *testing.T, db *storage.DB, q string, args ...any) int {
	t.Helper()
	var n int
	if err := db.Pool.QueryRow(context.Background(), q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

const (
	statsEP  = "catalog-api|/stats|itemStats"
	healthEP = "billing-api|/health|<top-level>"
)

// TestLinkOutcomes covers every outcome (a), the decision cache on a second
// run (b), and that a run without a cutoff turns a model link into possible.
func TestLinkOutcomes(t *testing.T) {
	members, catalog := fixtureWorkspace(t)
	dec := &fakeDecider{answers: map[string]httpeval.Answer{
		cStats:    choose("catalog-api:admin.go:8", 0.95),
		cGetJSON:  choose("billing-api:Program.cs:6", 0.5),
		cShipping: {Choice: "none", Probs: map[string]float64{"none": 0.8}},
		cCatJSON:  {Err: errors.New("malformed reply")},
	}}
	s := run(t, input(members, catalog, dec, 0.9, true))
	if got := dec.reset(); !reflect.DeepEqual(got, modelCalls) {
		t.Fatalf("asked %v, want %v", got, modelCalls)
	}
	if s.RunID == 0 || s.Workspace != "http-demo" || s.Trigger != "index-links" {
		t.Errorf("summary header %+v", s)
	}
	if s.Counts != (httplink.Counts{Matched: 4, ModelLinked: 1, Possible: 1, Unresolved: 2, External: 1}) {
		t.Errorf("counts %+v", s.Counts)
	}
	if s.Decisions != (httplink.Decisions{Sent: 3, Errors: 1}) {
		t.Errorf("decisions %+v", s.Decisions)
	}
	if m := s.Model; m.Name != "fake:1" || m.Digest != "sha256:fake" || !m.Enabled || !m.Available || m.Reason != "" || m.Cutoff == nil || *m.Cutoff != 0.9 {
		t.Errorf("model %+v", m)
	}
	if s.Redaction.ConfigDropped != 1 {
		t.Errorf("redaction %+v", s.Redaction)
	}
	wantCommits := map[string]string{"storefront": "sf1", "catalog-api": "cat1", "billing-api": "bill1"}
	if len(s.Members) != len(wantCommits) {
		t.Errorf("members %+v", s.Members)
	}
	for slug, commit := range wantCommits {
		m := s.Members[slug]
		if m.FactsCommit != commit || m.NoFacts || m.PathStates == nil || !m.PathSources {
			t.Errorf("member %s: %+v", slug, m)
		}
	}
	if n := count(t, catalog, `SELECT count(*) FROM http_link_calls WHERE path_state IS NULL`); n != 0 {
		t.Errorf("%d stored calls have no path state", n)
	}

	calls := storedCalls(t, catalog)
	if len(calls) != 9 {
		t.Fatalf("%d calls stored, want 9: %v", len(calls), calls)
	}
	want := map[string]struct{ outcome, endpoint, host, prov, class, note string }{
		cDirect:   {"matched", "catalog-api|/items/{}|getItem", "", "http_rule", "inferred", ""},
		cConfig:   {"matched", "billing-api|/api/invoices/{}|Get", "", "http_rule", "inferred", ""},
		cHealth:   {"matched", healthEP, "", "http_rule", "inferred", ""},
		cExternal: {"external", "", "api.example.com", "http_rule", "inferred", ""},
		cStats:    {"model_linked", statsEP, "", "http_model", "inferred", ""},
		cGetJSON:  {"possible", healthEP, "", "http_model", "ambiguous", ""},
		cShipping: {"unresolved", "", "", "", "", "none"},
		cCatJSON:  {"unresolved", "", "", "", "", "other error"},
	}
	for id, w := range want {
		c, ok := calls[id]
		if !ok {
			t.Errorf("%s: no row", id)
			continue
		}
		if c.Outcome != w.outcome || c.Endpoint != w.endpoint || c.Host != w.host || c.Prov != w.prov || c.Class != w.class || c.Note != w.note {
			t.Errorf("%s: %+v, want %+v", id, c, w)
		}
		if c.Commit != "sf1" {
			t.Errorf("%s: facts commit %q", id, c.Commit)
		}
		modelDecided := id == cStats || id == cGetJSON || id == cShipping
		if modelDecided != (c.Evidence != "") || modelDecided != (c.Model == "fake:1" && c.Digest == "sha256:fake") {
			t.Errorf("%s: evidence %q model %q/%q", id, c.Evidence, c.Model, c.Digest)
		}
		if (id == cExternal) != (len(c.Candidates) == 0) {
			t.Errorf("%s: candidates %v", id, c.Candidates)
		}
	}
	if c := calls[cStats]; c.Confidence == nil || *c.Confidence < 0.94 || !strings.Contains(c.Evidence, "catalog_client.py") ||
		!strings.Contains(c.Evidence, "Candidates") || strings.Contains(c.Evidence, "sk-fixture") {
		t.Errorf("model_linked row %+v", c)
	}
	if c := calls[cShipping]; c.Confidence == nil || *c.Confidence < 0.79 {
		t.Errorf("none row confidence %+v", c.Confidence)
	}
	if c := calls[cDirect]; c.Confidence == nil || *c.Confidence != 1 {
		t.Errorf("matched confidence %+v", c.Confidence)
	}
	// Candidate lists are deduplicated by identity: billing's two
	// InvoicesController routes are distinct, nothing repeats.
	for id, c := range calls {
		seen := map[string]bool{}
		for _, e := range c.Candidates {
			if seen[e] {
				t.Errorf("%s: duplicate candidate %s", id, e)
			}
			seen[e] = true
		}
	}
	if n := count(t, catalog, `SELECT count(*) FROM http_link_endpoints`); n != 7 {
		t.Errorf("%d endpoints stored", n)
	}
	if n := count(t, catalog, `SELECT count(*) FROM http_link_endpoints WHERE identity = $1 AND facts_commit = 'cat1' AND handler_scip = 'scip itemStats'`, statsEP); n != 1 {
		t.Errorf("stats endpoint row missing")
	}
	if n := count(t, catalog, `SELECT count(*) FROM http_link_decisions`); n != 3 {
		t.Errorf("%d decisions cached, want 3 (errors are never cached)", n)
	}
	latest, ok, err := catalog.LatestHTTPLinkRun(context.Background())
	if err != nil || !ok || latest.ID != s.RunID || latest.Status != "completed" || latest.Trigger != "index-links" {
		t.Fatalf("run row %+v ok=%v err=%v", latest, ok, err)
	}
	var stored httplink.Summary
	if err := json.Unmarshal(latest.Summary, &stored); err != nil || stored.Counts != s.Counts || stored.Model.Name != "fake:1" || stored.RunID != latest.ID {
		t.Errorf("stored summary %s: %v", latest.Summary, err)
	}

	// (b) Second run without a cutoff: every decision is reused (the error is
	// asked again, never cached), and the model link becomes possible.
	first := calls
	s2 := run(t, input(members, catalog, dec, 0, false))
	if got := dec.reset(); !reflect.DeepEqual(got, []string{cCatJSON}) {
		t.Errorf("second run asked %v, want only the errored call", got)
	}
	if s2.Decisions != (httplink.Decisions{Reused: 3, Errors: 1}) || s2.Model.Cutoff != nil {
		t.Errorf("second run decisions %+v cutoff %v", s2.Decisions, s2.Model.Cutoff)
	}
	calls = storedCalls(t, catalog)
	if c := calls[cStats]; c.Outcome != "possible" || c.Endpoint != statsEP || c.Class != "ambiguous" {
		t.Errorf("no cutoff: %+v", c)
	}
	for _, id := range []string{cStats, cGetJSON, cShipping} {
		if !calls[id].DecidedAt.Equal(first[id].DecidedAt) || calls[id].Evidence != first[id].Evidence {
			t.Errorf("%s: reused decision changed: %v vs %v", id, calls[id].DecidedAt, first[id].DecidedAt)
		}
	}
	if n := count(t, catalog, `SELECT count(*) FROM http_link_runs`); n != 2 {
		t.Errorf("%d runs", n)
	}
}

// TestLinkReasksOnlyAffectedCalls (c, Ruling R-h): a changed endpoint
// identity re-asks only the calls whose candidate lists hold the old or new
// identity; an endpoint moving lines re-asks nothing and keeps the outcome.
func TestLinkReasksOnlyAffectedCalls(t *testing.T) {
	members, catalog := fixtureWorkspace(t)
	inv := testdb.Scratch(t, "hl_inv")
	storeFacts(t, inv, inventoryCorpus("/inv/stats"), "inv1")
	members = append(members, httplink.Member{Slug: "inventory", DB: inv})
	dec := &fakeDecider{answers: map[string]httpeval.Answer{cStats: choose("catalog-api:admin.go:8", 0.95)}}
	in := input(members, catalog, dec, 0.9, true)

	run(t, in)
	if got := dec.reset(); !reflect.DeepEqual(got, modelCalls) {
		t.Fatalf("first run asked %v", got)
	}
	before := storedCalls(t, catalog)
	const oldID, newID = "inventory|/inv/stats|invStats", "inventory|/inv/statistics|invStats"

	storeFacts(t, inv, inventoryCorpus("/inv/statistics"), "inv2")
	s := run(t, in)
	after := storedCalls(t, catalog)
	var want []string
	for _, id := range modelCalls {
		if contains(before[id].Candidates, oldID) || contains(after[id].Candidates, newID) {
			want = append(want, id)
		}
	}
	sort.Strings(want)
	got := dec.reset()
	t.Logf("re-asked after the route change: %v", got)
	if !reflect.DeepEqual(got, want) || len(want) == 0 || len(want) == len(modelCalls) {
		t.Fatalf("re-asked %v, want %v (a non-empty strict subset of %v)", got, want, modelCalls)
	}
	if s.Decisions.Sent != len(want) || s.Decisions.Reused != len(modelCalls)-len(want) {
		t.Errorf("decisions %+v", s.Decisions)
	}
	if s.Members["inventory"].FactsCommit != "inv2" {
		t.Errorf("members %+v", s.Members)
	}

	// Ruling R-h: admin.go's route moves from line 8 to 10; same member,
	// route and handler, so the cached decision still applies.
	storeFacts(t, members[1].DB, catalogCorpus(t, 2), "cat2")
	s = run(t, in)
	if got := dec.reset(); len(got) != 0 {
		t.Errorf("line move re-asked %v", got)
	}
	if s.Decisions.Sent != 0 || s.Decisions.Reused != len(modelCalls) {
		t.Errorf("line move decisions %+v", s.Decisions)
	}
	moved := storedCalls(t, catalog)
	if c := moved[cStats]; c.Outcome != "model_linked" || c.Endpoint != statsEP || !c.DecidedAt.Equal(after[cStats].DecidedAt) {
		t.Errorf("line move changed the outcome: %+v", c)
	}
	if n := count(t, catalog, `SELECT count(*) FROM http_link_endpoints WHERE identity = $1 AND line = 10 AND facts_commit = 'cat2'`, statsEP); n != 1 {
		t.Error("moved endpoint row not at line 10")
	}
}

func contains(xs []string, x string) bool {
	for _, s := range xs {
		if s == x {
			return true
		}
	}
	return false
}

// TestLinkMembers: a member without facts is listed and contributes nothing
// (d); a member left out of Input.Members has no rows (e).
func TestLinkMembers(t *testing.T) {
	members, catalog := fixtureWorkspace(t)
	legacy := testdb.Scratch(t, "hl_leg")
	all := append(append([]httplink.Member(nil), members...), httplink.Member{Slug: "legacy", DB: legacy})
	dec := &fakeDecider{}
	s := run(t, input(all, catalog, dec, 0, false))
	if !s.Members["legacy"].NoFacts || len(s.Members) != 4 {
		t.Errorf("members %+v", s.Members)
	}
	if n := count(t, catalog, `SELECT count(*) FROM http_link_calls WHERE repo = 'legacy'`) +
		count(t, catalog, `SELECT count(*) FROM http_link_endpoints WHERE repo = 'legacy'`); n != 0 {
		t.Errorf("legacy rows: %d", n)
	}

	// storefront removed: its calls go; the other members' endpoints stay.
	s = run(t, input(members[1:], catalog, dec, 0, false))
	if _, ok := s.Members["storefront"]; ok {
		t.Errorf("removed member listed: %+v", s.Members)
	}
	if n := count(t, catalog, `SELECT count(*) FROM http_link_calls WHERE repo = 'storefront'`); n != 0 {
		t.Errorf("%d storefront calls remain", n)
	}
	if n := count(t, catalog, `SELECT count(*) FROM http_link_endpoints`); n != 7 {
		t.Errorf("%d endpoints", n)
	}
	if s.Counts != (httplink.Counts{}) {
		t.Errorf("counts without callers %+v", s.Counts)
	}
}

// TestLinkUnreadableMembers (FR-016a): a member whose schema lacks the HTTP
// fact tables, and an active member that is not ready (no pool), are listed
// as without facts; the rest still link.
func TestLinkUnreadableMembers(t *testing.T) {
	members, catalog := fixtureWorkspace(t)
	unmigrated := testdb.Scratch(t, "hl_unmig")
	if _, err := unmigrated.Pool.Exec(context.Background(),
		`DROP TABLE http_endpoints, http_calls, http_config_values, http_facts_meta`); err != nil {
		t.Fatal(err)
	}
	all := append(append([]httplink.Member(nil), members...),
		httplink.Member{Slug: "unmigrated", DB: unmigrated}, httplink.Member{Slug: "not-ready"})
	s := run(t, input(all, catalog, &fakeDecider{}, 0, false))
	for _, slug := range []string{"unmigrated", "not-ready"} {
		if !s.Members[slug].NoFacts {
			t.Errorf("%s not listed without facts: %+v", slug, s.Members)
		}
	}
	if s.Members["storefront"].FactsCommit != "sf1" || s.Counts.Matched == 0 {
		t.Errorf("the other members did not link: %+v %+v", s.Members, s.Counts)
	}
}

// TestLinkModelUnavailable (f): a digest error completes the run with every
// unsettled call unresolved model_unavailable and no decider call.
func TestLinkModelUnavailable(t *testing.T) {
	members, catalog := fixtureWorkspace(t)
	for _, tc := range []struct {
		err    error
		reason string
	}{
		{fmt.Errorf("tags: %w", httplink.ErrCannotConnect), "cannot connect"},
		{fmt.Errorf("model: %w", httplink.ErrModelNotFound), "model not found"},
	} {
		dec := &fakeDecider{}
		in := input(members, catalog, dec, 0.9, true)
		in.Digest = func(context.Context, httplink.DeciderSettings) (string, error) { return "", tc.err }
		s := run(t, in)
		if got := dec.reset(); len(got) != 0 {
			t.Errorf("%s: decider asked %v", tc.reason, got)
		}
		if s.Model.Available || !s.Model.Enabled || s.Model.Reason != tc.reason || s.ModelText() != "unavailable: "+tc.reason || s.Model.Cutoff != nil {
			t.Errorf("model %+v", s.Model)
		}
		if s.Counts != (httplink.Counts{Matched: 4, Unresolved: 4, External: 1}) {
			t.Errorf("counts %+v", s.Counts)
		}
		calls := storedCalls(t, catalog)
		for _, id := range modelCalls {
			if c := calls[id]; c.Outcome != "unresolved" || c.Note != "model_unavailable" || c.Evidence != "" {
				t.Errorf("%s: %+v", id, c)
			}
		}
	}
}

// TestLinkBreaker (g): three consecutive timeouts trip the breaker; the rest
// of the run's unsettled calls are unresolved model_unavailable.
func TestLinkBreaker(t *testing.T) {
	members, catalog := fixtureWorkspace(t)
	timeout := httpeval.Answer{Err: fmt.Errorf("autotrust: %w", context.DeadlineExceeded)}
	dec := &fakeDecider{answers: map[string]httpeval.Answer{cCatJSON: timeout, cGetJSON: timeout, cShipping: timeout, cStats: timeout}}
	s := run(t, input(members, catalog, dec, 0.9, true))
	asked := dec.reset()
	if len(asked) != 3 {
		t.Fatalf("asked %v, want 3 before the breaker trips", asked)
	}
	if s.Model.Available || s.Model.Reason != httplink.TrippedReason || s.Decisions.Errors != 3 || s.Decisions.Sent != 0 {
		t.Errorf("model %+v decisions %+v", s.Model, s.Decisions)
	}
	calls := storedCalls(t, catalog)
	timeouts, unavailable := 0, 0
	for _, id := range modelCalls {
		switch calls[id].Note {
		case "no answer within the time limit":
			timeouts++
		case "model_unavailable":
			unavailable++
		default:
			t.Errorf("%s: %+v", id, calls[id])
		}
	}
	if timeouts != 3 || unavailable != 1 {
		t.Errorf("timeouts %d, unavailable %d", timeouts, unavailable)
	}
	if n := count(t, catalog, `SELECT count(*) FROM http_link_decisions`); n != 0 {
		t.Errorf("errors cached: %d", n)
	}
}

// TestLinkModelOff (h, T027): the off switch asks no model and reads no
// digest; unsettled calls are unresolved model_off.
func TestLinkModelOff(t *testing.T) {
	members, catalog := fixtureWorkspace(t)
	dec := &fakeDecider{}
	digests := 0
	in := input(members, catalog, dec, 0.9, true)
	in.Decider.On = false
	in.Digest = func(context.Context, httplink.DeciderSettings) (string, error) { digests++; return "d", nil }
	s := run(t, in)
	if got := dec.reset(); len(got) != 0 || digests != 0 {
		t.Fatalf("asked %v, digests %d", got, digests)
	}
	if s.Model.Enabled || s.ModelText() != "off" || s.Counts.Unresolved != 4 {
		t.Errorf("summary %+v", s)
	}
	for _, id := range modelCalls {
		if c := storedCalls(t, catalog)[id]; c.Note != "model_off" {
			t.Errorf("%s: %+v", id, c)
		}
	}
}

// TestLinkFailureRecorded (Ruling R-i): a failing step leaves the previous
// link set intact and adds one failed run row carrying the error and its id.
func TestLinkFailureRecorded(t *testing.T) {
	members, catalog := fixtureWorkspace(t)
	dec := &fakeDecider{}
	run(t, input(members, catalog, dec, 0, false))
	calls := count(t, catalog, `SELECT count(*) FROM http_link_calls`)
	endpoints := count(t, catalog, `SELECT count(*) FROM http_link_endpoints`)
	decisions := count(t, catalog, `SELECT count(*) FROM http_link_decisions`)

	broken := testdb.Scratch(t, "hl_brk")
	broken.Close() // loading its facts fails
	failing := append(append([]httplink.Member(nil), members...), httplink.Member{Slug: "broken", DB: broken})
	_, err := httplink.Run(context.Background(), input(failing, catalog, dec, 0, false))
	if err == nil || !strings.Contains(err.Error(), "broken") {
		t.Fatalf("Run error = %v, want the load failure", err)
	}
	if count(t, catalog, `SELECT count(*) FROM http_link_calls`) != calls ||
		count(t, catalog, `SELECT count(*) FROM http_link_endpoints`) != endpoints ||
		count(t, catalog, `SELECT count(*) FROM http_link_decisions`) != decisions {
		t.Error("a failed step changed the link set")
	}
	if n := count(t, catalog, `SELECT count(*) FROM http_link_runs`); n != 2 {
		t.Errorf("%d runs, want 2", n)
	}
	latest, ok, err2 := catalog.LatestHTTPLinkRun(context.Background())
	if err2 != nil || !ok || latest.Status != "failed" || latest.Trigger != "index-links" {
		t.Fatalf("latest %+v ok=%v err=%v", latest, ok, err2)
	}
	var stored httplink.Summary
	if err := json.Unmarshal(latest.Summary, &stored); err != nil || stored.RunID != latest.ID ||
		stored.Workspace != "http-demo" || !strings.Contains(stored.Error, "broken") {
		t.Errorf("failed summary %s: %v", latest.Summary, err)
	}
}

// TestLinkCacheSurvivesModelOffAndDown (Ruling R-l): runs with the model off
// or unavailable keep the decision cache, so the next run with the model
// reuses every decision and gives the same outcomes.
func TestLinkCacheSurvivesModelOffAndDown(t *testing.T) {
	members, catalog := fixtureWorkspace(t)
	dec := &fakeDecider{answers: map[string]httpeval.Answer{
		cStats:   choose("catalog-api:admin.go:8", 0.95),
		cGetJSON: choose("billing-api:Program.cs:6", 0.5),
	}}
	in := input(members, catalog, dec, 0.9, true)
	s1 := run(t, in)
	dec.reset()
	first := storedCalls(t, catalog)
	cachedRows := count(t, catalog, `SELECT count(*) FROM http_link_decisions`)
	if s1.Decisions.Sent != len(modelCalls) || cachedRows != len(modelCalls) {
		t.Fatalf("first run decisions %+v, %d cached", s1.Decisions, cachedRows)
	}

	off := in
	off.Decider.On = false
	run(t, off)
	if n := count(t, catalog, `SELECT count(*) FROM http_link_decisions`); n != cachedRows {
		t.Fatalf("model off left %d decisions, want %d", n, cachedRows)
	}

	down := in
	down.Digest = func(context.Context, httplink.DeciderSettings) (string, error) {
		return "", fmt.Errorf("tags: %w", httplink.ErrCannotConnect)
	}
	s3 := run(t, down)
	if s3.Decisions.Sent != 0 || s3.Model.Available {
		t.Errorf("model down run %+v %+v", s3.Decisions, s3.Model)
	}
	if n := count(t, catalog, `SELECT count(*) FROM http_link_decisions`); n != cachedRows {
		t.Fatalf("model down left %d decisions, want %d", n, cachedRows)
	}

	s4 := run(t, in)
	if got := dec.reset(); len(got) != 0 {
		t.Errorf("fourth run asked %v", got)
	}
	if s4.Decisions != (httplink.Decisions{Reused: len(modelCalls)}) || s4.Counts != s1.Counts {
		t.Errorf("fourth run %+v %+v, first %+v", s4.Decisions, s4.Counts, s1.Counts)
	}
	for id, c := range storedCalls(t, catalog) {
		f := first[id]
		reused := contains(modelCalls, id) // a cached decision keeps its time
		if c.Outcome != f.Outcome || c.Endpoint != f.Endpoint || c.Note != f.Note || reused && !c.DecidedAt.Equal(f.DecidedAt) {
			t.Errorf("%s: %+v, first run %+v", id, c, f)
		}
	}
}
