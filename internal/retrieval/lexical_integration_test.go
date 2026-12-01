//go:build integration

package retrieval

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/hman-pro/projectlens/internal/storage"
	"github.com/hman-pro/projectlens/migrations"
)

// scratchDB migrates a throwaway schema, dropped when the test ends.
func scratchDB(t *testing.T, prefix string) *storage.DB {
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
	schema := fmt.Sprintf("%s_%d", prefix, time.Now().UnixNano())
	t.Cleanup(func() {
		_, _ = root.Pool.Exec(context.Background(), "DROP SCHEMA IF EXISTS "+storage.QuoteSchema(schema)+" CASCADE")
		root.Close()
	})
	if err := root.MigrateInSchema(ctx, migrations.FS, schema); err != nil {
		t.Fatalf("migrate %s: %v", schema, err)
	}
	db, err := storage.ConnectScoped(ctx, url, schema, storage.PoolOptions{})
	if err != nil {
		t.Fatalf("connect scoped %s: %v", schema, err)
	}
	t.Cleanup(db.Close)
	return db
}

// TestLexicalSearch_LikeWildcardsAreLiteral: "_" and "%" in a query are
// matched literally, not as LIKE wildcards.
func TestLexicalSearch_LikeWildcardsAreLiteral(t *testing.T) {
	db := scratchDB(t, "rt_like")
	ctx := context.Background()
	seed := []struct{ path, pkg, name string }{
		{"src/one.py", "pkg", "xprivate"},
		{"src/two.py", "pkg", "_private"},
		{"src/three.py", "a.myxmod", "run"},
		{"src/four.py", "a.my_mod", "run"},
		{"src/five.py", "pkg", "pct_x"},
	}
	for _, s := range seed {
		fid, err := db.UpsertFile(ctx, &storage.FileRecord{Path: s.path, PackageName: s.pkg, Checksum: "x", Language: "python", CommitSHA: "c"})
		if err != nil {
			t.Fatalf("upsert file: %v", err)
		}
		if err := db.InsertSymbols(ctx, []storage.SymbolRecord{{
			FileID: fid, Name: s.name, Kind: "func", PackageName: s.pkg, LineStart: 1, LineEnd: 1,
			Checksum: "x", Roles: 1, Language: "python", Exported: true,
		}}); err != nil {
			t.Fatalf("insert symbol: %v", err)
		}
	}

	paths := func(query string) map[string]bool {
		t.Helper()
		rs, err := LexicalSearch(ctx, db, query, "", 50)
		if err != nil {
			t.Fatalf("LexicalSearch(%q): %v", query, err)
		}
		out := map[string]bool{}
		for _, r := range rs {
			out[r.FilePath] = true
		}
		return out
	}

	if got := paths("_private"); !got["src/two.py"] || got["src/one.py"] {
		t.Errorf("_private matched %v, want src/two.py only (not xprivate)", got)
	}
	if got := paths("my_mod.run"); !got["src/four.py"] || got["src/three.py"] {
		t.Errorf("my_mod.run matched %v, want src/four.py only (not a.myxmod)", got)
	}
	if got := paths("%"); len(got) != 0 {
		t.Errorf("%% matched %v, want nothing", got)
	}
}
