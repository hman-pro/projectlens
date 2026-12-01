//go:build integration

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hman-pro/projectlens/internal/storage"
	"github.com/hman-pro/projectlens/internal/workspace"
)

// gitRepo creates a git repository at dir with one committed file.
func gitRepo(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init", "-q"},
		{"add", "."},
		{"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "init"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
}

// lensRun runs the real root command in-process and returns its stdout.
func lensRun(t *testing.T, args ...string) (string, error) {
	t.Helper()
	root := newRootCmd()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(os.Stderr)
	root.SetArgs(args)
	err := root.Execute()
	return out.String(), err
}

type runStats struct{ count, maxID int64 }

func memberRuns(t *testing.T, root *storage.DB, schema string) runStats {
	t.Helper()
	var s runStats
	if err := root.Pool.QueryRow(context.Background(),
		"SELECT count(*), coalesce(max(id), 0) FROM "+storage.QuoteSchema(schema)+".index_runs").Scan(&s.count, &s.maxID); err != nil {
		t.Fatalf("index_runs in %s: %v", schema, err)
	}
	return s
}

func dropWorkspaceSchemas(root *storage.DB, slug string) {
	bg := context.Background()
	rows, err := root.Pool.Query(bg, `SELECT schema_name FROM information_schema.schemata WHERE schema_name LIKE $1`,
		strings.ReplaceAll("ws_"+slug, "_", `\_`)+"%")
	if err != nil {
		return
	}
	var names []string
	for rows.Next() {
		var n string
		_ = rows.Scan(&n)
		names = append(names, n)
	}
	rows.Close()
	for _, n := range names {
		_, _ = root.Pool.Exec(bg, "DROP SCHEMA IF EXISTS "+storage.QuoteSchema(n)+" CASCADE")
	}
}

// TestWorkspaceIndexEndToEnd covers US1: migrate and index a three-member
// workspace into separate schemas with a recorded workspace run; re-index one
// member without touching the others (FR-010, SC-002); a broken member fails
// alone (FR-011).
func TestWorkspaceIndexEndToEnd(t *testing.T) {
	url := os.Getenv("PROJECTLENS_DATABASE_URL")
	if url == "" {
		t.Skip("PROJECTLENS_DATABASE_URL not set")
	}
	ctx := context.Background()
	root, err := storage.ConnectRoot(ctx, url)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer root.Close()

	b := make([]byte, 4)
	_, _ = rand.Read(b)
	slug := "t" + hex.EncodeToString(b)
	// Registered after root.Close, so it runs first.
	defer dropWorkspaceSchemas(root, slug)

	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	for _, r := range []string{"alpha", "beta", "gamma"} {
		gitRepo(t, filepath.Join(src, r))
	}
	reg := writeRegistry(t, dir, "database_url: "+url+"\nworkspaces:\n  - slug: "+slug+"\n    root: src\n")
	base := []string{"--registry", reg, "--workspace", slug}

	out, err := lensRun(t, append(base, "migrate")...)
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if !strings.Contains(out, "migrations up to date (workspace "+slug+")") {
		t.Fatalf("migrate output:\n%s", out)
	}
	schemas := map[string]string{}
	for _, r := range []string{"alpha", "beta", "gamma"} {
		schemas[r] = workspace.MemberSchemaName(slug, r)
		var ok bool
		if err := root.Pool.QueryRow(ctx,
			`SELECT EXISTS(SELECT 1 FROM information_schema.schemata WHERE schema_name = $1)`, schemas[r]).Scan(&ok); err != nil || !ok {
			t.Fatalf("schema %s missing (err %v)", schemas[r], err)
		}
	}

	// Workspace-wide index run.
	out, err = lensRun(t, append(base, "index-datastore")...)
	if err != nil {
		t.Fatalf("index-datastore: %v\n%s", err, out)
	}
	for _, r := range []string{"alpha", "beta", "gamma"} {
		if !strings.Contains(out, r+": succeeded\n") {
			t.Fatalf("summary lacks %s succeeded:\n%s", r, out)
		}
		if s := memberRuns(t, root, schemas[r]); s.count != 1 {
			t.Fatalf("%s index_runs = %d, want 1", r, s.count)
		}
	}
	cat, err := storage.ConnectScoped(ctx, url, workspace.CatalogSchemaName(slug), storage.PoolOptions{MaxConns: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer cat.Close()
	wr, err := cat.LatestWorkspaceRun(ctx)
	if err != nil || wr == nil {
		t.Fatalf("latest workspace run: %v, %v", wr, err)
	}
	if wr.Command != "index-datastore" || wr.Status != "completed" || len(wr.Members) != 3 {
		t.Fatalf("workspace run = %+v", wr)
	}
	if !strings.Contains(out, "workspace run ") || !strings.HasSuffix(out, ": completed\n") {
		t.Fatalf("summary lacks the run line:\n%s", out)
	}

	// Re-index one member: the others are untouched and no workspace run is
	// recorded.
	alphaBefore := memberRuns(t, root, schemas["alpha"])
	gammaBefore := memberRuns(t, root, schemas["gamma"])
	if _, err := lensRun(t, append(base, "--repo", "beta", "index-datastore")...); err != nil {
		t.Fatalf("index-datastore --repo beta: %v", err)
	}
	if s := memberRuns(t, root, schemas["beta"]); s.count != 2 {
		t.Fatalf("beta index_runs = %d, want 2", s.count)
	}
	if memberRuns(t, root, schemas["alpha"]) != alphaBefore || memberRuns(t, root, schemas["gamma"]) != gammaBefore {
		t.Fatal("single-member run touched other members' index_runs")
	}
	if wr2, _ := cat.LatestWorkspaceRun(ctx); wr2 == nil || wr2.ID != wr.ID {
		t.Fatalf("single-member run recorded a workspace run: %+v", wr2)
	}

	// A broken member fails alone.
	gammaGit := filepath.Join(src, "gamma", ".git")
	if err := os.RemoveAll(gammaGit); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(gammaGit, []byte("gitdir: /nonexistent/projectlens-test\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err = lensRun(t, append(base, "index-history")...)
	var ee *exitError
	if !errors.As(err, &ee) || ee.code != 1 {
		t.Fatalf("want exit 1, got %v\n%s", err, out)
	}
	for _, r := range []string{"alpha", "beta"} {
		if !strings.Contains(out, r+": succeeded\n") {
			t.Fatalf("summary lacks %s succeeded:\n%s", r, out)
		}
	}
	if !strings.Contains(out, "gamma: failed (") || !strings.HasSuffix(out, ": failed\n") {
		t.Fatalf("summary lacks gamma failed / run failed:\n%s", out)
	}
	wr3, err := cat.LatestWorkspaceRun(ctx)
	if err != nil || wr3 == nil || wr3.Status != "failed" || wr3.Members["gamma"].Outcome != "failed" ||
		wr3.Members["alpha"].Outcome != "succeeded" || wr3.Members["gamma"].Reason == "" {
		t.Fatalf("broken run = %+v, %v", wr3, err)
	}
}

// TestWorkspacePruneCLI covers US5: prune refuses an active member and an
// unknown repo (error, so exit 1), and removes a missing one.
func TestWorkspacePruneCLI(t *testing.T) {
	url := os.Getenv("PROJECTLENS_DATABASE_URL")
	if url == "" {
		t.Skip("PROJECTLENS_DATABASE_URL not set")
	}
	ctx := context.Background()
	root, err := storage.ConnectRoot(ctx, url)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer root.Close()
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	slug := "t" + hex.EncodeToString(b)
	defer dropWorkspaceSchemas(root, slug)

	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	for _, r := range []string{"alpha", "beta"} {
		gitRepo(t, filepath.Join(src, r))
	}
	reg := writeRegistry(t, dir, "database_url: "+url+"\nworkspaces:\n  - slug: "+slug+"\n    root: src\n")
	base := []string{"--registry", reg, "--workspace", slug}
	if _, err := lensRun(t, append(base, "migrate")...); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if _, err := lensRun(t, append(base, "workspace", "prune", "beta")...); err == nil || !strings.Contains(err.Error(), "is active") {
		t.Fatalf("prune active: err = %v", err)
	}
	if _, err := lensRun(t, append(base, "workspace", "prune", "nope")...); err == nil || !strings.Contains(err.Error(), "alpha, beta") {
		t.Fatalf("prune unknown: err = %v", err)
	}
	if err := os.RemoveAll(filepath.Join(src, "beta")); err != nil {
		t.Fatal(err)
	}
	if _, err := lensRun(t, append(base, "workspace", "sync")...); err != nil {
		t.Fatalf("sync: %v", err)
	}
	out, err := lensRun(t, append(base, "workspace", "prune", "beta")...)
	if err != nil {
		t.Fatalf("prune: %v", err)
	}
	want := "pruned beta (dropped schema " + workspace.MemberSchemaName(slug, "beta") + ")"
	if !strings.Contains(out, want) {
		t.Fatalf("output %q lacks %q", out, want)
	}
}
