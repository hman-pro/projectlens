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

// TestPGStore_RunCountsFromMetrics checks that Health, Pipeline and Runs read
// their counts from index_runs.metrics.
func TestPGStore_RunCountsFromMetrics(t *testing.T) {
	db := testdb.Scratch(t, "tuicounts")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	now := time.Now()
	if err := db.RecordStageRun(ctx, "abc", "history", "completed", now, now,
		storage.RunProviders{}, map[string]any{"commits": 4}, ""); err != nil {
		t.Fatalf("record history: %v", err)
	}
	id, err := db.StartRun(ctx, "abc", storage.RunProviders{})
	if err != nil {
		t.Fatalf("start code run: %v", err)
	}
	if err := db.CompleteRun(ctx, id, map[string]any{"files": 3, "symbols": 9, "edges": 2}); err != nil {
		t.Fatalf("complete code run: %v", err)
	}
	s := newStore(t, db)

	h, err := s.Health(ctx)
	if err != nil {
		t.Fatalf("health: %v", err)
	}
	if h.Stage != "code" || h.CodeCount("symbols") != "9" {
		t.Fatalf("health = stage %q symbols %s, want code with symbols 9", h.Stage, h.CodeCount("symbols"))
	}

	// A later non-code run becomes the latest run, but the code counts stay.
	if err := db.RecordStageRun(ctx, "abc", "embed", "completed", now, now,
		storage.RunProviders{}, map[string]any{"chunks": 5}, ""); err != nil {
		t.Fatalf("record embed: %v", err)
	}
	h, err = s.Health(ctx)
	if err != nil {
		t.Fatalf("health after embed: %v", err)
	}
	if h.Stage != "embed" || h.CodeCount("files") != "3" || h.CodeCount("edges") != "2" {
		t.Fatalf("health = stage %q files %s edges %s, want embed with code files 3 edges 2",
			h.Stage, h.CodeCount("files"), h.CodeCount("edges"))
	}

	p, err := s.Pipeline(ctx)
	if err != nil {
		t.Fatalf("pipeline: %v", err)
	}
	got := map[string]store.StageStat{}
	for _, st := range p.Stages {
		got[st.Name] = st
	}
	if c := got["code"]; c.Items != 3 || c.ItemsLabel != "files" {
		t.Errorf("code stage = %+v, want 3 files", c)
	}
	if h := got["history"]; h.Items != 4 || h.ItemsLabel != "commits" {
		t.Errorf("history stage = %+v, want 4 commits", h)
	}

	r, err := s.Runs(ctx, 10)
	if err != nil {
		t.Fatalf("runs: %v", err)
	}
	if len(r.Runs) != 3 || store.CodeCount(r.Runs[1].Stage, r.Runs[1].Metrics, "edges") != "2" ||
		store.CodeCount(r.Runs[0].Stage, r.Runs[0].Metrics, "files") != "—" ||
		store.CodeCount(r.Runs[2].Stage, r.Runs[2].Metrics, "files") != "—" {
		t.Fatalf("runs = %+v, want embed (no files), code (edges 2), history (no files)", r.Runs)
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
