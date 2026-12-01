//go:build integration

// Integration tests for file_history/symbol_history storage methods against a
// scratch schema.
// Run with: go test ./internal/storage/ -tags integration -v
//
// Prerequisites: PROJECTLENS_DATABASE_URL points at a Postgres with pgvector.
package storage

import (
	"context"
	"testing"
	"time"
)

func TestGetLatestFileHistoryTimestamp(t *testing.T) {
	db := scratchDB(t, "history")
	ctx := context.Background()

	const marker = "latest-fh"
	filePath := "/tmp/" + marker + ".go"

	// --- Empty-table case ---
	ts, found, err := db.GetLatestFileHistoryTimestamp(ctx)
	if err != nil {
		t.Fatalf("GetLatestFileHistoryTimestamp empty: %v", err)
	}
	if found {
		t.Errorf("expected found=false on empty table, got found=true ts=%v", ts)
	}
	if !ts.IsZero() {
		t.Errorf("expected zero time on empty table, got %v", ts)
	}

	// --- Populated case: insert a file plus two history rows with distinct timestamps ---
	fileID, err := db.UpsertFile(ctx, &FileRecord{
		Path:        filePath,
		PackageName: "testpkg",
		Checksum:    "checksum-" + marker,
		Language:    "go",
		CommitSHA:   "commit-" + marker,
	})
	if err != nil {
		t.Fatalf("UpsertFile: %v", err)
	}

	earlier := time.Date(2020, 1, 1, 12, 0, 0, 0, time.UTC)
	later := time.Date(2024, 6, 15, 9, 30, 0, 0, time.UTC)

	if err := db.InsertFileHistory(ctx, &FileHistoryRecord{
		FileID:      fileID,
		CommitHash:  marker + "-earlier",
		Author:      "test-author",
		CommittedAt: earlier,
		ChangeType:  "modified",
	}); err != nil {
		t.Fatalf("InsertFileHistory earlier: %v", err)
	}
	if err := db.InsertFileHistory(ctx, &FileHistoryRecord{
		FileID:      fileID,
		CommitHash:  marker + "-later",
		Author:      "test-author",
		CommittedAt: later,
		ChangeType:  "modified",
	}); err != nil {
		t.Fatalf("InsertFileHistory later: %v", err)
	}

	ts, found, err = db.GetLatestFileHistoryTimestamp(ctx)
	if err != nil {
		t.Fatalf("GetLatestFileHistoryTimestamp populated: %v", err)
	}
	if !found {
		t.Fatal("expected found=true after inserting rows")
	}
	if !ts.Equal(later) {
		t.Errorf("expected latest timestamp == %v, got %v", later, ts)
	}
}

func TestListCommitsInWindow(t *testing.T) {
	db := scratchDB(t, "history")
	ctx := context.Background()

	const marker = "lciw"
	c1Hash := marker + "-c1"
	cOldHash := marker + "-c-old"
	pathA := "/tmp/" + marker + "-a.go"
	pathB := "/tmp/" + marker + "-b.go"

	// Seed two files.
	fileAID, err := db.UpsertFile(ctx, &FileRecord{
		Path:        pathA,
		PackageName: "testpkg",
		Checksum:    "checksum-a-" + marker,
		Language:    "go",
		CommitSHA:   "commit-" + marker,
	})
	if err != nil {
		t.Fatalf("UpsertFile a: %v", err)
	}
	fileBID, err := db.UpsertFile(ctx, &FileRecord{
		Path:        pathB,
		PackageName: "testpkg",
		Checksum:    "checksum-b-" + marker,
		Language:    "go",
		CommitSHA:   "commit-" + marker,
	})
	if err != nil {
		t.Fatalf("UpsertFile b: %v", err)
	}

	// c1 is inside the 12-month window (24 hours ago).
	// Use a truncated timestamp so we don't fight Postgres microsecond precision.
	// c1/a and c1/b are deliberately inserted 5 minutes apart so we can assert
	// the returned timestamp is MIN(committed_at) rather than MAX or arbitrary.
	insideTSEarly := time.Now().Add(-24 * time.Hour).UTC().Truncate(time.Second)
	insideTSLate := insideTSEarly.Add(5 * time.Minute)
	// c_old is outside the window (400 days ago).
	outsideTS := time.Now().Add(-400 * 24 * time.Hour).UTC().Truncate(time.Second)

	// c1 touches both files (two file_history rows, same commit_hash).
	if err := db.InsertFileHistory(ctx, &FileHistoryRecord{
		FileID:      fileAID,
		CommitHash:  c1Hash,
		Author:      "test-author",
		CommittedAt: insideTSEarly,
		ChangeType:  "modified",
	}); err != nil {
		t.Fatalf("InsertFileHistory c1/a: %v", err)
	}
	if err := db.InsertFileHistory(ctx, &FileHistoryRecord{
		FileID:      fileBID,
		CommitHash:  c1Hash,
		Author:      "test-author",
		CommittedAt: insideTSLate,
		ChangeType:  "modified",
	}); err != nil {
		t.Fatalf("InsertFileHistory c1/b: %v", err)
	}
	// c_old touches only file a, outside window.
	if err := db.InsertFileHistory(ctx, &FileHistoryRecord{
		FileID:      fileAID,
		CommitHash:  cOldHash,
		Author:      "test-author",
		CommittedAt: outsideTS,
		ChangeType:  "modified",
	}); err != nil {
		t.Fatalf("InsertFileHistory c_old/a: %v", err)
	}

	all, err := db.ListCommitsInWindow(ctx, 12)
	if err != nil {
		t.Fatalf("ListCommitsInWindow: %v", err)
	}

	if len(all) != 1 {
		t.Fatalf("expected exactly one commit in window, got %d: %+v", len(all), all)
	}
	got := all[0]
	if got.Hash != c1Hash {
		t.Errorf("hash: want %q, got %q", c1Hash, got.Hash)
	}
	if len(got.Files) != 2 {
		t.Fatalf("expected 2 files for c1, got %d: %+v", len(got.Files), got.Files)
	}
	// ARRAY_AGG is ORDER BY path in the query — so Files should be sorted.
	wantFiles := []string{pathA, pathB} // pathA ends in "-a.go", pathB ends in "-b.go"
	for i, f := range wantFiles {
		if got.Files[i] != f {
			t.Errorf("Files[%d]: want %q, got %q (full: %v)", i, f, got.Files[i], got.Files)
		}
	}
	// Timestamp should match the EARLIER of c1's two inserts — the query uses
	// MIN(committed_at). Within a second tolerance for Postgres truncation /
	// pgx UTC round-trip.
	delta := got.Timestamp.Sub(insideTSEarly)
	if delta < -time.Second || delta > time.Second {
		t.Errorf("timestamp: want ~%v (MIN of c1 inserts), got %v (delta %v)", insideTSEarly, got.Timestamp, delta)
	}

	// --- Empty-window case: months=0 means NOW() - 0 = NOW(), so nothing in
	// the past qualifies. All seeded rows are in the past.
	t.Run("empty_window", func(t *testing.T) {
		empty, err := db.ListCommitsInWindow(ctx, 0)
		if err != nil {
			t.Fatalf("ListCommitsInWindow(0): %v", err)
		}
		if len(empty) != 0 {
			t.Errorf("expected no commits in zero-month window, got %+v", empty)
		}
	})
}
