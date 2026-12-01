// Package testdb gives integration tests a private Postgres schema: a fresh,
// uniquely named schema that is migrated, reached through a pool pinned to it,
// and dropped when the test ends. Tests are isolated because each one starts
// from an empty schema, never from rows left in a shared one.
//
// The database URL comes only from PROJECTLENS_DATABASE_URL; a test skips
// when it is unset.
package testdb

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"testing"
	"time"

	"github.com/hman-pro/projectlens/internal/projects"
	"github.com/hman-pro/projectlens/internal/storage"
	"github.com/hman-pro/projectlens/migrations"
)

// urlEnv names the environment variable that holds the test database URL.
const urlEnv = "PROJECTLENS_DATABASE_URL"

// maxPrefixLen bounds a schema name prefix so the full name,
// "it_<prefix>_<unixnano>_<8 hex>", stays within Postgres' 63-byte limit.
const maxPrefixLen = 24

// URL returns the test database URL, or skips the test when it is unset.
func URL(t testing.TB) string {
	t.Helper()
	url := os.Getenv(urlEnv)
	if url == "" {
		t.Skip(urlEnv + " not set")
	}
	return url
}

// Root returns an unscoped pool for DDL only (creating and dropping schemas,
// migrations), never for project tables. It ensures the pgvector extension
// exists, under an advisory lock, before any migration runs. The pool is
// closed in Cleanup; Close is registered here, before any drop a caller
// registers, so the drops run while the pool is still open.
func Root(t testing.TB) *storage.DB {
	t.Helper()
	ctx := context.Background()
	root, err := storage.ConnectRoot(ctx, URL(t))
	if err != nil {
		t.Fatalf("testdb: connect root: %v", err)
	}
	t.Cleanup(root.Close)
	if err := root.EnsureVectorExtension(ctx); err != nil {
		t.Fatalf("testdb: %v", err)
	}
	return root
}

// SchemaName returns a fresh schema name, "it_<prefix>_<unixnano>_<8 hex>",
// that passes projects.ValidateStorageSchema. The prefix is at most
// maxPrefixLen bytes of lowercase letters, digits and underscores.
func SchemaName(t testing.TB, prefix string) string {
	t.Helper()
	if len(prefix) > maxPrefixLen {
		t.Fatalf("testdb: schema prefix %q is %d bytes, max %d", prefix, len(prefix), maxPrefixLen)
		return ""
	}
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatalf("testdb: random schema suffix: %v", err)
		return ""
	}
	name := fmt.Sprintf("it_%s_%d_%s", prefix, time.Now().UnixNano(), hex.EncodeToString(b[:]))
	if err := projects.ValidateStorageSchema(name); err != nil {
		t.Fatalf("testdb: %v", err)
		return ""
	}
	return name
}

// Scratch returns a pool pinned to a fresh schema migrated with the
// repository chain (migrations.FS). The schema is dropped in Cleanup.
func Scratch(t testing.TB, prefix string) *storage.DB {
	t.Helper()
	db, _ := ScratchFrom(t, prefix, migrations.FS)
	return db
}

// ScratchFrom is Scratch with a chosen migration set, for migration tests.
// It also returns the schema name.
func ScratchFrom(t testing.TB, prefix string, m fs.FS) (*storage.DB, string) {
	t.Helper()
	ctx := context.Background()
	root := Root(t)
	schema := SchemaName(t, prefix)
	// Registered before migrating, so a half-migrated schema is dropped too.
	DropOnCleanup(t, root, schema)
	if err := root.MigrateInSchema(ctx, m, schema); err != nil {
		t.Fatalf("testdb: migrate %s: %v", schema, err)
	}
	db, err := storage.ConnectScoped(ctx, URL(t), schema, storage.PoolOptions{})
	if err != nil {
		t.Fatalf("testdb: connect scoped %s: %v", schema, err)
	}
	t.Cleanup(db.Close)
	return db, schema
}

// DropOnCleanup drops the named schemas (CASCADE) in Cleanup, for tests that
// create schemas themselves (workspace members, catalogs). root must come
// from Root in this test or an enclosing one, so its Close is registered
// earlier and runs after the drops. A failed drop fails the test, so a leaked
// schema never goes unnoticed.
func DropOnCleanup(t testing.TB, root *storage.DB, schemas ...string) {
	t.Helper()
	for _, s := range schemas {
		if err := projects.ValidateStorageSchema(s); err != nil {
			t.Fatalf("testdb: drop on cleanup: %v", err)
			return
		}
	}
	t.Cleanup(func() {
		for _, s := range schemas {
			if _, err := root.Pool.Exec(context.Background(),
				"DROP SCHEMA IF EXISTS "+storage.QuoteSchema(s)+" CASCADE"); err != nil {
				t.Errorf("testdb: drop schema %s: %v", s, err)
			}
		}
	})
}
