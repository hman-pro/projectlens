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
// with no Python at all.
func TestIndexer_ModelTables_Unmigrated(t *testing.T) {
	files, err := storage.ReadMigrationFiles(migrations.FS)
	if err != nil {
		t.Fatal(err)
	}
	before017 := fstest.MapFS{}
	for _, f := range files {
		if f.Name < "017_" {
			before017[f.Name] = &fstest.MapFile{Data: []byte(f.SQL)}
		}
	}
	goRepo := func(t *testing.T) string {
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, "go.mod"), "module example.com/plain\n\ngo 1.22\n")
		writeFile(t, filepath.Join(dir, "plain.go"), "package plain\n\nfunc Plain() {}\n")
		runGit(t, dir, "init", "-q", "-b", "main")
		commitAll(t, dir, "fixture")
		return dir
	}
	for name, repo := range map[string]func(*testing.T) string{
		"django":  func(t *testing.T) string { return djangoRepo(t, "shop-svc") },
		"go only": goRepo,
	} {
		t.Run(name, func(t *testing.T) {
			db, _ := testdb.ScratchFrom(t, "ix_models_016", before017)
			_, err := New(db, nil, nil, repo(t), classifier.DefaultConfig(), Options{}).Run(context.Background(), true)
			if err == nil || !strings.Contains(err.Error(), "not migrated") || !strings.Contains(err.Error(), "`lens migrate`") {
				t.Fatalf("Run = %v; want an error that says the schema is not migrated and names `lens migrate`", err)
			}
		})
	}
}
