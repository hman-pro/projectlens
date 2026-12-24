//go:build integration

package indexer

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/hman-pro/projectlens/internal/classifier"
	"github.com/hman-pro/projectlens/internal/storage"
	"github.com/hman-pro/projectlens/internal/testdb"
	"github.com/hman-pro/projectlens/migrations"
)

// TestIndexer_ModelTables_Unmigrated: a run on a member schema without
// migration 017 says to migrate, for a member with Django models and for one
// with no Python at all. It stores nothing: a file stored by a run that then
// fails counts as unchanged in the next run, which would not embed it.
func TestIndexer_ModelTables_Unmigrated(t *testing.T) {
	files, err := storage.ReadMigrationFiles(migrations.FS)
	if err != nil {
		t.Fatal(err)
	}
	before := func(migration string) fstest.MapFS {
		out := fstest.MapFS{}
		for _, f := range files {
			if f.Name < migration {
				out[f.Name] = &fstest.MapFile{Data: []byte(f.SQL)}
			}
		}
		return out
	}
	goRepo := func(t *testing.T) string {
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, "go.mod"), "module example.com/plain\n\ngo 1.22\n")
		writeFile(t, filepath.Join(dir, "plain.go"), "package plain\n\nfunc Plain() {}\n")
		runGit(t, dir, "init", "-q", "-b", "main")
		commitAll(t, dir, "fixture")
		return dir
	}
	djangoRepo := func(t *testing.T) string { return djangoRepo(t, "shop-svc") }
	for _, tc := range []struct {
		name, before string
		repo         func(*testing.T) string
	}{
		{"django", "017_", djangoRepo},
		{"go only", "017_", goRepo},
		{"django, two migrations behind", "016_", djangoRepo},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			db, _ := testdb.ScratchFrom(t, "ix_models_old", before(tc.before))
			_, err := New(db, nil, nil, tc.repo(t), classifier.DefaultConfig(), Options{}).Run(ctx, true)
			if err == nil || !strings.Contains(err.Error(), "not migrated") || !strings.Contains(err.Error(), "`lens migrate`") {
				t.Errorf("Run = %v; want an error that says the schema is not migrated and names `lens migrate`", err)
			}
			var stored int
			if err := db.Pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM files) + (SELECT count(*) FROM chunks)`).Scan(&stored); err != nil {
				t.Fatal(err)
			}
			if stored != 0 {
				t.Errorf("the refused run stored %d files and chunks, want none", stored)
			}
		})
	}
}
