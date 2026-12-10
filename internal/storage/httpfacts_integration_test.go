//go:build integration

package storage_test

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/hman-pro/projectlens/internal/storage"
	"github.com/hman-pro/projectlens/internal/testdb"
)

func sampleFacts(n int, commit string) storage.HTTPFacts {
	f := storage.HTTPFacts{Meta: storage.HTTPFactsMeta{
		CommitSHA: commit, ExtractorVersion: "1.1",
		ExtractedAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), Metrics: json.RawMessage(`{"Calls":2}`),
	}}
	for i := 0; i < n; i++ {
		id := string(rune('a' + i))
		f.Endpoints = append(f.Endpoints, storage.HTTPEndpointRow{
			Identity: "/x/" + id + "|h" + id, Methods: []string{"GET", "POST"}, Language: "go",
			Template: "/x/" + id, Norm: "/x/" + id, ShownTemplate: "/x/" + id, ShownHandler: "h" + id,
			Handler: "h" + id, FilePath: "a.go", Line: i + 1,
		})
		f.Calls = append(f.Calls, storage.HTTPCallRow{
			FilePath: "c.go", Line: i + 1, SymbolName: "Fn", SymbolScip: "scip " + id, Language: "go",
			Method: "GET", URLExpr: "/x/" + id, Caller: json.RawMessage(fmt.Sprintf(`{"Line":%d}`, i+1)),
		})
		f.Config = append(f.Config, storage.HTTPConfigRow{FilePath: "cfg.yaml", Line: i + 1, Key: "k" + id, Value: "v"})
	}
	// Nullable SCIP columns: "" stores NULL and reads back "".
	f.Endpoints[0].HandlerScip = "scip h"
	f.Calls[0].SymbolScip = ""
	return f
}

func TestHTTPFactsRoundTripAndReplace(t *testing.T) {
	db := testdb.Scratch(t, "hf")
	ctx := context.Background()
	if _, ok, err := db.LoadHTTPFacts(ctx); err != nil || ok {
		t.Fatalf("empty load: ok=%v err=%v", ok, err)
	}
	if _, ok, err := db.HTTPFactsMeta(ctx); err != nil || ok {
		t.Fatalf("empty meta: ok=%v err=%v", ok, err)
	}
	want := sampleFacts(3, "c1")
	if err := db.ReplaceHTTPFacts(ctx, want); err != nil {
		t.Fatal(err)
	}
	got, ok, err := db.LoadHTTPFacts(ctx)
	if err != nil || !ok {
		t.Fatalf("load: ok=%v err=%v", ok, err)
	}
	if !got.Meta.ExtractedAt.Equal(want.Meta.ExtractedAt) {
		t.Fatalf("extracted_at %v", got.Meta.ExtractedAt)
	}
	got.Meta.ExtractedAt = want.Meta.ExtractedAt
	if string(got.Meta.Metrics) != `{"Calls": 2}` { // jsonb normalises spacing
		t.Fatalf("metrics %s", got.Meta.Metrics)
	}
	got.Meta.Metrics = want.Meta.Metrics
	for i := range got.Calls {
		var a, b any
		_ = json.Unmarshal(got.Calls[i].Caller, &a)
		_ = json.Unmarshal(want.Calls[i].Caller, &b)
		if !reflect.DeepEqual(a, b) {
			t.Fatalf("caller %d: %s", i, got.Calls[i].Caller)
		}
		got.Calls[i].Caller = want.Calls[i].Caller
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("round trip:\n got %+v\nwant %+v", got, want)
	}
	m, ok, err := db.HTTPFactsMeta(ctx)
	if err != nil || !ok || m.CommitSHA != "c1" {
		t.Fatalf("meta: %+v ok=%v err=%v", m, ok, err)
	}

	// Replace: no leftovers, meta overwritten.
	small := sampleFacts(1, "c2")
	if err := db.ReplaceHTTPFacts(ctx, small); err != nil {
		t.Fatal(err)
	}
	got, _, _ = db.LoadHTTPFacts(ctx)
	if got.Meta.CommitSHA != "c2" || len(got.Endpoints) != 1 || len(got.Calls) != 1 || len(got.Config) != 1 {
		t.Fatalf("leftovers after replace: %+v", got)
	}
	// Empty facts still leave a meta row.
	if err := db.ReplaceHTTPFacts(ctx, storage.HTTPFacts{Meta: small.Meta}); err != nil {
		t.Fatal(err)
	}
	got, ok, _ = db.LoadHTTPFacts(ctx)
	if !ok || len(got.Endpoints)+len(got.Calls)+len(got.Config) != 0 {
		t.Fatalf("empty replace: ok=%v %+v", ok, got)
	}
}

// A reader never sees a mix of old and new rows while a replace runs.
func TestHTTPFactsReplaceIsAtomic(t *testing.T) {
	db := testdb.Scratch(t, "hfa")
	ctx := context.Background()
	if err := db.ReplaceHTTPFacts(ctx, sampleFacts(3, "c1")); err != nil {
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
			if err := db.Pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM http_endpoints) + (SELECT count(*) FROM http_calls)`).Scan(&n); err != nil {
				done <- err
				return
			}
			if n != 6 && n != 20 {
				done <- &mixError{n}
				return
			}
		}
	}()
	for i := 0; i < 20; i++ {
		f := sampleFacts(3, "c1")
		if i%2 == 0 {
			f = sampleFacts(10, "c2")
		}
		if err := db.ReplaceHTTPFacts(ctx, f); err != nil {
			t.Fatal(err)
		}
	}
	close(stop)
	if err := <-done; err != nil {
		t.Fatalf("reader: %v", err)
	}
}

type mixError struct{ n int }

func (e *mixError) Error() string { return "observed mixed total" }

// TestLoadHTTPFactsUnmigrated: a member schema without the fact tables
// (migration 015 not applied) reads as "no facts", not an error.
func TestLoadHTTPFactsUnmigrated(t *testing.T) {
	db := testdb.Scratch(t, "httpfacts_unmig")
	ctx := context.Background()
	if _, err := db.Pool.Exec(ctx, `DROP TABLE http_endpoints, http_calls, http_config_values, http_facts_meta`); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := db.LoadHTTPFacts(ctx); err != nil || ok {
		t.Fatalf("LoadHTTPFacts = ok %v, err %v; want no facts, no error", ok, err)
	}
}
