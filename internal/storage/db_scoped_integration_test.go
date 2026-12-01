//go:build integration

package storage_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/hman-pro/projectlens/internal/storage"
	"github.com/hman-pro/projectlens/internal/testdb"
)

func TestConnectScopedSetsSearchPath(t *testing.T) {
	url := testdb.URL(t)
	ctx := context.Background()

	// Create an empty schema for this test; no tables are needed.
	root := testdb.Root(t)
	schema := testdb.SchemaName(t, "scopetest")
	testdb.DropOnCleanup(t, root, schema)
	if _, err := root.Pool.Exec(ctx, `CREATE SCHEMA `+storage.QuoteSchema(schema)); err != nil {
		t.Fatalf("create schema: %v", err)
	}

	db, err := storage.ConnectScoped(ctx, url, schema, storage.PoolOptions{})
	if err != nil {
		t.Fatalf("ConnectScoped: %v", err)
	}
	defer db.Close()

	var sp string
	if err := db.Pool.QueryRow(ctx, `SHOW search_path`).Scan(&sp); err != nil {
		t.Fatalf("show search_path: %v", err)
	}
	// Postgres normalizes SHOW search_path: it drops quotes around identifiers
	// that don't need them and may add a space after the comma. Accept all
	// equivalent forms — what matters is the schema appears first then public.
	want := map[string]bool{
		`"` + schema + `", public`: true,
		`"` + schema + `",public`:  true,
		schema + `, public`:        true,
		schema + `,public`:         true,
	}
	if !want[sp] {
		t.Fatalf("search_path = %q; want %s first then public", sp, schema)
	}
}

func TestConnectScopedFailsOnMissingSchema(t *testing.T) {
	url := testdb.URL(t)
	ctx := context.Background()
	// A valid name the test never creates.
	_, err := storage.ConnectScoped(ctx, url, testdb.SchemaName(t, "missing"), storage.PoolOptions{})
	if err == nil {
		t.Fatal("ConnectScoped did not error on missing schema")
	}
	if !errors.Is(err, storage.ErrSchemaMissing) {
		t.Fatalf("want ErrSchemaMissing, got %v", err)
	}
	if !strings.Contains(err.Error(), "lens migrate") || strings.Contains(err.Error(), "--project") {
		t.Fatalf("hint should name lens migrate without --project: %v", err)
	}
}
