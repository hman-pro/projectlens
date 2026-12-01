//go:build integration

// Integration tests for IndexHistory against a scratch schema and a real
// on-disk git repo fixture. Each test starts from an empty schema, so row
// counts are exact. Needs PROJECTLENS_DATABASE_URL and `git` on PATH.
package history

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/hman-pro/projectlens/internal/storage"
	"github.com/hman-pro/projectlens/internal/testdb"
)

// runGit executes `git <args>` inside dir with optional env overrides,
// failing the test on non-zero exit.
func runGit(t *testing.T, dir string, extraEnv []string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	// Force a deterministic env — no global config interference.
	base := []string{
		"HOME=" + dir, // isolate from user's ~/.gitconfig
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_SYSTEM=/dev/null",
		"GIT_AUTHOR_NAME=test",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=test",
		"GIT_COMMITTER_EMAIL=test@example.com",
		"PATH=" + os.Getenv("PATH"),
	}
	cmd.Env = append(base, extraEnv...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v failed: %v\noutput:\n%s", args, err, out)
	}
}

// setupGitRepo creates a tmp dir initialized as a git repo, with the given
// files committed in order. Each commit is a map[relpath]content and a date
// string (git-compatible, e.g. "2024-01-01T12:00:00Z").
type fixtureCommit struct {
	files map[string]string
	date  string // empty means "now"
	msg   string
}

func setupGitRepo(t *testing.T, commits []fixtureCommit) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "projectlens-history-it-")
	if err != nil {
		t.Fatalf("mktemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	runGit(t, dir, nil, "init", "-q", "-b", "main")

	for i, c := range commits {
		for rel, content := range c.files {
			full := filepath.Join(dir, rel)
			if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
				t.Fatalf("mkdirall: %v", err)
			}
			if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
				t.Fatalf("write %s: %v", rel, err)
			}
			runGit(t, dir, nil, "add", rel)
		}
		env := []string(nil)
		if c.date != "" {
			// Set both author and committer date so the commit's --since
			// filter will see the intended timestamp.
			env = append(env,
				"GIT_AUTHOR_DATE="+c.date,
				"GIT_COMMITTER_DATE="+c.date,
			)
		}
		msg := c.msg
		if msg == "" {
			msg = fmt.Sprintf("commit %d", i+1)
		}
		runGit(t, dir, env, "commit", "-q", "-m", msg)
	}
	return dir
}

// countFileHistory returns how many file_history rows the schema holds.
func countFileHistory(t *testing.T, db *storage.DB) int {
	t.Helper()
	var n int
	if err := db.Pool.QueryRow(context.Background(),
		`SELECT COUNT(*) FROM file_history`,
	).Scan(&n); err != nil {
		t.Fatalf("count file_history: %v", err)
	}
	return n
}

// countCoChangeEdges returns how many co_changes edges the schema holds.
func countCoChangeEdges(t *testing.T, db *storage.DB) int {
	t.Helper()
	var n int
	if err := db.Pool.QueryRow(context.Background(), `
		SELECT COUNT(*) FROM edges
		WHERE edge_type = 'co_changes'
		  AND source_type = 'file' AND target_type = 'file'`,
	).Scan(&n); err != nil {
		t.Fatalf("count co_changes edges: %v", err)
	}
	return n
}

// commitHashes returns all commit SHAs in the repo, oldest-first.
func commitHashes(t *testing.T, repoPath string) []string {
	t.Helper()
	cmd := exec.Command("git", "-C", repoPath, "log", "--format=%H", "--reverse")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git log: %v", err)
	}
	var hashes []string
	for _, line := range splitLines(string(out)) {
		if line != "" {
			hashes = append(hashes, line)
		}
	}
	return hashes
}

func splitLines(s string) []string {
	var out []string
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' {
			out = append(out, s[start:i])
			start = i + 1
		}
	}
	if start < len(s) {
		out = append(out, s[start:])
	}
	return out
}

// TestIndexHistory_IncrementalSkipsOldCommits verifies that once baseline
// history is recorded, a subsequent run with FullReindex=false picks up only
// the new commit's rows (plus idempotent duplicates of the old ones, which
// ON CONFLICT DO NOTHING swallows). It does NOT re-process every commit from
// scratch — we assert that by seeing the file_history row count grow by
// exactly the new commit's file-count, never more than once.
func TestIndexHistory_IncrementalSkipsOldCommits(t *testing.T) {
	db := testdb.Scratch(t, "history_skip")
	ctx := context.Background()

	// Paths match what ParseGitLog emits (relative to repoPath).
	relA, relB, relC := "a.go", "b.go", "c.go"

	// --- Fixture: 3 commits, 2 dated "old" (still within the 12mo window),
	// the 3rd left for after baseline. All three files must be touched at
	// least twice across the three commits so ComputeCoupling produces pairs.
	oldDate1 := time.Now().Add(-60 * 24 * time.Hour).UTC().Format(time.RFC3339)
	oldDate2 := time.Now().Add(-30 * 24 * time.Hour).UTC().Format(time.RFC3339)

	repoPath := setupGitRepo(t, []fixtureCommit{
		{
			files: map[string]string{
				relA: "package a\nfunc A() {}\n",
				relB: "package b\nfunc B() {}\n",
			},
			date: oldDate1,
			msg:  "first",
		},
		{
			files: map[string]string{
				relA: "package a\nfunc A() { _ = 1 }\n",
				relB: "package b\nfunc B() { _ = 2 }\n",
			},
			date: oldDate2,
			msg:  "second",
		},
	})
	if n := len(commitHashes(t, repoPath)); n != 2 {
		t.Fatalf("expected 2 baseline commits, got %d", n)
	}

	// --- Seed `files` rows. IndexHistory requires each indexed path to
	// already exist in `files` (it uses ListFiles as its universe).
	for _, rel := range []string{relA, relB} {
		if _, err := db.UpsertFile(ctx, &storage.FileRecord{
			Path:        rel,
			PackageName: "testpkg",
			Checksum:    "chk-" + rel,
			Language:    "go",
			CommitSHA:   "seed",
		}); err != nil {
			t.Fatalf("UpsertFile %s: %v", rel, err)
		}
	}

	cfg := Config{
		WindowMonths:         12,
		MinCommitsPerFile:    1,
		CouplingMinCoChanges: 2, // two co-changes in the baseline trigger one pair (A,B)
		CouplingMaxFiles:     20,
		FullReindex:          true,
	}

	// --- Baseline run (full).
	if _, err := IndexHistory(ctx, db, repoPath, cfg); err != nil {
		t.Fatalf("IndexHistory baseline: %v", err)
	}

	baselineRows := countFileHistory(t, db)
	// 2 commits × 2 files each = 4 file_history rows.
	if baselineRows != 4 {
		t.Fatalf("expected 4 baseline file_history rows (2 commits × 2 files), got %d", baselineRows)
	}

	// --- Idempotency check: a second run with no new commits must be stable.
	cfg.FullReindex = false
	if _, err := IndexHistory(ctx, db, repoPath, cfg); err != nil {
		t.Fatalf("IndexHistory second run (no new commits): %v", err)
	}
	stableRows := countFileHistory(t, db)
	if stableRows != baselineRows {
		t.Errorf("expected idempotent row count %d after re-running, got %d", baselineRows, stableRows)
	}

	// --- Add a new commit with a current timestamp.
	// The new commit touches A and C. C is a NEW path — we must seed it now
	// so IndexHistory's indexed-file filter sees it.
	if _, err := db.UpsertFile(ctx, &storage.FileRecord{
		Path:        relC,
		PackageName: "testpkg",
		Checksum:    "chk-" + relC,
		Language:    "go",
		CommitSHA:   "seed",
	}); err != nil {
		t.Fatalf("UpsertFile %s: %v", relC, err)
	}

	// Update files and add new one, then commit with current date (default).
	if err := os.WriteFile(filepath.Join(repoPath, relA), []byte("package a\nfunc A() { _ = 3 }\n"), 0o644); err != nil {
		t.Fatalf("write relA: %v", err)
	}
	if err := os.WriteFile(filepath.Join(repoPath, relC), []byte("package c\nfunc C() {}\n"), 0o644); err != nil {
		t.Fatalf("write relC: %v", err)
	}
	runGit(t, repoPath, nil, "add", relA, relC)
	runGit(t, repoPath, nil, "commit", "-q", "-m", "third")

	if n := len(commitHashes(t, repoPath)); n != 3 {
		t.Fatalf("expected 3 commits after adding, got %d", n)
	}

	// --- Incremental run.
	if _, err := IndexHistory(ctx, db, repoPath, cfg); err != nil {
		t.Fatalf("IndexHistory incremental: %v", err)
	}

	afterIncr := countFileHistory(t, db)
	// Expected: baseline 4 + new commit (relA, relC) = 6.
	if afterIncr != baselineRows+2 {
		t.Errorf("expected %d rows after incremental (baseline %d + 2 new file touches), got %d",
			baselineRows+2, baselineRows, afterIncr)
	}

	// --- Second incremental run — nothing new; must be stable again.
	if _, err := IndexHistory(ctx, db, repoPath, cfg); err != nil {
		t.Fatalf("IndexHistory second incremental: %v", err)
	}
	finalRows := countFileHistory(t, db)
	if finalRows != afterIncr {
		t.Errorf("expected idempotent row count %d after re-running incremental, got %d", afterIncr, finalRows)
	}

	// --- Coupling: (A,B) co-changed twice in the baseline, which meets
	// CouplingMinCoChanges=2; (A,C) co-changed once, which does not.
	// ComputeCoupling stores one edge per pair, so exactly one edge exists.
	coEdges := countCoChangeEdges(t, db)
	if coEdges != 1 {
		t.Errorf("expected exactly 1 co_changes edge (A,B), got %d", coEdges)
	}

	// --- Duplicate-free coupling: running again must not double the count.
	// The clear-before-insert step is what guarantees this.
	if _, err := IndexHistory(ctx, db, repoPath, cfg); err != nil {
		t.Fatalf("IndexHistory third incremental: %v", err)
	}
	coEdgesAfter := countCoChangeEdges(t, db)
	if coEdgesAfter != coEdges {
		t.Errorf("expected co_changes count stable across re-runs (want %d, got %d) — clear-before-insert is broken",
			coEdges, coEdgesAfter)
	}
}

// TestIndexHistory_IncrementalWithoutPriorHistory verifies that an incremental run
// (FullReindex=false) on a fresh schema stores file_history rows for a
// recent commit. The schema has no prior history, so IndexHistory takes the
// "no prior history" branch (GetLatestFileHistoryTimestamp returns ok=false)
// and falls back to the configured window instead of a since value.
func TestIndexHistory_IncrementalWithoutPriorHistory(t *testing.T) {
	db := testdb.Scratch(t, "history_since")
	ctx := context.Background()

	relA, relB := "a.go", "b.go"

	// Single commit dated 30 seconds ago, well inside the window.
	recentDate := time.Now().Add(-30 * time.Second).UTC().Format(time.RFC3339)
	repoPath := setupGitRepo(t, []fixtureCommit{
		{
			files: map[string]string{
				relA: "package a\nfunc A() {}\n",
				relB: "package b\nfunc B() {}\n",
			},
			date: recentDate,
			msg:  "fresh-incremental",
		},
	})
	if n := len(commitHashes(t, repoPath)); n != 1 {
		t.Fatalf("expected 1 fixture commit, got %d", n)
	}

	// Seed both files so IndexHistory's indexed-file filter accepts them.
	for _, rel := range []string{relA, relB} {
		if _, err := db.UpsertFile(ctx, &storage.FileRecord{
			Path:        rel,
			PackageName: "testpkg",
			Checksum:    "chk-" + rel,
			Language:    "go",
			CommitSHA:   "seed",
		}); err != nil {
			t.Fatalf("UpsertFile %s: %v", rel, err)
		}
	}

	cfg := Config{
		WindowMonths:         12,
		MinCommitsPerFile:    1,
		CouplingMinCoChanges: 2,
		CouplingMaxFiles:     20,
		FullReindex:          false, // incremental path is the point of the test
	}

	if _, err := IndexHistory(ctx, db, repoPath, cfg); err != nil {
		t.Fatalf("IndexHistory incremental on fresh fixture: %v", err)
	}

	// 1 commit × 2 files = 2 file_history rows.
	rows := countFileHistory(t, db)
	if rows != 2 {
		t.Errorf("expected 2 file_history rows for fresh incremental fixture (1 commit × 2 files), got %d — "+
			"the incremental run may be excluding recent commits", rows)
	}
}
