package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/hman-pro/projectlens/internal/workspace"
)

// mkGitDir creates dir with an empty .git directory and returns its
// symlink-resolved path.
func mkGitDir(t *testing.T, dir string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	r, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// writeRegistry writes body to <dir>/workspaces.yaml and returns its path.
func writeRegistry(t *testing.T, dir, body string) string {
	t.Helper()
	p := filepath.Join(dir, "workspaces.yaml")
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// probeScope runs a probe subcommand under the real root and returns the
// scope loadScope resolved, or its error.
func probeScope(t *testing.T, args ...string) (*scope, error) {
	t.Helper()
	root := newRootCmd()
	var got *scope
	root.AddCommand(&cobra.Command{
		Use: "probe",
		RunE: func(cmd *cobra.Command, _ []string) error {
			sc, err := loadScope(cmd)
			got = sc
			return err
		},
	})
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs(append([]string{"probe"}, args...))
	return got, root.Execute()
}

func twoWorkspaceRegistry(t *testing.T, defaultWS string) string {
	t.Helper()
	dir := t.TempDir()
	mkGitDir(t, filepath.Join(dir, "one", "a"))
	mkGitDir(t, filepath.Join(dir, "two", "b"))
	body := "database_url: postgres://reg@localhost/x\n"
	if defaultWS != "" {
		body += "default_workspace: " + defaultWS + "\n"
	}
	body += "workspaces:\n  - slug: one\n    root: one\n  - slug: two\n    root: two\n"
	return writeRegistry(t, dir, body)
}

func TestScopeWorkspaceFlagWins(t *testing.T) {
	reg := twoWorkspaceRegistry(t, "one")
	sc, err := probeScope(t, "--registry", reg, "--workspace", "two")
	if err != nil {
		t.Fatal(err)
	}
	if sc.Workspace.Slug != "two" {
		t.Fatalf("workspace = %s, want two", sc.Workspace.Slug)
	}
}

func TestScopeDefaultWorkspace(t *testing.T) {
	reg := twoWorkspaceRegistry(t, "two")
	sc, err := probeScope(t, "--registry", reg)
	if err != nil {
		t.Fatal(err)
	}
	if sc.Workspace.Slug != "two" {
		t.Fatalf("workspace = %s, want the default two", sc.Workspace.Slug)
	}
}

func TestScopeOnlyWorkspace(t *testing.T) {
	dir := t.TempDir()
	mkGitDir(t, filepath.Join(dir, "solo", "a"))
	reg := writeRegistry(t, dir, "database_url: postgres://reg@localhost/x\nworkspaces:\n  - slug: solo\n    root: solo\n")
	sc, err := probeScope(t, "--registry", reg)
	if err != nil {
		t.Fatal(err)
	}
	if sc.Workspace.Slug != "solo" {
		t.Fatalf("workspace = %s, want solo", sc.Workspace.Slug)
	}
}

func TestScopeNoWorkspaceSelectedListsWorkspaces(t *testing.T) {
	reg := twoWorkspaceRegistry(t, "")
	_, err := probeScope(t, "--registry", reg)
	if err == nil || !strings.Contains(err.Error(), "one, two") {
		t.Fatalf("want an error listing the workspaces, got %v", err)
	}
}

func TestScopeUnknownWorkspace(t *testing.T) {
	reg := twoWorkspaceRegistry(t, "")
	_, err := probeScope(t, "--registry", reg, "--workspace", "nope")
	if err == nil || !strings.Contains(err.Error(), "one, two") {
		t.Fatalf("want an error listing the workspaces, got %v", err)
	}
}

func TestScopeRepoFlag(t *testing.T) {
	reg := twoWorkspaceRegistry(t, "one")
	sc, err := probeScope(t, "--registry", reg, "--repo", "a")
	if err != nil {
		t.Fatal(err)
	}
	if sc.Repo != "a" {
		t.Fatalf("repo = %q", sc.Repo)
	}
}

func TestResolveDatabaseURL(t *testing.T) {
	env := func(v string) func(string) string {
		return func(k string) string {
			if k == "PROJECTLENS_DATABASE_URL" {
				return v
			}
			return ""
		}
	}
	cases := []struct {
		flag, env, reg, want string
	}{
		{"flag", "env", "reg", "flag"},
		{"", "env", "reg", "env"},
		{"", "", "reg", "reg"},
	}
	for _, c := range cases {
		if got := resolveDatabaseURL(c.flag, env(c.env), c.reg); got != c.want {
			t.Errorf("resolveDatabaseURL(%q, %q, %q) = %q, want %q", c.flag, c.env, c.reg, got, c.want)
		}
	}
}

func TestScopeDBPrecedence(t *testing.T) {
	reg := twoWorkspaceRegistry(t, "one")
	t.Setenv("PROJECTLENS_DATABASE_URL", "postgres://env@localhost/x")
	sc, err := probeScope(t, "--registry", reg)
	if err != nil {
		t.Fatal(err)
	}
	if sc.Registry.DatabaseURL != "postgres://env@localhost/x" {
		t.Fatalf("env should override the registry, got %s", sc.Registry.DatabaseURL)
	}
	sc, err = probeScope(t, "--registry", reg, "--db", "postgres://flag@localhost/x")
	if err != nil {
		t.Fatal(err)
	}
	if sc.Registry.DatabaseURL != "postgres://flag@localhost/x" {
		t.Fatalf("--db should win, got %s", sc.Registry.DatabaseURL)
	}
}

func members(t *testing.T, dir string, slugs ...string) []workspace.Member {
	t.Helper()
	var out []workspace.Member
	for _, s := range slugs {
		out = append(out, workspace.Member{Slug: s, Path: mkGitDir(t, filepath.Join(dir, s))})
	}
	return out
}

func TestPickMemberRepoFlag(t *testing.T) {
	ms := members(t, t.TempDir(), "a", "b")
	got, err := pickMember(ms, "b", "/")
	if err != nil || got != "b" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestPickMemberUnknownRepoListsMembers(t *testing.T) {
	ms := members(t, t.TempDir(), "a", "b")
	_, err := pickMember(ms, "zzz", "/")
	if err == nil || !strings.Contains(err.Error(), `"zzz"`) || !strings.Contains(err.Error(), "a, b") {
		t.Fatalf("want an error naming zzz and listing a, b; got %v", err)
	}
}

func TestPickMemberFromCwd(t *testing.T) {
	dir := t.TempDir()
	ms := members(t, dir, "a", "ab")
	sub := filepath.Join(ms[1].Path, "pkg", "x")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := pickMember(ms, "", sub)
	if err != nil || got != "ab" {
		t.Fatalf("got %q, %v; want ab (and not the prefix-sharing a)", got, err)
	}
	got, err = pickMember(ms, "", ms[0].Path)
	if err != nil || got != "a" {
		t.Fatalf("got %q, %v; want a", got, err)
	}
}

func TestPickMemberFromSymlinkedCwd(t *testing.T) {
	dir := t.TempDir()
	ms := members(t, dir, "a", "b")
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(ms[1].Path, link); err != nil {
		t.Fatal(err)
	}
	got, err := pickMember(ms, "", link)
	if err != nil || got != "b" {
		t.Fatalf("got %q, %v; want b", got, err)
	}
}

func TestPickMemberOnlyMember(t *testing.T) {
	ms := members(t, t.TempDir(), "solo")
	got, err := pickMember(ms, "", t.TempDir())
	if err != nil || got != "solo" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestPickMemberAmbiguousListsMembers(t *testing.T) {
	ms := members(t, t.TempDir(), "a", "b")
	_, err := pickMember(ms, "", t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "a, b") || !strings.Contains(err.Error(), "--repo") {
		t.Fatalf("want an error listing a, b and naming --repo; got %v", err)
	}
}

func TestPickMemberNoMembers(t *testing.T) {
	if _, err := pickMember(nil, "", t.TempDir()); err == nil {
		t.Fatal("want an error for a workspace with no members")
	}
}
