//go:build integration

package storage_test

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/hman-pro/projectlens/internal/storage"
)

func readSeed(t *testing.T, db *storage.DB) {
	t.Helper()
	ep := func(repo, norm, handler, scip string) storage.HTTPLinkEndpointRow {
		return storage.HTTPLinkEndpointRow{Identity: repo + "|" + norm + "|" + handler, Repo: repo, Language: "go",
			Methods: []string{"GET"}, Norm: norm, ShownTemplate: norm, ShownHandler: handler, HandlerScip: scip,
			FilePath: "h.go", Line: 3, FactsCommit: "c1"}
	}
	call := func(repo, file string, line int, outcome, ident, scip string, cands ...string) storage.HTTPLinkCallRow {
		c := storage.HTTPLinkCallRow{Repo: repo, FilePath: file, Line: line, SymbolName: "Fn", SymbolScip: scip,
			Language: "go", Method: "GET", URLExpr: "/x", Outcome: outcome, EndpointIdentity: ident,
			FactsCommit: "c", DecidedAt: time.Now(), Candidates: cands}
		if outcome != "unresolved" {
			c.Provenance, c.ConfidenceClass = "http_rule", "inferred"
		}
		return c
	}
	set := storage.HTTPLinkSet{
		Endpoints: []storage.HTTPLinkEndpointRow{
			ep("api", "/a/{}", "Ctl.GetA", "scip-a"), ep("api", "/b", "GetB", ""), ep("other", "/o", "GetA", "scip-o")},
		Calls: []storage.HTTPLinkCallRow{
			call("web", "z.go", 2, "matched", "api|/a/{}|Ctl.GetA", "s1"),
			call("web", "a.go", 9, "possible", "api|/a/{}|Ctl.GetA", "s2"),
			call("web", "u1.go", 1, "unresolved", "", "s1", "api|/a/{}|Ctl.GetA", "api|/b|GetB"),
			call("web", "u2.go", 1, "unresolved", "", "s1", "api|/b|GetB", "api|/a/{}|Ctl.GetA"),
			call("zed", "u0.go", 1, "unresolved", "", "", "api|/a/{}|Ctl.GetA"),
			call("web", "e.go", 1, "external", "", "s1"),
		},
	}
	set.Calls[5].EndpointIdentity, set.Calls[5].ExternalHost = "", "x.example.com"
	sum, _ := json.Marshal(map[string]any{"counts": map[string]int{"matched": 1},
		"members": map[string]any{"web": map[string]any{"facts_commit": "c"}, "legacy": map[string]any{"no_facts": true}}})
	if _, err := db.ReplaceHTTPLinks(context.Background(), set, storage.HTTPLinkRun{StartedAt: time.Now(),
		CompletedAt: time.Now(), Trigger: "t", Status: "completed", Summary: sum}); err != nil {
		t.Fatal(err)
	}
}

func TestHTTPLinkSnapshotReads(t *testing.T) {
	_, db := migrateScratchCatalog(t)
	ctx := context.Background()
	readSeed(t, db)
	err := db.HTTPLinkSnapshot(ctx, func(r *storage.HTTPLinkReader) error {
		eps, err := r.HTTPLinkEndpointsByRepo(ctx, "api")
		if err != nil || len(eps) != 2 || eps[0].Norm != "/a/{}" || eps[1].HandlerScip != "" {
			t.Errorf("by repo: %+v %v", eps, err)
		}
		for _, arg := range []string{"scip-a", "GetA", "Ctl.GetA"} {
			eps, err = r.HTTPLinkEndpointsByHandler(ctx, "api", arg)
			if err != nil || len(eps) != 1 || eps[0].Identity != "api|/a/{}|Ctl.GetA" {
				t.Errorf("by handler %q: %+v %v", arg, eps, err)
			}
		}
		if eps, _ = r.HTTPLinkEndpointsByHandler(ctx, "", "GetA"); len(eps) != 2 {
			t.Errorf("by handler any repo: %+v", eps)
		}
		if eps, _ = r.HTTPLinkEndpointsByHandler(ctx, "api", "geta"); len(eps) != 0 {
			t.Errorf("case-sensitive: %+v", eps)
		}
		calls, err := r.HTTPLinkCallsToEndpoint(ctx, "api|/a/{}|Ctl.GetA")
		if err != nil || len(calls) != 2 || calls[0].FilePath != "a.go" || calls[1].Outcome != "matched" {
			t.Errorf("calls to: %+v %v", calls, err)
		}
		rows, total, err := r.HTTPUnresolvedForEndpoint(ctx, "api|/a/{}|Ctl.GetA", "", 0)
		if err != nil || total != 3 || len(rows) != 3 || rows[0].Rank != 1 || rows[0].Repo != "web" ||
			rows[1].Repo != "zed" || rows[2].Rank != 2 {
			t.Errorf("unresolved: %+v %d %v", rows, total, err)
		}
		rows, total, _ = r.HTTPUnresolvedForEndpoint(ctx, "api|/a/{}|Ctl.GetA", "", 1)
		if total != 3 || len(rows) != 1 {
			t.Errorf("limit: %d %d", len(rows), total)
		}
		rows, total, _ = r.HTTPUnresolvedForEndpoint(ctx, "api|/a/{}|Ctl.GetA", "zed", 0)
		if total != 1 || len(rows) != 1 || rows[0].Repo != "zed" {
			t.Errorf("repo filter: %+v %d", rows, total)
		}
		calls, err = r.HTTPLinkCallsBySymbol(ctx, "web", "s1")
		if err != nil || len(calls) != 4 {
			t.Errorf("by symbol: %d %v", len(calls), err)
		}
		none, err := r.HTTPLinkRunMembersWithoutFacts(ctx)
		if err != nil || !reflect.DeepEqual(none, []string{"legacy"}) {
			t.Errorf("no facts: %v %v", none, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestHTTPLinkSnapshotRunRows(t *testing.T) {
	_, db := migrateScratchCatalog(t)
	ctx := context.Background()
	err := db.HTTPLinkSnapshot(ctx, func(r *storage.HTTPLinkReader) error {
		if _, ok, err := r.LatestRun(ctx); ok || err != nil {
			t.Errorf("empty latest: %v %v", ok, err)
		}
		if _, ok, err := r.LatestCompletedRun(ctx); ok || err != nil {
			t.Errorf("empty completed: %v %v", ok, err)
		}
		if n, err := r.HTTPLinkRunMembersWithoutFacts(ctx); len(n) != 0 || err != nil {
			t.Errorf("empty no facts: %v %v", n, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	readSeed(t, db)
	if _, err := db.RecordFailedHTTPLinkRun(ctx, storage.HTTPLinkRun{StartedAt: time.Now(), CompletedAt: time.Now(),
		Trigger: "t", Summary: json.RawMessage(`{"error":"boom","members":{"web":{"no_facts":true}}}`)}); err != nil {
		t.Fatal(err)
	}
	_ = db.HTTPLinkSnapshot(ctx, func(r *storage.HTTPLinkReader) error {
		latest, _, _ := r.LatestRun(ctx)
		done, ok, _ := r.LatestCompletedRun(ctx)
		if latest.Status != "failed" || !ok || done.Status != "completed" || done.ID >= latest.ID {
			t.Errorf("latest %+v done %+v", latest, done)
		}
		// Members come from the completed run, not the failed one.
		if n, _ := r.HTTPLinkRunMembersWithoutFacts(ctx); !reflect.DeepEqual(n, []string{"legacy"}) {
			t.Errorf("no facts from failed run: %v", n)
		}
		return nil
	})
}

// u14Seed: web calls api (2 matched, 1 model_linked, 1 possible) and other
// (1 matched) and an external host (2); api calls itself (matched) and
// other (possible); zed has one unresolved call with api candidates.
func u14Seed(t *testing.T, db *storage.DB) {
	t.Helper()
	ep := func(repo, norm, handler string) storage.HTTPLinkEndpointRow {
		return storage.HTTPLinkEndpointRow{Identity: repo + "|" + norm + "|" + handler, Repo: repo, Language: "go",
			Methods: []string{"GET"}, Norm: norm, ShownTemplate: norm, ShownHandler: handler, FilePath: "h.go", Line: 3, FactsCommit: "c1"}
	}
	call := func(repo, file string, line int, outcome, ident string, cands ...string) storage.HTTPLinkCallRow {
		c := storage.HTTPLinkCallRow{Repo: repo, FilePath: file, Line: line, SymbolName: "Fn", Language: "go", Method: "GET",
			URLExpr: "/x", Outcome: outcome, EndpointIdentity: ident, FactsCommit: "c", DecidedAt: time.Now(), Candidates: cands}
		switch outcome {
		case "matched", "model_linked":
			c.Provenance, c.ConfidenceClass = "http_rule", "inferred"
		case "possible":
			c.Provenance, c.ConfidenceClass = "http_rule", "ambiguous"
		case "external":
			c.Provenance, c.ConfidenceClass, c.ExternalHost = "http_rule", "inferred", "x.example.com"
		}
		return c
	}
	const a, b, o = "api|/a|A", "api|/b|B", "other|/o|O"
	set := storage.HTTPLinkSet{
		Endpoints: []storage.HTTPLinkEndpointRow{ep("api", "/a", "A"), ep("api", "/b", "B"), ep("other", "/o", "O")},
		Calls: []storage.HTTPLinkCallRow{
			call("web", "1.go", 1, "matched", a), call("web", "2.go", 1, "matched", b),
			call("web", "3.go", 1, "model_linked", a), call("web", "4.go", 1, "possible", b),
			call("web", "5.go", 1, "matched", o),
			call("web", "6.go", 1, "external", ""), call("web", "7.go", 1, "external", ""),
			call("web", "8.go", 1, "unresolved", "", b, o),
			call("api", "s.go", 1, "matched", a), call("api", "t.go", 1, "possible", o),
			call("zed", "u.go", 1, "unresolved", "", a, b),
			call("zed", "v.go", 1, "unresolved", "", o),
		},
	}
	sum, _ := json.Marshal(map[string]any{"counts": map[string]int{"matched": 4}})
	if _, err := db.ReplaceHTTPLinks(context.Background(), set, storage.HTTPLinkRun{StartedAt: time.Now(),
		CompletedAt: time.Now(), Trigger: "t", Status: "completed", Summary: sum}); err != nil {
		t.Fatal(err)
	}
}

func TestHTTPLinkCallsByRepo(t *testing.T) {
	_, db := migrateScratchCatalog(t)
	ctx := context.Background()
	u14Seed(t, db)
	err := db.HTTPLinkSnapshot(ctx, func(r *storage.HTTPLinkReader) error {
		calls, err := r.HTTPLinkCallsByRepo(ctx, "web")
		if err != nil || len(calls) != 8 || calls[0].FilePath != "1.go" || calls[7].FilePath != "8.go" {
			t.Fatalf("web calls: %d %v", len(calls), err)
		}
		if got := calls[7].Candidates; !reflect.DeepEqual(got, []string{"api|/b|B", "other|/o|O"}) {
			t.Errorf("unresolved candidates in rank order: %v", got)
		}
		if len(calls[0].Candidates) != 0 {
			t.Errorf("matched call has candidates: %v", calls[0].Candidates)
		}
		eps, err := r.HTTPLinkEndpointsByIdentity(ctx, []string{"other|/o|O", "api|/a|A", "nope"})
		if err != nil || len(eps) != 2 || eps[0].Identity != "api|/a|A" {
			t.Errorf("by identity: %+v %v", eps, err)
		}
		if eps, err = r.HTTPLinkEndpointsByIdentity(ctx, nil); err != nil || len(eps) != 0 {
			t.Errorf("by identity none: %+v %v", eps, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestHTTPDependentCounts(t *testing.T) {
	_, db := migrateScratchCatalog(t)
	ctx := context.Background()
	u14Seed(t, db)
	err := db.HTTPLinkSnapshot(ctx, func(r *storage.HTTPLinkReader) error {
		members, unresolved, err := r.HTTPDependentCounts(ctx, "api")
		want := []storage.HTTPCallerCounts{{Repo: "web", Counts: storage.HTTPLabelCounts{Matched: 2, ModelLinked: 1, Possible: 1}}}
		if err != nil || !reflect.DeepEqual(members, want) {
			t.Errorf("api dependents: %+v %v", members, err)
		}
		// web 8.go and zed u.go name an api endpoint; the self call is not a dependent.
		if unresolved != 2 {
			t.Errorf("api unresolved candidates: %d", unresolved)
		}
		members, unresolved, err = r.HTTPDependentCounts(ctx, "other")
		want = []storage.HTTPCallerCounts{
			{Repo: "api", Counts: storage.HTTPLabelCounts{Possible: 1}},
			{Repo: "web", Counts: storage.HTTPLabelCounts{Matched: 1}}}
		if err != nil || !reflect.DeepEqual(members, want) || unresolved != 2 {
			t.Errorf("other dependents: %+v %d %v", members, unresolved, err)
		}
		members, unresolved, err = r.HTTPDependentCounts(ctx, "web")
		if err != nil || len(members) != 0 || unresolved != 0 {
			t.Errorf("web dependents: %+v %d %v", members, unresolved, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestHTTPServiceMap(t *testing.T) {
	_, db := migrateScratchCatalog(t)
	ctx := context.Background()
	u14Seed(t, db)
	err := db.HTTPLinkSnapshot(ctx, func(r *storage.HTTPLinkReader) error {
		m, err := r.HTTPServiceMap(ctx)
		if err != nil {
			t.Fatal(err)
		}
		wantEdges := []storage.HTTPMapEdge{
			{From: "api", To: "other", Counts: storage.HTTPLabelCounts{Possible: 1}},
			{From: "web", To: "api", Counts: storage.HTTPLabelCounts{Matched: 2, ModelLinked: 1, Possible: 1}},
			{From: "web", To: "other", Counts: storage.HTTPLabelCounts{Matched: 1}}}
		if !reflect.DeepEqual(m.Edges, wantEdges) {
			t.Errorf("edges: %+v", m.Edges)
		}
		if want := []storage.HTTPCallerCounts{{Repo: "api", Counts: storage.HTTPLabelCounts{Matched: 1}}}; !reflect.DeepEqual(m.Self, want) {
			t.Errorf("self: %+v", m.Self)
		}
		if want := []storage.HTTPExternalCount{{From: "web", Host: "x.example.com", Calls: 2}}; !reflect.DeepEqual(m.External, want) {
			t.Errorf("external: %+v", m.External)
		}
		if want := []storage.HTTPUnresolvedCount{{Repo: "web", Calls: 1}, {Repo: "zed", Calls: 2}}; !reflect.DeepEqual(m.Unresolved, want) {
			t.Errorf("unresolved: %+v", m.Unresolved)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// TestHTTPLinkEndpointsByHandlerAnonymous: a Go anonymous handler's text is
// "<enclosing>:<METHOD or *>" (Ruling R-f); it is found by the enclosing
// function's name, never by the method.
func TestHTTPLinkEndpointsByHandlerAnonymous(t *testing.T) {
	_, db := migrateScratchCatalog(t)
	ctx := context.Background()
	ep := func(norm, handler string) storage.HTTPLinkEndpointRow {
		return storage.HTTPLinkEndpointRow{Identity: "api|" + norm + "|" + handler, Repo: "api", Language: "go",
			Methods: []string{"GET"}, Norm: norm, ShownTemplate: norm, ShownHandler: handler, FilePath: "h.go", Line: 3, FactsCommit: "c1"}
	}
	set := storage.HTTPLinkSet{Endpoints: []storage.HTTPLinkEndpointRow{
		ep("/a", "Server.routes:GET"), ep("/b", "routes:*"), ep("/c", "Handlers.GET")}}
	if _, err := db.ReplaceHTTPLinks(ctx, set, storage.HTTPLinkRun{StartedAt: time.Now(),
		CompletedAt: time.Now(), Trigger: "t", Status: "completed", Summary: json.RawMessage(`{}`)}); err != nil {
		t.Fatal(err)
	}
	err := db.HTTPLinkSnapshot(ctx, func(r *storage.HTTPLinkReader) error {
		for arg, want := range map[string][]string{
			"routes":            {"/a", "/b"},
			"Server.routes:GET": {"/a"},
			"GET":               {"/c"}, // a named handler called GET, not the anonymous ones
			"*":                 nil,
		} {
			eps, err := r.HTTPLinkEndpointsByHandler(ctx, "api", arg)
			if err != nil {
				return err
			}
			var got []string
			for _, e := range eps {
				got = append(got, e.Norm)
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("by handler %q = %v, want %v", arg, got, want)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
