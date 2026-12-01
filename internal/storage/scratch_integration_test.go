//go:build integration

package storage

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/hman-pro/projectlens/internal/projects"
	"github.com/hman-pro/projectlens/migrations"
)

// scratchDB is internal/testdb's Scratch for this package, which cannot
// import testdb (testdb imports storage). It migrates a fresh schema named
// "it_<prefix>_<unixnano>_<8 hex>" and returns a pool pinned to it. The root
// pool's Close is registered before the drop, so the drop runs first.
func scratchDB(t *testing.T, prefix string) *DB {
	t.Helper()
	url := os.Getenv("PROJECTLENS_DATABASE_URL")
	if url == "" {
		t.Skip("PROJECTLENS_DATABASE_URL not set")
	}
	if len(prefix) > 24 {
		t.Fatalf("scratch schema prefix %q is %d bytes, max 24", prefix, len(prefix))
	}
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatalf("random schema suffix: %v", err)
	}
	schema := fmt.Sprintf("it_%s_%d_%s", prefix, time.Now().UnixNano(), hex.EncodeToString(b[:]))
	if err := projects.ValidateStorageSchema(schema); err != nil {
		t.Fatalf("scratch schema: %v", err)
	}

	ctx := context.Background()
	root, err := ConnectRoot(ctx, url)
	if err != nil {
		t.Fatalf("connect root: %v", err)
	}
	t.Cleanup(root.Close)
	if err := root.EnsureVectorExtension(ctx); err != nil {
		t.Fatalf("%v", err)
	}
	t.Cleanup(func() {
		if _, err := root.Pool.Exec(context.Background(), "DROP SCHEMA IF EXISTS "+QuoteSchema(schema)+" CASCADE"); err != nil {
			t.Errorf("drop schema %s: %v", schema, err)
		}
	})
	if err := root.MigrateInSchema(ctx, migrations.FS, schema); err != nil {
		t.Fatalf("migrate %s: %v", schema, err)
	}
	db, err := ConnectScoped(ctx, url, schema, PoolOptions{})
	if err != nil {
		t.Fatalf("connect scoped %s: %v", schema, err)
	}
	t.Cleanup(db.Close)
	return db
}
