//go:build integration

package workspace

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/hman-pro/projectlens/internal/storage"
)

func TestLatestHTTPLinkRunView(t *testing.T) {
	f := newWSFixture(t, "alpha")
	ctx := context.Background()
	if _, err := Migrate(ctx, f.root, f.reg, f.ws, f.migDir, ""); err != nil {
		t.Fatal(err)
	}
	rt, err := Open(ctx, f.reg, f.ws)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()

	v, err := LatestHTTPLinkRunView(ctx, rt.Catalog)
	if err != nil || v != nil {
		t.Fatalf("before the first run: %+v %v", v, err)
	}
	if v, err = LatestHTTPLinkRunView(ctx, nil); err != nil || v != nil {
		t.Fatalf("nil catalog: %+v %v", v, err)
	}
	sum, _ := json.Marshal(map[string]any{"counts": map[string]int{"matched": 2}})
	now := time.Now()
	if _, err := rt.Catalog.ReplaceHTTPLinks(ctx, storage.HTTPLinkSet{}, storage.HTTPLinkRun{StartedAt: now, CompletedAt: now,
		Trigger: "index-all", Status: "completed", Summary: sum}); err != nil {
		t.Fatal(err)
	}
	if v, err = LatestHTTPLinkRunView(ctx, rt.Catalog); err != nil || v == nil || v.Status != "completed" || v.Counts == nil || v.Counts.Matched != 2 {
		t.Fatalf("completed: %+v %v", v, err)
	}
	fsum, _ := json.Marshal(map[string]any{"error": "boom"})
	if _, err := rt.Catalog.RecordFailedHTTPLinkRun(ctx, storage.HTTPLinkRun{StartedAt: now, CompletedAt: now,
		Trigger: "index-links", Summary: fsum}); err != nil {
		t.Fatal(err)
	}
	if v, err = LatestHTTPLinkRunView(ctx, rt.Catalog); err != nil || v.Status != "failed" || v.Error != "boom" || v.Counts == nil || v.Counts.Matched != 2 {
		t.Fatalf("failed after completed: %+v %v", v, err)
	}
}

func TestLatestHTTPLinkRunViewUnmigratedCatalog(t *testing.T) {
	f := newWSFixture(t, "alpha")
	ctx := context.Background()
	if _, err := Migrate(ctx, f.root, f.reg, f.ws, f.migDir, ""); err != nil {
		t.Fatal(err)
	}
	rt, err := Open(ctx, f.reg, f.ws)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	if _, err := rt.Catalog.Pool.Exec(ctx, `DROP TABLE http_link_candidates, http_link_calls, http_link_endpoints, http_link_runs, http_link_decisions`); err != nil {
		t.Fatal(err)
	}
	if v, err := LatestHTTPLinkRunView(ctx, rt.Catalog); err != nil || v != nil {
		t.Fatalf("unmigrated catalog: %+v %v", v, err)
	}
}
