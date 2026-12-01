//go:build integration

package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/hman-pro/projectlens/internal/config"
	"github.com/hman-pro/projectlens/internal/storage"
	"github.com/hman-pro/projectlens/internal/testdb"
	"github.com/hman-pro/projectlens/internal/tui/store"
)

func newStore(t *testing.T, db *storage.DB) *store.PG {
	t.Helper()
	cfg := &config.Config{
		DatabaseURL: testdb.URL(t),
		Embeddings: config.EmbeddingsConfig{
			Provider: "ollama", Model: "mxbai-embed-large", Dimensions: 1024,
			Endpoint: "http://localhost:11434",
		},
		Summarization: config.SummarizationConfig{Provider: "anthropic", Model: "claude-sonnet-4-6"},
	}
	return store.NewPG(db.Pool, cfg, "", "alpha", "alpha")
}

func TestPGStore_AllSnapshots(t *testing.T) {
	db := testdb.Scratch(t, "tuistore")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	s := newStore(t, db)

	if _, err := s.Health(ctx); err != nil {
		t.Fatalf("health: %v", err)
	}
	if _, err := s.Pipeline(ctx); err != nil {
		t.Fatalf("pipeline: %v", err)
	}
	st, err := s.Storage(ctx)
	if err != nil {
		t.Fatalf("storage: %v", err)
	}
	if len(st.Tables) == 0 {
		t.Fatalf("storage: expected at least one table row")
	}
	if _, err := s.Runs(ctx, 10); err != nil {
		t.Fatalf("runs: %v", err)
	}
	c, err := s.Config(ctx)
	if err != nil {
		t.Fatalf("config: %v", err)
	}
	if c.DBHost == "" {
		t.Fatalf("config: expected DBHost")
	}
}

// TestPGStore_StorageSizesFromMemberSchema checks that table sizes come from
// the member schema the pool is pinned to, not from public.
func TestPGStore_StorageSizesFromMemberSchema(t *testing.T) {
	db := testdb.Scratch(t, "tuisizes")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := db.UpsertFile(ctx, &storage.FileRecord{
		Path: "widget/widget.go", PackageName: "widget", Checksum: "c1", Language: "go", LineCount: 10,
	}); err != nil {
		t.Fatalf("seed file: %v", err)
	}

	st, err := newStore(t, db).Storage(ctx)
	if err != nil {
		t.Fatalf("storage: %v", err)
	}
	var files *store.TableStat
	for i := range st.Tables {
		if st.Tables[i].Name == "files" {
			files = &st.Tables[i]
		}
	}
	if files == nil {
		t.Fatalf("storage: no files row in %+v", st.Tables)
	}
	if files.EstRows != 1 {
		t.Errorf("files rows = %d, want 1", files.EstRows)
	}
	// 'files'::regclass resolves through the pool's search_path, so this is
	// the member schema's table; public may hold an unrelated files table.
	var want int64
	if err := db.Pool.QueryRow(ctx, `SELECT pg_total_relation_size('files'::regclass)`).Scan(&want); err != nil {
		t.Fatalf("member files size: %v", err)
	}
	if files.Bytes <= 0 || files.Bytes != want {
		t.Errorf("files bytes = %d, want %d (> 0)", files.Bytes, want)
	}
}

func TestPGStore_QuitCancelsInFlight(t *testing.T) {
	db := testdb.Scratch(t, "tuicancel")
	parent, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	ctx, cancelInflight := context.WithCancel(parent)
	done := make(chan error, 1)
	go func() {
		_, err := db.Pool.Exec(ctx, "SELECT pg_sleep(5)")
		done <- err
	}()
	time.Sleep(50 * time.Millisecond)
	cancelInflight()
	select {
	case err := <-done:
		if err == nil {
			t.Fatalf("expected cancellation error, got nil")
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatalf("expected cancellation within 500ms")
	}
}
