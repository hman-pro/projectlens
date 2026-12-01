//go:build integration

package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/hman-pro/projectlens/internal/storage"
	"github.com/hman-pro/projectlens/internal/workspace"
)

// TestKnowledgeWorkspaceScope covers T037: `lens knowledge ... --scope
// workspace` reads and deletes the catalog's workspace entries, while the
// default scope keeps reading the member.
func TestKnowledgeWorkspaceScope(t *testing.T) {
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
	slug := "k" + hex.EncodeToString(b)
	// Registered after root.Close, so it runs first.
	defer dropWorkspaceSchemas(root, slug)

	dir := t.TempDir()
	for _, r := range []string{"alpha", "beta"} {
		gitRepo(t, filepath.Join(dir, "src", r))
	}
	reg := writeRegistry(t, dir, "database_url: "+url+"\nworkspaces:\n  - slug: "+slug+"\n    root: src\n")
	base := []string{"--registry", reg, "--workspace", slug}
	if out, err := lensRun(t, append(base, "migrate")...); err != nil {
		t.Fatalf("migrate: %v\n%s", err, out)
	}

	cat, err := storage.ConnectScoped(ctx, url, workspace.CatalogSchemaName(slug), storage.PoolOptions{MaxConns: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer cat.Close()
	alpha, err := storage.ConnectScoped(ctx, url, workspace.MemberSchemaName(slug, "alpha"), storage.PoolOptions{MaxConns: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer alpha.Close()

	wsID, _, err := cat.InsertKnowledgeEntry(ctx, &storage.KnowledgeEntry{Category: "convention", Title: "Errors are problem details", Body: "RFC 7807."})
	if err != nil {
		t.Fatal(err)
	}
	if err := cat.InsertMemberAnchor(ctx, storage.MemberAnchor{
		KnowledgeID: wsID, Repo: "beta", AnchorType: "symbol", Ref: "go billing . Charge().", RawRef: "Charge",
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := alpha.InsertKnowledgeEntry(ctx, &storage.KnowledgeEntry{Category: "lesson", Title: "Alpha only", Body: "b"}); err != nil {
		t.Fatal(err)
	}
	id := strconv.FormatInt(wsID, 10)

	run := func(args ...string) string {
		t.Helper()
		out, err := lensRun(t, append(append([]string{}, base...), args...)...)
		if err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
		return out
	}

	if out := run("knowledge", "list", "--scope", "workspace"); !strings.Contains(out, "Errors are problem details") || strings.Contains(out, "Alpha only") {
		t.Fatalf("workspace list:\n%s", out)
	}
	if out := run("--repo", "alpha", "knowledge", "list"); !strings.Contains(out, "Alpha only") || strings.Contains(out, "problem details") {
		t.Fatalf("repo list:\n%s", out)
	}
	if out := run("knowledge", "show", id, "--scope", "workspace"); !strings.Contains(out, `"title": "Errors are problem details"`) {
		t.Fatalf("workspace show:\n%s", out)
	}
	for _, args := range [][]string{
		{"knowledge", "search", "--scope", "workspace", "--anchor", "symbol:Charge"},
		{"knowledge", "search", "--scope", "workspace", "--anchor", "symbol:go billing . Charge()."},
		{"--repo", "beta", "knowledge", "search", "--scope", "workspace", "--anchor", "symbol:Charge"},
	} {
		if out := run(args...); !strings.Contains(out, "#"+id+" [convention] Errors are problem details") {
			t.Fatalf("%v:\n%s", args, out)
		}
	}
	// Inside member alpha's directory, no --repo still searches every member.
	t.Chdir(filepath.Join(dir, "src", "alpha"))
	if out := run("knowledge", "search", "--scope", "workspace", "--anchor", "symbol:Charge"); !strings.Contains(out, "#"+id+" ") {
		t.Fatalf("workspace anchor search from alpha's directory was narrowed:\n%s", out)
	}
	if out := run("--repo", "alpha", "knowledge", "search", "--scope", "workspace", "--anchor", "symbol:Charge"); strings.TrimSpace(out) != "" {
		t.Fatalf("anchor in beta found under --repo alpha:\n%s", out)
	}
	if out := run("knowledge", "delete", id, "--scope", "workspace"); !strings.Contains(out, "deleted entry "+id) {
		t.Fatalf("workspace delete:\n%s", out)
	}
	if e, err := cat.GetKnowledgeEntry(ctx, wsID); err != nil || e != nil {
		t.Fatalf("entry after delete = %+v, %v", e, err)
	}
	if ids, err := cat.KnowledgeIDsForMemberAnchor(ctx, "beta", "symbol", "Charge", 10); err != nil || len(ids) != 0 {
		t.Fatalf("member anchors after delete = %v, %v", ids, err)
	}
}
