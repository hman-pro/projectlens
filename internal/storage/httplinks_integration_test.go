//go:build integration

package storage_test

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/hman-pro/projectlens/internal/httpeval"
	"github.com/hman-pro/projectlens/internal/storage"
)

func linkEndpoints(n int) []storage.HTTPLinkEndpointRow {
	var out []storage.HTTPLinkEndpointRow
	for i := 0; i < n; i++ {
		id := string(rune('a' + i))
		out = append(out, storage.HTTPLinkEndpointRow{
			Identity: "m|/x/" + id + "|h" + id, Repo: "m", Language: "go", Methods: []string{"GET"},
			Norm: "/x/" + id, ShownTemplate: "/x/" + id, ShownHandler: "h" + id,
			FilePath: "a.go", Line: i + 1, FactsCommit: "c",
		})
	}
	return out
}

func linkCalls(n int) []storage.HTTPLinkCallRow {
	var out []storage.HTTPLinkCallRow
	f := 0.8
	for i := 0; i < n; i++ {
		out = append(out, storage.HTTPLinkCallRow{
			Repo: "w", FilePath: "c.go", Line: i + 1, SymbolName: "Fn", SymbolScip: "s", Language: "go",
			Method: "GET", URLExpr: "/x/a", Outcome: "possible", EndpointIdentity: "m|/x/a|ha",
			Provenance: "http_model", ConfidenceClass: "ambiguous", Confidence: &f,
			Model: "mm", ModelDigest: "dd", Evidence: "ev", FactsCommit: "c",
			DecidedAt:  time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
			Candidates: []string{"m|/x/a|ha", "m|/x/b|hb"},
		})
	}
	out = append(out, storage.HTTPLinkCallRow{
		Repo: "w", FilePath: "d.go", Line: 1, SymbolName: "<top-level>", Language: "go", Method: "GET",
		URLExpr: "/q", Outcome: "unresolved", ModelNote: "none", FactsCommit: "c", DecidedAt: time.Now(),
	})
	return out
}

func decision(key string) storage.HTTPDecisionRow {
	return storage.HTTPDecisionRow{Key: key, Choice: "m|/x/a|ha", Score: 0.9, Model: "mm", ModelDigest: "dd",
		Material: "mat", DecidedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
}

func run(trigger string) storage.HTTPLinkRun {
	return storage.HTTPLinkRun{StartedAt: time.Now(), CompletedAt: time.Now(), Trigger: trigger, Status: "completed",
		Summary: json.RawMessage(`{"ok":true}`)}
}

func countRows(t *testing.T, db *storage.DB, table string) int {
	t.Helper()
	var n int
	if err := db.Pool.QueryRow(context.Background(), `SELECT count(*) FROM `+table).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestReplaceHTTPLinksReplacesAndPrunes(t *testing.T) {
	_, db := migrateScratchCatalog(t)
	ctx := context.Background()
	if _, ok, err := db.LatestHTTPLinkRun(ctx); err != nil || ok {
		t.Fatalf("latest on empty: ok=%v err=%v", ok, err)
	}
	set := storage.HTTPLinkSet{Endpoints: linkEndpoints(3), Calls: linkCalls(2),
		Decisions: []storage.HTTPDecisionRow{decision("k1"), decision("k2")}}
	id1, err := db.ReplaceHTTPLinks(ctx, set, run("bootstrap"))
	if err != nil {
		t.Fatal(err)
	}
	if countRows(t, db, "http_link_endpoints") != 3 || countRows(t, db, "http_link_calls") != 3 ||
		countRows(t, db, "http_link_candidates") != 4 || countRows(t, db, "http_link_decisions") != 2 {
		t.Fatal("unexpected counts after first replace")
	}
	// Endpoint round trip, nullable handler_scip.
	var methods []string
	var scip *string
	if err := db.Pool.QueryRow(ctx, `SELECT methods, handler_scip FROM http_link_endpoints WHERE identity='m|/x/a|ha'`).Scan(&methods, &scip); err != nil ||
		!reflect.DeepEqual(methods, []string{"GET"}) || scip != nil {
		t.Fatalf("endpoint: %v %v %v", methods, scip, err)
	}
	// Candidates in rank order.
	rows, err := db.Pool.Query(ctx, `SELECT c.endpoint_identity FROM http_link_candidates c JOIN http_link_calls k ON k.id=c.call_id WHERE k.line=1 ORDER BY rank`)
	if err != nil {
		t.Fatal(err)
	}
	var cands []string
	for rows.Next() {
		var s string
		_ = rows.Scan(&s)
		cands = append(cands, s)
	}
	rows.Close()
	if !reflect.DeepEqual(cands, []string{"m|/x/a|ha", "m|/x/b|hb"}) {
		t.Fatalf("candidates %v", cands)
	}
	// Unresolved row stores NULLs.
	var prov *string
	if err := db.Pool.QueryRow(ctx, `SELECT provenance FROM http_link_calls WHERE outcome='unresolved'`).Scan(&prov); err != nil || prov != nil {
		t.Fatalf("unresolved provenance %v %v", prov, err)
	}
	got, err := db.LookupHTTPDecisions(ctx, []string{"k1", "k2", "nope"})
	if err != nil || len(got) != 2 || got["k1"].Choice != "m|/x/a|ha" || got["k1"].Score < 0.89 {
		t.Fatalf("lookup: %+v %v", got, err)
	}
	if got, err := db.LookupHTTPDecisions(ctx, nil); err != nil || len(got) != 0 {
		t.Fatalf("lookup nil: %v %v", got, err)
	}

	// Second replace: smaller set, only k2 used; k1 pruned, k3 added.
	set2 := storage.HTTPLinkSet{Endpoints: linkEndpoints(1), Calls: linkCalls(0),
		Decisions: []storage.HTTPDecisionRow{decision("k2"), decision("k3")}, PruneDecisions: true}
	id2, err := db.ReplaceHTTPLinks(ctx, set2, run("reindex"))
	if err != nil || id2 <= id1 {
		t.Fatalf("second: id=%d err=%v", id2, err)
	}
	if countRows(t, db, "http_link_endpoints") != 1 || countRows(t, db, "http_link_calls") != 1 || countRows(t, db, "http_link_candidates") != 0 {
		t.Fatal("leftovers after second replace")
	}
	got, _ = db.LookupHTTPDecisions(ctx, []string{"k1", "k2", "k3"})
	if _, has := got["k1"]; has || len(got) != 2 {
		t.Fatalf("decisions after prune: %v", got)
	}
	if time.Since(got["k2"].UsedAt) > time.Minute || got["k2"].DecidedAt.Year() != 2026 {
		t.Fatalf("used/decided: %+v", got["k2"])
	}
	latest, ok, err := db.LatestHTTPLinkRun(ctx)
	if err != nil || !ok || latest.ID != id2 || latest.Trigger != "reindex" || latest.Status != "completed" {
		t.Fatalf("latest: %+v ok=%v err=%v", latest, ok, err)
	}

	// Runs: only the latest 20 kept.
	for i := 0; i < 24; i++ {
		if _, err := db.ReplaceHTTPLinks(ctx, storage.HTTPLinkSet{}, run("index-links")); err != nil {
			t.Fatal(err)
		}
	}
	if n := countRows(t, db, "http_link_runs"); n != 20 {
		t.Fatalf("runs kept: %d", n)
	}
	// A failing set rolls everything back.
	bad := storage.HTTPLinkSet{Endpoints: linkEndpoints(2), Calls: []storage.HTTPLinkCallRow{{Repo: "w", Outcome: "bogus"}}}
	before := countRows(t, db, "http_link_runs")
	if _, err := db.ReplaceHTTPLinks(ctx, bad, run("x")); err == nil {
		t.Fatal("bad set accepted")
	}
	if countRows(t, db, "http_link_endpoints") != 0 || countRows(t, db, "http_link_runs") != before {
		t.Fatal("failed replace was not rolled back")
	}
}

func TestReplaceHTTPLinksLargeSet(t *testing.T) {
	_, db := migrateScratchCatalog(t)
	ctx := context.Background()
	set := storage.HTTPLinkSet{Endpoints: linkEndpoints(5), Calls: linkCalls(9000)}
	if _, err := db.ReplaceHTTPLinks(ctx, set, run("bootstrap")); err != nil {
		t.Fatal(err)
	}
	if countRows(t, db, "http_link_calls") != 9001 || countRows(t, db, "http_link_candidates") != 18000 {
		t.Fatal("large set counts")
	}
}

func TestReplaceHTTPLinksReaderNeverSeesMix(t *testing.T) {
	_, db := migrateScratchCatalog(t)
	ctx := context.Background()
	if _, err := db.ReplaceHTTPLinks(ctx, storage.HTTPLinkSet{Endpoints: linkEndpoints(2), Calls: linkCalls(1)}, run("a")); err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		for {
			select {
			case <-stop:
				done <- nil
				return
			default:
			}
			var n int
			if err := db.Pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM http_link_endpoints) + (SELECT count(*) FROM http_link_calls)`).Scan(&n); err != nil {
				done <- err
				return
			}
			if n != 4 && n != 12 {
				done <- &mixError{n}
				return
			}
		}
	}()
	for i := 0; i < 20; i++ {
		set := storage.HTTPLinkSet{Endpoints: linkEndpoints(2), Calls: linkCalls(1)}
		if i%2 == 0 {
			set = storage.HTTPLinkSet{Endpoints: linkEndpoints(5), Calls: linkCalls(6)}
		}
		if _, err := db.ReplaceHTTPLinks(ctx, set, run("b")); err != nil {
			t.Fatal(err)
		}
	}
	close(stop)
	if err := <-done; err != nil {
		t.Fatalf("reader: %v", err)
	}
}

func TestLockHTTPLinksSerialises(t *testing.T) {
	_, db := migrateScratchCatalog(t)
	ctx := context.Background()
	rel1, err := db.LockHTTPLinks(ctx)
	if err != nil {
		t.Fatal(err)
	}
	acquired := make(chan func(), 1)
	go func() {
		rel2, err := db.LockHTTPLinks(ctx)
		if err != nil {
			t.Error(err)
			acquired <- func() {}
			return
		}
		acquired <- rel2
	}()
	select {
	case <-acquired:
		t.Fatal("second lock acquired while first held")
	case <-time.After(300 * time.Millisecond):
	}
	rel1()
	select {
	case rel2 := <-acquired:
		rel2()
	case <-time.After(5 * time.Second):
		t.Fatal("second lock not acquired after release")
	}
}

// summaryRunID is the run_id stored in a run's summary JSON.
func summaryRunID(t *testing.T, r storage.HTTPLinkRun) int64 {
	t.Helper()
	var s struct {
		RunID *int64 `json:"run_id"`
	}
	if err := json.Unmarshal(r.Summary, &s); err != nil || s.RunID == nil {
		t.Fatalf("summary %s: run_id missing (%v)", r.Summary, err)
	}
	return *s.RunID
}

// TestHTTPLinkRunSummaryCarriesRunID (Ruling R-j): the stored summary's
// run_id is the run row's id, other keys kept.
func TestHTTPLinkRunSummaryCarriesRunID(t *testing.T) {
	_, db := migrateScratchCatalog(t)
	ctx := context.Background()
	r := run("index-links")
	r.Summary = json.RawMessage(`{"workspace":"w","run_id":0,"counts":{"matched":1}}`)
	id, err := db.ReplaceHTTPLinks(ctx, storage.HTTPLinkSet{}, r)
	if err != nil {
		t.Fatal(err)
	}
	latest, _, err := db.LatestHTTPLinkRun(ctx)
	if err != nil || latest.ID != id || summaryRunID(t, latest) != id {
		t.Fatalf("latest %+v id %d err %v", latest, id, err)
	}
	var s map[string]json.RawMessage
	_ = json.Unmarshal(latest.Summary, &s)
	if string(s["workspace"]) != `"w"` || string(s["counts"]) != `{"matched": 1}` && string(s["counts"]) != `{"matched":1}` {
		t.Errorf("summary keys lost: %s", latest.Summary)
	}
	// An empty summary still gets the run id.
	id2, err := db.ReplaceHTTPLinks(ctx, storage.HTTPLinkSet{}, storage.HTTPLinkRun{StartedAt: time.Now(), CompletedAt: time.Now(), Trigger: "x", Status: "completed"})
	if err != nil {
		t.Fatal(err)
	}
	latest, _, _ = db.LatestHTTPLinkRun(ctx)
	if summaryRunID(t, latest) != id2 {
		t.Errorf("empty summary run id: %s", latest.Summary)
	}
}

// TestRecordFailedHTTPLinkRun (Ruling R-i): a failed run is one runs row
// with status failed and its run_id; the link set and decisions stay; runs
// beyond 20 are pruned.
func TestRecordFailedHTTPLinkRun(t *testing.T) {
	_, db := migrateScratchCatalog(t)
	ctx := context.Background()
	set := storage.HTTPLinkSet{Endpoints: linkEndpoints(3), Calls: linkCalls(2), Decisions: []storage.HTTPDecisionRow{decision("k1")}}
	if _, err := db.ReplaceHTTPLinks(ctx, set, run("bootstrap")); err != nil {
		t.Fatal(err)
	}
	r := run("index-links")
	r.Status = "completed" // ignored: a recorded failure is always failed
	r.Summary = json.RawMessage(`{"error":"boom"}`)
	id, err := db.RecordFailedHTTPLinkRun(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	latest, _, err := db.LatestHTTPLinkRun(ctx)
	if err != nil || latest.ID != id || latest.Status != "failed" || latest.Trigger != "index-links" || summaryRunID(t, latest) != id {
		t.Fatalf("failed run %+v err %v", latest, err)
	}
	if countRows(t, db, "http_link_endpoints") != 3 || countRows(t, db, "http_link_calls") != 3 ||
		countRows(t, db, "http_link_candidates") != 4 || countRows(t, db, "http_link_decisions") != 1 {
		t.Fatal("a failed run touched the link set")
	}
	for i := 0; i < 22; i++ {
		if _, err := db.RecordFailedHTTPLinkRun(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	if n := countRows(t, db, "http_link_runs"); n != 20 {
		t.Fatalf("runs kept: %d", n)
	}
}

// TestReplaceHTTPLinksKeepsCacheWithoutPrune (Ruling R-l): a run that
// computed no cache keys (model off or unavailable) upserts what it used and
// prunes nothing.
func TestReplaceHTTPLinksKeepsCacheWithoutPrune(t *testing.T) {
	_, db := migrateScratchCatalog(t)
	ctx := context.Background()
	if _, err := db.ReplaceHTTPLinks(ctx, storage.HTTPLinkSet{
		Decisions: []storage.HTTPDecisionRow{decision("k1"), decision("k2")}, PruneDecisions: true}, run("a")); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ReplaceHTTPLinks(ctx, storage.HTTPLinkSet{Calls: linkCalls(1)}, run("off")); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, db, "http_link_decisions"); n != 2 {
		t.Fatalf("decisions after a run without prune: %d, want 2", n)
	}
	if _, err := db.ReplaceHTTPLinks(ctx, storage.HTTPLinkSet{Decisions: []storage.HTTPDecisionRow{decision("k3")}}, run("b")); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, db, "http_link_decisions"); n != 3 {
		t.Fatalf("decisions after an upsert without prune: %d, want 3", n)
	}
}

// TestHTTPLinkRunNullSummary: a JSON null summary is stored as an object
// with the run id, not a panic.
func TestHTTPLinkRunNullSummary(t *testing.T) {
	_, db := migrateScratchCatalog(t)
	ctx := context.Background()
	r := run("x")
	r.Summary = json.RawMessage(`null`)
	id, err := db.RecordFailedHTTPLinkRun(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	latest, _, _ := db.LatestHTTPLinkRun(ctx)
	if summaryRunID(t, latest) != id {
		t.Errorf("summary %s", latest.Summary)
	}
	if _, err := db.ReplaceHTTPLinks(ctx, storage.HTTPLinkSet{}, r); err != nil {
		t.Fatal(err)
	}
	r.Summary = json.RawMessage(`[1]`)
	if _, err := db.ReplaceHTTPLinks(ctx, storage.HTTPLinkSet{}, r); err == nil {
		t.Error("a non-object summary was accepted")
	}
}

// TestHTTPLinkPathFactsRoundTrip: the path state, source, source name,
// pattern and placed repo of a call, and the raw template of an endpoint,
// survive a replace and a read; a row with none reads back as unresolved
// with source unknown (rows written before c003), and the CHECKs reject
// values outside the sets.
func TestHTTPLinkPathFactsRoundTrip(t *testing.T) {
	_, db := migrateScratchCatalog(t)
	ctx := context.Background()
	ep := linkEndpoints(1)[0]
	ep.Template = "/x/{a:path}"
	call := func(line int) storage.HTTPLinkCallRow {
		return storage.HTTPLinkCallRow{Repo: "w", FilePath: "c.go", Line: line, SymbolName: "Fn", Language: "go",
			Method: "GET", URLExpr: "/q", Outcome: "unresolved", FactsCommit: "c", DecidedAt: time.Now()}
	}
	full := call(1)
	full.PathState, full.PathSource, full.PathSourceName, full.PlacedRepo = "partial", "parameter", "base", "api"
	full.PathPatterns, full.PathOpenReason = []string{"/x/*"}, "unknown_binding"
	several := call(3)
	several.PathState, several.PathPatterns, several.PathValues = "several", []string{"/x/a", "/x/b"}, 2
	bare := call(2) // as written by a producer that sets none
	set := storage.HTTPLinkSet{Endpoints: []storage.HTTPLinkEndpointRow{ep, linkEndpoints(2)[1]}, Calls: []storage.HTTPLinkCallRow{full, bare, several}}
	if _, err := db.ReplaceHTTPLinks(ctx, set, run("t")); err != nil {
		t.Fatal(err)
	}
	var calls []storage.HTTPLinkCallRow
	var eps []storage.HTTPLinkEndpointRow
	if err := db.HTTPLinkSnapshot(ctx, func(r *storage.HTTPLinkReader) error {
		var err error
		if calls, err = r.HTTPLinkCallsByRepo(ctx, "w"); err != nil {
			return err
		}
		eps, err = r.HTTPLinkEndpointsByRepo(ctx, "m")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 3 || calls[0].PathState != "partial" || calls[0].PathSource != "parameter" || calls[0].PathSourceName != "base" ||
		!slices.Equal(calls[0].PathPatterns, []string{"/x/*"}) || calls[0].PathOpenReason != "unknown_binding" || calls[0].PathValues != 0 || calls[0].PlacedRepo != "api" {
		t.Errorf("full call %+v", calls)
	}
	if calls[1].PathState != "unresolved" || calls[1].PathSource != "unknown" || len(calls[1].PathPatterns) != 0 || calls[1].PathValues != 0 || calls[1].PathOpenReason != "" || calls[1].PlacedRepo != "" {
		t.Errorf("bare call reads %+v", calls[1])
	}
	if calls[2].PathState != "several" || !slices.Equal(calls[2].PathPatterns, []string{"/x/a", "/x/b"}) || calls[2].PathValues != 2 {
		t.Errorf("closed call reads %+v", calls[2])
	}
	if len(eps) != 2 || eps[0].Template != "/x/{a:path}" || eps[1].Template != "" {
		t.Errorf("endpoint templates %+v", eps)
	}
	// A row written before the migration has NULLs.
	if _, err := db.Pool.Exec(ctx, `UPDATE http_link_calls SET path_state = NULL, path_source = NULL`); err != nil {
		t.Fatal(err)
	}
	var old []storage.HTTPLinkCallRow
	if err := db.HTTPLinkSnapshot(ctx, func(r *storage.HTTPLinkReader) error {
		var err error
		old, err = r.HTTPLinkCallsByRepo(ctx, "w")
		return err
	}); err != nil || old[0].PathState != "unresolved" || old[0].PathSource != "unknown" {
		t.Errorf("NULL reads %+v err %v", old, err)
	}
	for _, bad := range []string{`path_state = 'bogus'`, `path_source = 'bogus'`, `path_open_reason = 'bogus'`} {
		if _, err := db.Pool.Exec(ctx, `UPDATE http_link_calls SET `+bad); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
}

// TestNotRuledOutCandidates: the query pre-filters the calls that may reach
// an endpoint (spec 010 FR-001, FR-002); the Go rule decides the rest.
func TestNotRuledOutCandidates(t *testing.T) {
	_, db := migrateScratchCatalog(t)
	ctx := context.Background()
	ep := func(repo, norm string, methods ...string) storage.HTTPLinkEndpointRow {
		return storage.HTTPLinkEndpointRow{Identity: repo + "|" + norm, Repo: repo, Language: "go", Methods: methods,
			Norm: norm, ShownTemplate: norm, Template: norm, ShownHandler: "h", FilePath: "h.go", Line: 1, FactsCommit: "c"}
	}
	target := ep("api", "/items/{}", "GET")
	other := ep("api", "/other", "GET")
	call := func(repo string, line int, method, outcome, state, placed, ident string, cands ...string) storage.HTTPLinkCallRow {
		c := storage.HTTPLinkCallRow{Repo: repo, FilePath: "c.py", Line: line, SymbolName: "f", Language: "python",
			Method: method, URLExpr: "x", Outcome: outcome, EndpointIdentity: ident, FactsCommit: "c",
			DecidedAt: time.Now(), Candidates: cands, PathState: state, PathPatterns: []string{"*"}, PlacedRepo: placed}
		if outcome != "unresolved" {
			c.Provenance, c.ConfidenceClass = "http_rule", "inferred"
		}
		if outcome == "external" {
			c.ExternalHost = "x.example.com"
		}
		return c
	}
	set := storage.HTTPLinkSet{
		Endpoints: []storage.HTTPLinkEndpointRow{target, other},
		Calls: []storage.HTTPLinkCallRow{
			call("web", 1, "GET", "unresolved", "unresolved", "", "", other.Identity),                             // in
			call("web", 2, "?", "unresolved", "partial", "", ""),                                                  // in (unknown method)
			call("web", 3, "POST", "unresolved", "unresolved", "", "", other.Identity),                            // method mismatch
			call("web", 4, "GET", "unresolved", "resolved", "", "", other.Identity),                               // resolved
			call("web", 5, "GET", "external", "unresolved", "", ""),                                               // external
			call("web", 6, "GET", "unresolved", "unresolved", "billing", "", other.Identity),                      // placed elsewhere
			call("web", 7, "GET", "unresolved", "unresolved", "api", "", other.Identity),                          // placed here: in
			call("web", 8, "GET", "unresolved", "unresolved", "", "", target.Identity, other.Identity),            // lists target
			call("web", 9, "GET", "possible", "unresolved", "", target.Identity, target.Identity, other.Identity), // linked to target
			call("zed", 10, "GET", "possible", "resolved", "", other.Identity, other.Identity, target.Identity),   // elsewhere, lists target: in
			call("zed", 11, "GET", "model_linked", "partial", "", other.Identity, other.Identity),                 // elsewhere, not listing, partial: in
			call("zed", 12, "GET", "possible", "resolved", "", other.Identity, other.Identity),                    // elsewhere, not listing, resolved
			call("zed", 13, "POST", "possible", "resolved", "", other.Identity, other.Identity, target.Identity),  // elsewhere, lists target, method ignored: in
		},
	}
	if _, err := db.ReplaceHTTPLinks(ctx, set, storage.HTTPLinkRun{StartedAt: time.Now(), CompletedAt: time.Now(),
		Trigger: "t", Status: "completed", Summary: json.RawMessage(`{}`)}); err != nil {
		t.Fatal(err)
	}
	lines := func(rows []storage.HTTPLinkCallRow) []int {
		var out []int
		for _, r := range rows {
			out = append(out, r.Line)
		}
		return out
	}
	err := db.HTTPLinkSnapshot(ctx, func(r *storage.HTTPLinkReader) error {
		rows, err := r.NotRuledOutCandidates(ctx, target, "")
		if err != nil {
			t.Fatal(err)
		}
		if got, want := lines(rows), []int{1, 2, 7, 10, 11, 13}; !reflect.DeepEqual(got, want) {
			t.Errorf("candidates = %v, want %v", got, want)
		}
		for _, c := range rows {
			if c.Line == 10 && (!c.ListsEndpoint || c.EndpointIdentity != other.Identity) {
				t.Errorf("call 10 = %+v, want ListsEndpoint and its link target", c)
			}
			if c.Line == 1 && c.ListsEndpoint {
				t.Errorf("call 1 = %+v, does not list the target", c)
			}
		}
		rows, err = r.NotRuledOutCandidates(ctx, target, "zed")
		if err != nil || !reflect.DeepEqual(lines(rows), []int{10, 11, 13}) {
			t.Errorf("repo zed: %v %v", lines(rows), err)
		}

		// The SQL pre-filter must not drift from the deciding function: for
		// every endpoint, CannotRuleOut over every stored call (candidates
		// read in full) selects exactly what CannotRuleOut over the query's
		// rows selects.
		for _, e := range []storage.HTTPLinkEndpointRow{target, other} {
			ne := httpeval.NotRuledOutEndpoint{Identity: e.Identity, Member: e.Repo, Methods: e.Methods, Template: e.Template, Norm: e.Norm, Language: e.Language}
			var want, got []int
			for _, repo := range []string{"web", "zed"} {
				all, err := r.HTTPLinkCallsByRepo(ctx, repo)
				if err != nil {
					t.Fatal(err)
				}
				for _, c := range all {
					call := httpeval.NotRuledOutCall{State: c.PathState, Patterns: c.PathPatterns, Closed: c.PathValues > 0, Method: c.Method, Outcome: c.Outcome,
						Endpoint: c.EndpointIdentity, Listed: slices.Contains(c.Candidates, e.Identity), Placed: c.PlacedRepo}
					if httpeval.CannotRuleOut(call, ne) {
						want = append(want, c.Line)
					}
				}
			}
			cands, err := r.NotRuledOutCandidates(ctx, e, "")
			if err != nil {
				t.Fatal(err)
			}
			for _, c := range cands {
				call := httpeval.NotRuledOutCall{State: c.PathState, Patterns: c.PathPatterns, Closed: c.PathValues > 0, Method: c.Method, Outcome: c.Outcome,
					Endpoint: c.EndpointIdentity, Listed: c.ListsEndpoint, Placed: c.PlacedRepo}
				if httpeval.CannotRuleOut(call, ne) {
					got = append(got, c.Line)
				}
			}
			slices.Sort(want)
			slices.Sort(got)
			if !slices.Equal(got, want) {
				t.Errorf("endpoint %s: pre-filtered selection %v, full scan %v", e.Identity, got, want)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestHTTPLinkRunMembersWithoutPathState(t *testing.T) {
	_, db := migrateScratchCatalog(t)
	ctx := context.Background()
	sum := json.RawMessage(`{"members":{
		"v2":{"facts_commit":"c","path_states":{"resolved":1,"partial":0,"unresolved":0},"path_sources":true},
		"v1":{"facts_commit":"c","path_states":{"resolved":1,"partial":0,"unresolved":0},"path_sources":false},
		"old":{"facts_commit":"c"},
		"none":{"no_facts":true}}}`)
	if _, err := db.ReplaceHTTPLinks(ctx, storage.HTTPLinkSet{}, storage.HTTPLinkRun{StartedAt: time.Now(),
		CompletedAt: time.Now(), Trigger: "t", Status: "completed", Summary: sum}); err != nil {
		t.Fatal(err)
	}
	err := db.HTTPLinkSnapshot(ctx, func(r *storage.HTTPLinkReader) error {
		got, err := r.HTTPLinkRunMembersWithoutPathState(ctx)
		if err != nil || !reflect.DeepEqual(got, []string{"old", "v1"}) {
			t.Errorf("members without path state = %v %v, want old and v1", got, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestHTTPLinkRunMembersWithoutValueSets(t *testing.T) {
	_, db := migrateScratchCatalog(t)
	ctx := context.Background()
	sum := json.RawMessage(`{"members":{
		"v3":{"facts_commit":"c","path_states":{},"open_reasons":{},"path_sources":true,"value_sets":true},
		"v2":{"facts_commit":"c","path_states":{},"open_reasons":{},"path_sources":true,"value_sets":false},
		"old":{"facts_commit":"c"},
		"none":{"no_facts":true}}}`)
	if _, err := db.ReplaceHTTPLinks(ctx, storage.HTTPLinkSet{}, storage.HTTPLinkRun{StartedAt: time.Now(),
		CompletedAt: time.Now(), Trigger: "t", Status: "completed", Summary: sum}); err != nil {
		t.Fatal(err)
	}
	err := db.HTTPLinkSnapshot(ctx, func(r *storage.HTTPLinkReader) error {
		got, err := r.HTTPLinkRunMembersWithoutValueSets(ctx)
		if err != nil || !reflect.DeepEqual(got, []string{"old", "v2"}) {
			t.Errorf("members without value sets = %v %v, want old and v2", got, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
