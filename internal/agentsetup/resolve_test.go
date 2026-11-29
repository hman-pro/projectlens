package agentsetup

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hman-pro/projectlens/internal/workspace"
)

// writeRegistry writes <dir>/configs/workspaces.yaml with body.
func writeRegistry(t *testing.T, dir, body string) string {
	t.Helper()
	p := filepath.Join(dir, "configs", "workspaces.yaml")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// wsYAML declares one workspace per entry: {workspace slug, repo slug, repo path}.
func wsYAML(entries ...[3]string) string {
	out := "database_url: postgres://u:p@localhost/db\nworkspaces:\n"
	var order []string
	byWS := map[string][][3]string{}
	for _, e := range entries {
		if _, ok := byWS[e[0]]; !ok {
			order = append(order, e[0])
		}
		byWS[e[0]] = append(byWS[e[0]], e)
	}
	for _, w := range order {
		out += "  - slug: " + w + "\n    repos:\n"
		for _, e := range byWS[w] {
			out += "      - slug: " + e[1] + "\n        path: " + e[2] + "\n"
		}
	}
	return out
}

func evalDir(t *testing.T, p string) string {
	t.Helper()
	r, err := filepath.EvalSymlinks(p)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func envFor(cwd, baked string, vars map[string]string) Env {
	return Env{Cwd: cwd, BakedCheckout: baked, Getenv: func(k string) string { return vars[k] }}
}

func TestResolveURL_RegistryLookup(t *testing.T) {
	repo := newRepo(t)
	tgt := mustTarget(t, repo)
	body := wsYAML([3]string{"acme", "shop", repo})

	cwd := t.TempDir()
	writeRegistry(t, cwd, body)
	got, err := ResolveURL(envFor(cwd, "", nil), ResolveOpts{}, tgt)
	if err != nil || got != "http://localhost:8484/acme/shop/mcp" {
		t.Fatalf("cwd registry: %q %v", got, err)
	}

	baked := t.TempDir()
	writeRegistry(t, baked, body)
	got, err = ResolveURL(envFor(t.TempDir(), baked, nil), ResolveOpts{}, tgt)
	if err != nil || got != "http://localhost:8484/acme/shop/mcp" {
		t.Fatalf("baked registry: %q %v", got, err)
	}

	// $PROJECTLENS_REGISTRY and --registry are honored.
	reg := writeRegistry(t, t.TempDir(), body)
	got, err = ResolveURL(envFor(t.TempDir(), "", map[string]string{"PROJECTLENS_REGISTRY": reg}), ResolveOpts{}, tgt)
	if err != nil || got != "http://localhost:8484/acme/shop/mcp" {
		t.Fatalf("env registry: %q %v", got, err)
	}
	got, err = ResolveURL(envFor(t.TempDir(), "", nil), ResolveOpts{RegistryPath: reg, Port: 9000}, tgt)
	if err != nil || got != "http://localhost:9000/acme/shop/mcp" {
		t.Fatalf("explicit registry + port: %q %v", got, err)
	}
	got, _ = ResolveURL(envFor(t.TempDir(), "", map[string]string{"PROJECTLENS_REGISTRY": reg, "PROJECTLENS_MCP_PORT": "9100"}), ResolveOpts{}, tgt)
	if got != "http://localhost:9100/acme/shop/mcp" {
		t.Fatalf("env port: %q", got)
	}
}

func TestResolveURL_NoRegistry(t *testing.T) {
	tgt := mustTarget(t, newRepo(t))
	cwd, baked := t.TempDir(), t.TempDir()
	_, err := ResolveURL(envFor(cwd, baked, nil), ResolveOpts{}, tgt)
	if err == nil || !strings.Contains(err.Error(), filepath.Join(cwd, "configs", "workspaces.yaml")) {
		t.Fatalf("want error naming lookup locations, got %v", err)
	}
	_, err = ResolveURL(envFor(cwd, baked, nil), ResolveOpts{RegistryPath: filepath.Join(cwd, "nope.yaml")}, tgt)
	if err == nil {
		t.Fatal("expected error for missing explicit registry")
	}
}

func TestResolveURL_NotAMember(t *testing.T) {
	repo := newRepo(t)
	tgt := mustTarget(t, repo)
	cwd := t.TempDir()
	reg := writeRegistry(t, cwd, wsYAML([3]string{"acme", "other", newRepo(t)}))
	_, err := ResolveURL(envFor(cwd, "", nil), ResolveOpts{}, tgt)
	want := "repository " + repo + " is not a member of any workspace in " + reg +
		"; add it to a workspace (root: or repos:) and run lens workspace sync, or pass --url"
	if err == nil || err.Error() != want {
		t.Fatalf("got %v\nwant %q", err, want)
	}
}

func TestResolveURL_ExplicitWorkspaceRepo(t *testing.T) {
	repo := newRepo(t)
	tgt := mustTarget(t, repo)
	cwd := t.TempDir()
	writeRegistry(t, cwd, wsYAML([3]string{"acme", "shop", repo}, [3]string{"acme", "api", newRepo(t)}))
	got, err := ResolveURL(envFor(cwd, "", nil), ResolveOpts{Workspace: "acme", Repo: "api"}, tgt)
	if err != nil || got != "http://localhost:8484/acme/api/mcp" {
		t.Fatalf("explicit: %q %v", got, err)
	}
	if _, err = ResolveURL(envFor(cwd, "", nil), ResolveOpts{Repo: "nope"}, tgt); err == nil || !strings.Contains(err.Error(), "shop") {
		t.Fatalf("unknown repo should list members: %v", err)
	}
	if _, err = ResolveURL(envFor(cwd, "", nil), ResolveOpts{Workspace: "nope"}, tgt); err == nil {
		t.Fatal("unknown workspace should fail")
	}
}

func TestResolveURL_OldProjectsYAML(t *testing.T) {
	tgt := mustTarget(t, newRepo(t))
	cwd := t.TempDir()
	old := filepath.Join(cwd, "configs", "projects.yaml")
	if err := os.MkdirAll(filepath.Dir(old), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(old, []byte("database_url: x\nprojects:\n  - slug: shop\n    repo_path: /x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := ResolveURL(envFor(cwd, "", nil), ResolveOpts{}, tgt)
	if err == nil || !strings.Contains(err.Error(), "old projects.yaml format") {
		t.Fatalf("want conversion error, got %v", err)
	}
}

func TestResolveTarget(t *testing.T) {
	repo := newRepo(t)
	sub := filepath.Join(repo, "a", "b")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	tgt, err := ResolveTarget(envFor(sub, "", nil), ResolveOpts{})
	if err != nil || tgt.Root != repo {
		t.Fatalf("subdir: %v %v", tgt, err)
	}

	_, err = ResolveTarget(envFor(t.TempDir(), "", nil), ResolveOpts{})
	if err == nil || !strings.Contains(err.Error(), "pass --repo") {
		t.Fatalf("outside repo: %v", err)
	}

	// --repo happy path, with and without --workspace
	cwd := t.TempDir()
	writeRegistry(t, cwd, wsYAML([3]string{"acme", "shop", repo}))
	for _, o := range []ResolveOpts{{Repo: "shop"}, {Workspace: "acme", Repo: "shop"}} {
		tgt, err = ResolveTarget(envFor(cwd, "", nil), o)
		if err != nil || tgt.Root != repo {
			t.Fatalf("%+v: %v %v", o, tgt, err)
		}
	}

	// unknown member; no registry
	if _, err = ResolveTarget(envFor(cwd, "", nil), ResolveOpts{Repo: "nope"}); err == nil {
		t.Fatal("expected error for unknown member")
	}
	if _, err = ResolveTarget(envFor(t.TempDir(), "", nil), ResolveOpts{Repo: "shop"}); err == nil {
		t.Fatal("expected error without registry")
	}
}

func TestResolveAssets(t *testing.T) {
	flagDir, bakedDir := t.TempDir(), t.TempDir()
	for _, d := range []string{flagDir, filepath.Join(bakedDir, "agent")} {
		if err := os.MkdirAll(filepath.Join(d, "skills"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	got, err := ResolveAssets(envFor("", bakedDir, nil), ResolveOpts{Assets: flagDir})
	if err != nil || got != flagDir {
		t.Fatalf("flag: %q %v", got, err)
	}
	got, err = ResolveAssets(envFor("", bakedDir, nil), ResolveOpts{})
	if err != nil || got != filepath.Join(bakedDir, "agent") {
		t.Fatalf("baked: %q %v", got, err)
	}
	_, err = ResolveAssets(envFor("", bakedDir, nil), ResolveOpts{Assets: t.TempDir()})
	if err == nil || !strings.Contains(err.Error(), "--assets") {
		t.Fatalf("no skills: %v", err)
	}
	_, err = ResolveAssets(envFor("", "", nil), ResolveOpts{})
	if err == nil || !strings.Contains(err.Error(), "--assets") {
		t.Fatalf("none: %v", err)
	}
}

func TestResolveURL_RejectsBadFlagsAndEnv(t *testing.T) {
	repo := newRepo(t)
	tgt := mustTarget(t, repo)
	noReg := envFor(t.TempDir(), "", nil)
	for _, u := range []string{
		`http://x/"y`, `http://x/\y`, "http://x/\ny", "http://x/\x7fy", "ftp://x/mcp", "x/mcp",
		"http:///mcp", "http://%zz/mcp", "localhost:8484/mcp",
		"http://:8484/mcp", "http://[]:8484/mcp", "http://x:0/mcp", "http://x:65536/mcp",
	} {
		if _, err := ResolveURL(noReg, ResolveOpts{URL: u}, tgt); !errors.Is(err, ErrInvalidFlag) {
			t.Errorf("--url %q: got %v, want ErrInvalidFlag", u, err)
		}
	}
	for _, p := range []int{-1, 65536} {
		if _, err := ResolveURL(noReg, ResolveOpts{Port: p}, tgt); !errors.Is(err, ErrInvalidFlag) {
			t.Errorf("--port %d: got %v, want ErrInvalidFlag", p, err)
		}
		// --url does not exempt --port from the range check.
		if _, err := ResolveURL(noReg, ResolveOpts{URL: "http://localhost:8484/mcp", Port: p}, tgt); !errors.Is(err, ErrInvalidFlag) {
			t.Errorf("--url with --port %d: got %v, want ErrInvalidFlag", p, err)
		}
	}
	for _, u := range []string{"http://localhost:8484/mcp", "https://lens.example.com:9000/shop/mcp", "http://[::1]:8484/mcp", "http://localhost/mcp"} {
		if got, err := ResolveURL(noReg, ResolveOpts{URL: u}, tgt); err != nil || got != u {
			t.Errorf("--url %q: %q %v", u, got, err)
		}
	}

	// An invalid PROJECTLENS_MCP_PORT is reported, and is not a flag error.
	for _, v := range []string{"abc", "0", "-5", "70000"} {
		_, err := ResolveURL(envFor(t.TempDir(), "", map[string]string{"PROJECTLENS_MCP_PORT": v}), ResolveOpts{}, tgt)
		if err == nil || err.Error() != `invalid PROJECTLENS_MCP_PORT "`+v+`"` {
			t.Errorf("PROJECTLENS_MCP_PORT=%s: %v", v, err)
		}
	}
}

func TestMatchMember_SeveralMatchesIsAnError(t *testing.T) {
	repo := newRepo(t)
	reg := &workspace.Registry{Path: "/r/workspaces.yaml", Workspaces: []workspace.Workspace{
		{Slug: "a", Repos: []workspace.RepoDecl{{Slug: "shop", Path: repo}}},
		{Slug: "b", Repos: []workspace.RepoDecl{{Slug: "store", Path: repo}}},
	}}
	_, _, err := matchMember(reg, "", repo)
	if err == nil || !strings.Contains(err.Error(), "several members") || !strings.Contains(err.Error(), "a/shop, b/store") {
		t.Fatalf("got %v", err)
	}
	ws, r, err := matchMember(reg, "b", repo)
	if err != nil || ws != "b" || r != "store" {
		t.Fatalf("--workspace narrows: %q %q %v", ws, r, err)
	}
}
