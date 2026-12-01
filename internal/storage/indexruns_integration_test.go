//go:build integration

package storage

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestMigrationDropsRunCounters checks migration 012: index_runs no longer
// has the legacy per-run counters (stage counts live in metrics), and the
// down migration adds them back.
func TestMigrationDropsRunCounters(t *testing.T) {
	ctx := context.Background()
	db := scratchDB(t, "runcounters")
	if cols := runCounterColumns(t, db); len(cols) != 0 {
		t.Fatalf("index_runs still has legacy counters %v", cols)
	}

	down, err := os.ReadFile(filepath.Join("..", "..", "migrations", "012_drop_run_counters.down.sql"))
	if err != nil {
		t.Fatalf("read down migration: %v", err)
	}
	if _, err := db.Pool.Exec(ctx, string(down)); err != nil {
		t.Fatalf("down 012: %v", err)
	}
	if cols := runCounterColumns(t, db); len(cols) != 3 {
		t.Fatalf("after down: counters %v, want all three", cols)
	}
}

func runCounterColumns(t *testing.T, db *DB) []string {
	t.Helper()
	rows, err := db.Pool.Query(context.Background(),
		`SELECT column_name FROM information_schema.columns
		 WHERE table_schema = current_schema() AND table_name = 'index_runs'
		   AND column_name IN ('files_processed', 'symbols_extracted', 'edges_created')`)
	if err != nil {
		t.Fatalf("column lookup: %v", err)
	}
	defer rows.Close()
	var cols []string
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			t.Fatalf("scan: %v", err)
		}
		cols = append(cols, c)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows: %v", err)
	}
	return cols
}

// TestStageRunItemsRoundTrip checks that a stage's count written to metrics
// comes back through Items after the JSONB round trip.
func TestStageRunItemsRoundTrip(t *testing.T) {
	ctx := context.Background()
	db := scratchDB(t, "runitems")
	now := time.Now()
	if err := db.RecordStageRun(ctx, "abc", "history", "completed", now, now,
		RunProviders{}, map[string]any{"commits": 7, "coupling_pairs": 2}, ""); err != nil {
		t.Fatalf("record history: %v", err)
	}
	id, err := db.StartRun(ctx, "abc", RunProviders{})
	if err != nil {
		t.Fatalf("start code run: %v", err)
	}
	if err := db.CompleteRun(ctx, id, map[string]any{"files": 3, "symbols": 9, "edges": 4}); err != nil {
		t.Fatalf("complete code run: %v", err)
	}

	byStage, err := db.GetLatestRunsByStage(ctx)
	if err != nil {
		t.Fatalf("latest runs: %v", err)
	}
	if got := byStage["history"].Items(); got != 7 {
		t.Errorf("history Items() = %d, want 7", got)
	}
	code := byStage["code"]
	if got := code.Items(); got != 3 {
		t.Errorf("code Items() = %d, want 3", got)
	}
	if got := MetricInt(code.Metrics, "symbols"); got != 9 {
		t.Errorf("code symbols = %d, want 9", got)
	}
}
