//go:build integration

package storage

import (
	"context"
	"testing"
)

// TestContextGraphTablesExist verifies migration 009 created every Phase 1 table.
// This only asserts presence in the scratch schema.
func TestContextGraphTablesExist(t *testing.T) {
	db := scratchDB(t, "ctx")
	ctx := context.Background()

	wantTables := []string{
		"context_sources",
		"context_source_state",
		"people",
		"person_identities",
		"context_items",
		"context_item_versions",
		"context_chunks",
		"context_participants",
	}

	for _, tbl := range wantTables {
		var exists bool
		err := db.Pool.QueryRow(ctx,
			`SELECT EXISTS (SELECT 1 FROM information_schema.tables
			                WHERE table_schema=current_schema() AND table_name=$1)`,
			tbl,
		).Scan(&exists)
		if err != nil {
			t.Fatalf("query %s: %v", tbl, err)
		}
		if !exists {
			t.Fatalf("table %s missing — did migration 009 run?", tbl)
		}
	}
}
