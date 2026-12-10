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
