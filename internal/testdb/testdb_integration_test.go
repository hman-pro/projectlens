//go:build integration

package testdb_test

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/hman-pro/projectlens/internal/projects"
	"github.com/hman-pro/projectlens/internal/storage"
	"github.com/hman-pro/projectlens/internal/testdb"
	"github.com/hman-pro/projectlens/migrations"
)

func TestSchemaNameValidAndUnique(t *testing.T) {
	seen := make(map[string]bool, 1000)
	for i := 0; i < 1000; i++ {
		name := testdb.SchemaName(t, "uniq")
		if seen[name] {
			t.Fatalf("duplicate schema name %q after %d names", name, i)
		}
		seen[name] = true
		if !strings.HasPrefix(name, "it_uniq_") {
			t.Fatalf("schema name %q does not start with it_uniq_", name)
		}
		if err := projects.ValidateStorageSchema(name); err != nil {
			t.Fatalf("schema name %q is invalid: %v", name, err)
		}
	}
}

// fatalRecorder records Fatalf instead of stopping the goroutine, so a test
// can observe that SchemaName rejects a prefix.
type fatalRecorder struct {
	testing.TB
	fatal string
}

func (r *fatalRecorder) Helper() {}

func (r *fatalRecorder) Fatalf(format string, args ...any) {
	r.fatal = format
}

func TestSchemaNameRejectsLongPrefix(t *testing.T) {
	rec := &fatalRecorder{TB: t}
	testdb.SchemaName(rec, strings.Repeat("a", 25))
	if rec.fatal == "" {
		t.Fatal("SchemaName accepted a 25-byte prefix")
	}
}

func TestScratchDroppedAfterTest(t *testing.T) {
	var schema string
	t.Run("inner", func(t *testing.T) {
		db, name := testdb.ScratchFrom(t, "drop", migrations.FS)
		schema = name
		var current string
		if err := db.Pool.QueryRow(context.Background(), "SELECT current_schema()").Scan(&current); err != nil {
			t.Fatalf("current_schema: %v", err)
		}
		if current != name {
			t.Fatalf("current_schema = %q, want %q", current, name)
		}
	})
	if schema == "" {
		t.Fatal("inner subtest did not create a schema")
	}
	root := testdb.Root(t)
	var n int
	if err := root.Pool.QueryRow(context.Background(),
		"SELECT count(*) FROM pg_namespace WHERE nspname = $1", schema).Scan(&n); err != nil {
		t.Fatalf("count pg_namespace: %v", err)
	}
	if n != 0 {
		t.Fatalf("schema %s still exists after its test ended", schema)
	}
}

func TestScratchIsMigratedAndPinned(t *testing.T) {
	ctx := context.Background()
	db, name := testdb.ScratchFrom(t, "pinned", migrations.FS)
	var current string
	if err := db.Pool.QueryRow(ctx, "SELECT current_schema()").Scan(&current); err != nil {
		t.Fatalf("current_schema: %v", err)
	}
	if current != name {
		t.Fatalf("current_schema = %q, want %q", current, name)
	}
	var files int
	if err := db.Pool.QueryRow(ctx, "SELECT count(*) FROM files").Scan(&files); err != nil {
		t.Fatalf("count files: %v", err)
	}
	if files != 0 {
		t.Fatalf("fresh scratch schema has %d files, want 0", files)
	}

	plain := testdb.Scratch(t, "plain")
	if err := plain.Pool.QueryRow(ctx, "SELECT current_schema()").Scan(&current); err != nil {
		t.Fatalf("current_schema: %v", err)
	}
	if !strings.HasPrefix(current, "it_plain_") {
		t.Fatalf("Scratch current_schema = %q, want it_plain_ prefix", current)
	}
	if err := plain.Pool.QueryRow(ctx, "SELECT count(*) FROM files").Scan(&files); err != nil {
		t.Fatalf("count files in Scratch schema: %v", err)
	}
}

func TestRootCreatesVectorConcurrently(t *testing.T) {
	root := testdb.Root(t)
	ctx := context.Background()
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- root.EnsureVectorExtension(ctx)
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Errorf("ensure vector extension: %v", err)
		}
	}
}

func TestDropOnCleanupDropsCreatedSchema(t *testing.T) {
	var schema string
	t.Run("inner", func(t *testing.T) {
		root := testdb.Root(t)
		schema = testdb.SchemaName(t, "own")
		testdb.DropOnCleanup(t, root, schema)
		if _, err := root.Pool.Exec(context.Background(), "CREATE SCHEMA "+storage.QuoteSchema(schema)); err != nil {
			t.Fatalf("create schema: %v", err)
		}
	})
	root := testdb.Root(t)
	var n int
	if err := root.Pool.QueryRow(context.Background(),
		"SELECT count(*) FROM pg_namespace WHERE nspname = $1", schema).Scan(&n); err != nil {
		t.Fatalf("count pg_namespace: %v", err)
	}
	if n != 0 {
		t.Fatalf("schema %s still exists after its test ended", schema)
	}
}
