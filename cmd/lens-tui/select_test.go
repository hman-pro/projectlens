package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hman-pro/projectlens/internal/workspace"
)

func members(t *testing.T) (root string, ms []workspace.Member) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"alpha", "beta"} {
		p := filepath.Join(root, s, "src")
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
		ms = append(ms, workspace.Member{Slug: s, Path: filepath.Join(root, s)})
	}
	return root, ms
}

func TestPickMember(t *testing.T) {
	root, ms := members(t)

	got, err := pickMember(ms, "beta", filepath.Join(root, "alpha"))
	if err != nil || got.Slug != "beta" {
		t.Fatalf("env wins over cwd: %v %v", got, err)
	}
	got, err = pickMember(ms, "", filepath.Join(root, "beta", "src"))
	if err != nil || got.Slug != "beta" {
		t.Fatalf("cwd inside beta: %v %v", got, err)
	}
	got, err = pickMember(ms, "", t.TempDir())
	if err != nil || got.Slug != "alpha" {
		t.Fatalf("first member fallback: %v %v", got, err)
	}
	if _, err = pickMember(ms, "nope", root); err == nil || !strings.Contains(err.Error(), "alpha, beta") {
		t.Fatalf("unknown REPO: %v", err)
	}
	if _, err = pickMember(nil, "", root); err == nil {
		t.Fatal("no members must fail")
	}
}
