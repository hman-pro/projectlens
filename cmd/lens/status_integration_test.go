//go:build integration

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/hman-pro/projectlens/internal/config"
	"github.com/hman-pro/projectlens/internal/storage"
	"github.com/hman-pro/projectlens/internal/workspace"
	"github.com/hman-pro/projectlens/migrations"
)

// statusMemberDB migrates a fresh member schema and records one completed
// code run with metrics (nil: no run).
func statusMemberDB(t *testing.T, metrics map[string]any) *storage.DB {
	t.Helper()
	url := os.Getenv("PROJECTLENS_DATABASE_URL")
	if url == "" {
		t.Skip("PROJECTLENS_DATABASE_URL not set")
	}
	ctx := context.Background()
	root, err := storage.ConnectRoot(ctx, url)
	if err != nil {
		t.Fatalf("connect root: %v", err)
	}
	schema := fmt.Sprintf("st_%d", time.Now().UnixNano())
	t.Cleanup(func() {
		_, _ = root.Pool.Exec(context.Background(), "DROP SCHEMA IF EXISTS "+storage.QuoteSchema(schema)+" CASCADE")
		root.Close()
	})
	if err := root.MigrateInSchema(ctx, migrations.FS, schema); err != nil {
		t.Fatalf("migrate %s: %v", schema, err)
	}
	db, err := storage.ConnectScoped(ctx, url, schema, storage.PoolOptions{MaxConns: 2})
	if err != nil {
		t.Fatalf("connect scoped: %v", err)
	}
	t.Cleanup(db.Close)
	if metrics != nil {
		id, err := db.StartRun(ctx, "abc", storage.RunProviders{})
		if err != nil {
			t.Fatal(err)
		}
		if err := db.CompleteRun(ctx, id, 0, 0, 0, metrics); err != nil {
			t.Fatal(err)
		}
	}
	return db
}

func matched(ids ...string) map[string]any {
	out := make([]any, len(ids))
	for i, id := range ids {
		out[i] = id
	}
	return map[string]any{"data": map[string]any{"accesses": float64(0), "matched_decls": out}}
}

// lens status reports the declarations no member matches, judged over every
// member even with --repo; [] when all match, absent when it cannot judge
// (FR-019, I6).
func TestStatusReportUnmatchedDecls(t *testing.T) {
	ctx := context.Background()
	decl := &config.DataDeclaration{Catalogs: []config.DataCatalog{
		{Language: "python", Class: "a.B", Kind: "cosmos"}, {Language: "python", Class: "x.Y", Kind: "cosmos"},
	}}
	cfg := &config.Config{}
	cfg.Datastore.Data = decl
	runtime := func(a, b *storage.DB) *workspace.Runtime {
		return &workspace.Runtime{
			Workspace: &workspace.Workspace{Slug: "w"},
			Members: map[string]*workspace.MemberRuntime{
				"a": {Slug: "a", Config: cfg, DB: a},
				"b": {Slug: "b", Config: cfg, DB: b},
			},
			Order: []string{"a", "b"},
		}
	}
	unmatchedOf := func(r statusReport) (string, bool) {
		raw, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]json.RawMessage
		_ = json.Unmarshal(raw, &m)
		v, ok := m["data_declarations_unmatched"]
		return string(v), ok
	}

	a := statusMemberDB(t, matched("catalogs[0] a.B"))
	rt := runtime(a, statusMemberDB(t, matched()))
	r, err := buildStatusReport(ctx, rt, []string{"b"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := unmatchedOf(r); !ok || got != `["catalogs[1] x.Y"]` {
		t.Errorf("--repo b: unmatched = %s (present %v), want [\"catalogs[1] x.Y\"]", got, ok)
	}
	var b strings.Builder
	renderStatusReport(&b, r)
	if !strings.Contains(b.String(), "declarations matching nothing: catalogs[1] x.Y") {
		t.Errorf("text lacks the unmatched list:\n%s", b.String())
	}

	rt = runtime(a, statusMemberDB(t, matched("catalogs[1] x.Y")))
	r, err = buildStatusReport(ctx, rt, rt.Order, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := unmatchedOf(r); !ok || got != `[]` || !reflect.DeepEqual(r.DataDeclarationsUnmatched, []string{}) {
		t.Errorf("all matched: unmatched = %s (present %v), want []", got, ok)
	}

	// A member never indexed: not judged, so the key is absent.
	rt = runtime(a, statusMemberDB(t, nil))
	r, err = buildStatusReport(ctx, rt, rt.Order, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := unmatchedOf(r); ok {
		t.Errorf("not judgeable: unmatched = %s, want absent", got)
	}
}
