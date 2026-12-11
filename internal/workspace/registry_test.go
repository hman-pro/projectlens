package workspace

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const dbLine = "database_url: postgres://u:p@localhost:5433/db\n"

// loadYAML writes body into a fresh dir as configs/workspaces.yaml and loads it.
func loadYAML(t *testing.T, dir, body string) (*Registry, error) {
	t.Helper()
	p := writeFile(t, filepath.Join(dir, "configs", "workspaces.yaml"), body)
	return LoadRegistry(p)
}

func absTestdata(t *testing.T, name string) string {
	t.Helper()
	p, err := filepath.Abs(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadRegistryParsesAndResolvesRelativePaths(t *testing.T) {
	base := resolved(t, t.TempDir())
	repo := mkRepo(t, base)
	writeFile(t, filepath.Join(base, "configs", "index.yaml"), "embeddings:\n  provider: ollama\n  model: qwen3-embedding:0.6b\n  dimensions: 1024\n")
	mkRepo(t, filepath.Join(base, "src", "found"))

	reg, err := loadYAML(t, base, dbLine+`default_workspace: demo
workspaces:
  - slug: demo
    config_path: index.yaml
    repos:
      - slug: checkout
        path: ..
  - slug: big
    root: ../src
    discover:
      max_depth: 2
      exclude: ["x/**"]
`)
	if err != nil {
		t.Fatal(err)
	}
	if reg.DatabaseURL == "" || reg.DefaultWorkspace != "demo" || len(reg.Workspaces) != 2 {
		t.Fatalf("reg = %+v", reg)
	}
	if reg.Path != filepath.Join(base, "configs", "workspaces.yaml") {
		t.Fatalf("Path = %q", reg.Path)
	}
	demo := reg.Workspaces[0]
	if demo.ConfigPath != filepath.Join(base, "configs", "index.yaml") {
		t.Fatalf("config_path = %q", demo.ConfigPath)
	}
	if demo.Repos[0].Path != repo {
		t.Fatalf("repo path = %q, want %q", demo.Repos[0].Path, repo)
	}
	big := reg.Workspaces[1]
	if big.Root != filepath.Join(base, "src") || big.Discover.MaxDepth != 2 {
		t.Fatalf("big = %+v", big)
	}
	ms, err := big.Members()
	if err != nil || !reflect.DeepEqual(slugs(ms), []string{"found"}) {
		t.Fatalf("members = %v, %v", slugs(ms), err)
	}
}

func TestRelativePathsIgnoreCwd(t *testing.T) {
	base := resolved(t, t.TempDir())
	repo := mkRepo(t, filepath.Join(base, "r"))
	p := writeFile(t, filepath.Join(base, "workspaces.yaml"), dbLine+"workspaces:\n  - slug: w\n    repos:\n      - path: r\n")
	t.Chdir(t.TempDir())
	reg, err := LoadRegistry(p)
	if err != nil {
		t.Fatal(err)
	}
	if reg.Workspaces[0].Repos[0].Path != repo {
		t.Fatalf("path = %q", reg.Workspaces[0].Repos[0].Path)
	}
}

func TestRegistryWorkspaceSelection(t *testing.T) {
	base := resolved(t, t.TempDir())
	r1 := mkRepo(t, filepath.Join(base, "r1"))
	r2 := mkRepo(t, filepath.Join(base, "r2"))
	two := dbLine + fmt.Sprintf("workspaces:\n  - slug: a\n    repos: [{path: %s}]\n  - slug: b\n    repos: [{path: %s}]\n", r1, r2)

	reg, err := loadYAML(t, base, two)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reg.Workspace(""); err == nil || !strings.Contains(err.Error(), "a") || !strings.Contains(err.Error(), "b") {
		t.Fatalf("empty slug with two workspaces should list slugs: %v", err)
	}
	ws, err := reg.Workspace("b")
	if err != nil || ws.Slug != "b" {
		t.Fatalf("b = %v, %v", ws, err)
	}
	if _, err := reg.Workspace("zzz"); err == nil || !strings.Contains(err.Error(), "zzz") {
		t.Fatalf("unknown: %v", err)
	}

	reg, err = loadYAML(t, base, strings.Replace(two, "workspaces:", "default_workspace: b\nworkspaces:", 1))
	if err != nil {
		t.Fatal(err)
	}
	if ws, err := reg.Workspace(""); err != nil || ws.Slug != "b" {
		t.Fatalf("default = %v, %v", ws, err)
	}

	one := dbLine + fmt.Sprintf("workspaces:\n  - slug: only\n    repos: [{path: %s}]\n", r1)
	reg, err = loadYAML(t, base, one)
	if err != nil {
		t.Fatal(err)
	}
	if ws, err := reg.Workspace(""); err != nil || ws.Slug != "only" {
		t.Fatalf("only = %v, %v", ws, err)
	}
}

func TestOldFormatRejected(t *testing.T) {
	_, err := LoadRegistry(absTestdata(t, "old_format.yaml"))
	mustContain(t, err, "old projects.yaml format", "docs/operations.md#workspaces", "workspaces:", "slug: projectlens",
		"database_url: <copy from your projects.yaml, or omit and set PROJECTLENS_DATABASE_URL; keep passwords out of this file>")
	if strings.Contains(err.Error(), "secretpw") {
		t.Fatalf("old-format error leaks the database password: %v", err)
	}
}

func TestOldFormatDefaultProjectWithoutWorkspaces(t *testing.T) {
	_, err := loadYAML(t, t.TempDir(), dbLine+"default_project: x\n")
	mustContain(t, err, "old projects.yaml format")
}

func TestRegistryValidation(t *testing.T) {
	base := resolved(t, t.TempDir())
	r1 := mkRepo(t, filepath.Join(base, "r1"))
	r2 := mkRepo(t, filepath.Join(base, "r2"))
	plain := filepath.Join(base, "plain")
	if err := os.MkdirAll(plain, 0o755); err != nil {
		t.Fatal(err)
	}
	other := absTestdata(t, "embed_other.yaml")

	tests := []struct {
		name string
		body string
		want []string
	}{
		{"no workspaces", dbLine + "workspaces: []\n", []string{"at least one workspace"}},
		{"neither root nor repos", dbLine + "workspaces:\n  - slug: w\n", []string{"root", "repos", "w"}},
		{"bad workspace slug", dbLine + "workspaces:\n  - slug: Bad\n    repos: [{path: " + r1 + "}]\n", []string{"slug"}},
		{"workspace slug with __", dbLine + "workspaces:\n  - slug: a__b\n    repos: [{path: " + r1 + "}]\n", []string{"__"}},
		{"duplicate workspace slug", dbLine + "workspaces:\n  - slug: w\n    repos: [{path: " + r1 + "}]\n  - slug: w\n    repos: [{path: " + r2 + "}]\n", []string{"duplicate workspace", "w"}},
		{"default names no workspace", dbLine + "default_workspace: ghost\nworkspaces:\n  - slug: w\n    repos: [{path: " + r1 + "}]\n", []string{"default_workspace", "ghost"}},
		{"repo slug mcp", dbLine + "workspaces:\n  - slug: w\n    repos: [{path: " + r1 + ", slug: mcp}]\n", []string{"mcp", "reserved"}},
		{"repo path without .git", dbLine + "workspaces:\n  - slug: w\n    repos: [{path: " + plain + ", slug: x}]\n", []string{".git", plain}},
		{"duplicate repo slug", dbLine + "workspaces:\n  - slug: w\n    repos: [{path: " + r1 + ", slug: s}, {path: " + r2 + ", slug: s}]\n", []string{`duplicate repo slug "s"`, "workspace w", r1, r2}},
		{"path in two workspaces", dbLine + "workspaces:\n  - slug: w1\n    repos: [{path: " + r1 + "}]\n  - slug: w2\n    repos: [{path: " + r1 + "}]\n", []string{r1, "w1", "w2", "one workspace"}},
		{"same schema twice", dbLine + "workspaces:\n  - slug: w\n    repos: [{path: " + r1 + ", slug: a-b}, {path: " + r2 + ", slug: a_b}]\n", []string{"ws_w__a_b", "storage_schema:"}},
		{"schema too long", dbLine + "workspaces:\n  - slug: w\n    repos: [{path: " + r1 + ", slug: " + strings.Repeat("a", 62) + "}]\n", []string{"63", "storage_schema:"}},
		{"explicit schema invalid", dbLine + "workspaces:\n  - slug: w\n    repos: [{path: " + r1 + ", storage_schema: public}]\n", []string{"public"}},
		{"member embedding mismatch", dbLine + "workspaces:\n  - slug: w\n    repos: [{path: " + r1 + ", slug: r, config_path: " + other + "}]\n", []string{"member r", "other-model/768", "workspace w", "qwen3-embedding:0.6b/1024", "FR-005"}},
		{"missing member config", dbLine + "workspaces:\n  - slug: w\n    repos: [{path: " + r1 + ", config_path: " + filepath.Join(base, "nope.yaml") + "}]\n", []string{"nope.yaml"}},
		{"depth out of range", dbLine + "workspaces:\n  - slug: w\n    root: " + base + "\n    discover: {max_depth: 99}\n", []string{"max_depth"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := loadYAML(t, t.TempDir(), tc.body)
			mustContain(t, err, tc.want...)
		})
	}
}

func TestPathInTwoWorkspacesViaDiscovery(t *testing.T) {
	base := resolved(t, t.TempDir())
	r := mkRepo(t, filepath.Join(base, "src", "shared"))
	_, err := loadYAML(t, t.TempDir(), dbLine+"workspaces:\n  - slug: a\n    root: "+base+"/src\n  - slug: b\n    repos: [{path: "+r+"}]\n")
	mustContain(t, err, r, "a", "b")
}

func TestMemberEmbeddingOverrideWithSameModelAllowed(t *testing.T) {
	base := resolved(t, t.TempDir())
	r := mkRepo(t, filepath.Join(base, "r"))
	same := absTestdata(t, "embed_same_with_include.yaml")
	reg, err := loadYAML(t, t.TempDir(), dbLine+"workspaces:\n  - slug: w\n    config_path: "+absTestdata(t, "embed_default.yaml")+"\n    repos: [{path: "+r+", config_path: "+same+"}]\n")
	if err != nil {
		t.Fatal(err)
	}
	ws, _ := reg.Workspace("w")
	ms, _ := ws.Members()
	cfg, err := LoadMemberConfig(ws, ms[0], "postgres://x/y")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.RepoPath != r || cfg.DatabaseURL != "postgres://x/y" || len(cfg.Index.IncludePatterns) != 1 {
		t.Fatalf("cfg = %+v", cfg)
	}
}

func TestLoadMemberConfigFallbacks(t *testing.T) {
	r := "/some/repo"
	// Neither member nor workspace config: defaults.
	cfg, err := LoadMemberConfig(&Workspace{Slug: "w"}, Member{Slug: "m", Path: r}, "postgres://db")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Embeddings.Model == "" || cfg.RepoPath != r || cfg.DatabaseURL != "postgres://db" {
		t.Fatalf("defaults = %+v", cfg)
	}
	// Workspace config.
	ws := &Workspace{Slug: "w", ConfigPath: absTestdata(t, "embed_other.yaml")}
	cfg, err = LoadMemberConfig(ws, Member{Slug: "m", Path: r}, "u")
	if err != nil || cfg.Embeddings.Model != "other-model" {
		t.Fatalf("ws config = %+v, %v", cfg, err)
	}
	// Member config wins.
	cfg, err = LoadMemberConfig(ws, Member{Slug: "m", Path: r, ConfigPath: absTestdata(t, "embed_default.yaml")}, "u")
	if err != nil || cfg.Embeddings.Model != "qwen3-embedding:0.6b" {
		t.Fatalf("member config = %+v, %v", cfg, err)
	}
	// Even if PROJECTLENS_REPO_PATH is set, the member path wins.
	t.Setenv("PROJECTLENS_REPO_PATH", "/env/path")
	cfg, _ = LoadMemberConfig(ws, Member{Slug: "m", Path: r}, "u")
	if cfg.RepoPath != r {
		t.Fatalf("RepoPath = %q", cfg.RepoPath)
	}
}

func TestFindRegistryOrder(t *testing.T) {
	cwd := t.TempDir()
	baked := t.TempDir()
	explicit := writeFile(t, filepath.Join(t.TempDir(), "e.yaml"), "x")
	envFile := writeFile(t, filepath.Join(t.TempDir(), "env.yaml"), "x")
	cwdFile := writeFile(t, filepath.Join(cwd, "configs", "workspaces.yaml"), "x")
	bakedFile := writeFile(t, filepath.Join(baked, "configs", "workspaces.yaml"), "x")
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

	got, err := FindRegistry(explicit, env(map[string]string{"PROJECTLENS_REGISTRY": envFile}), cwd, baked)
	if err != nil || got != explicit {
		t.Fatalf("explicit: %q, %v", got, err)
	}
	got, err = FindRegistry("", env(map[string]string{"PROJECTLENS_REGISTRY": envFile}), cwd, baked)
	if err != nil || got != envFile {
		t.Fatalf("env: %q, %v", got, err)
	}
	got, err = FindRegistry("", env(nil), cwd, baked)
	if err != nil || got != cwdFile {
		t.Fatalf("cwd: %q, %v", got, err)
	}
	if err := os.Remove(cwdFile); err != nil {
		t.Fatal(err)
	}
	got, err = FindRegistry("", env(nil), cwd, baked)
	if err != nil || got != bakedFile {
		t.Fatalf("baked: %q, %v", got, err)
	}
	// Empty baked checkout is skipped, not treated as "./configs".
	_, err = FindRegistry("", env(nil), cwd, "")
	mustContain(t, err, "workspaces.yaml")
}

func TestFindRegistryNilGetenv(t *testing.T) {
	cwd := t.TempDir()
	want := writeFile(t, filepath.Join(cwd, "configs", "workspaces.yaml"), "x")
	t.Setenv("PROJECTLENS_REGISTRY", "")
	got, err := FindRegistry("", nil, cwd, "")
	if err != nil || got != want {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestFindRegistryExplicitMissing(t *testing.T) {
	_, err := FindRegistry(filepath.Join(t.TempDir(), "nope.yaml"), func(string) string { return "" }, "", "")
	mustContain(t, err, "nope.yaml")
}

func TestFindRegistryOldFormatFile(t *testing.T) {
	cwd := t.TempDir()
	writeFile(t, filepath.Join(cwd, "configs", "projects.yaml"), "projects: []\n")
	_, err := FindRegistry("", func(string) string { return "" }, cwd, "")
	mustContain(t, err, "old projects.yaml format", "docs/operations.md#workspaces")

	baked := t.TempDir()
	writeFile(t, filepath.Join(baked, "configs", "projects.yaml"), "projects: []\n")
	_, err = FindRegistry("", func(string) string { return "" }, t.TempDir(), baked)
	mustContain(t, err, "old projects.yaml format")
}

// The shipped example must load: it is the demo workspace (FR-029).
func TestShippedExampleLoads(t *testing.T) {
	reg, err := LoadRegistry(filepath.Join("..", "..", "configs", "workspaces.example.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	ws, err := reg.Workspace("")
	if err != nil || ws.Slug != "projectlens" {
		t.Fatalf("default workspace = %v, %v", ws, err)
	}
	ms, err := ws.Members()
	if err != nil || len(ms) != 1 || ms[0].Slug != "projectlens" || ms[0].StorageSchema != "ws_projectlens__projectlens" {
		t.Fatalf("members = %+v, %v", ms, err)
	}
}

func TestRegistryDatabaseURLOptional(t *testing.T) {
	r := mkRepo(t, filepath.Join(resolved(t, t.TempDir()), "r"))
	reg, err := loadYAML(t, t.TempDir(), "workspaces:\n  - slug: w\n    repos: [{path: "+r+"}]\n")
	if err != nil {
		t.Fatalf("a registry without database_url must load: %v", err)
	}
	if reg.DatabaseURL != "" {
		t.Fatalf("DatabaseURL = %q", reg.DatabaseURL)
	}
}

func envOf(v string) func(string) string {
	return func(k string) string {
		if k == "PROJECTLENS_DATABASE_URL" {
			return v
		}
		return ""
	}
}

func TestResolveDatabaseURL(t *testing.T) {
	cases := []struct{ flag, env, reg, want string }{
		{"flag", "env", "reg", "flag"},
		{"", "env", "reg", "env"},
		{"", "", "reg", "reg"},
	}
	for _, c := range cases {
		got, err := ResolveDatabaseURL(c.flag, envOf(c.env), c.reg)
		if err != nil || got != c.want {
			t.Errorf("ResolveDatabaseURL(%q, %q, %q) = %q, %v; want %q", c.flag, c.env, c.reg, got, err, c.want)
		}
	}
	_, err := ResolveDatabaseURL("", envOf(""), "")
	if !errors.Is(err, ErrNoDatabaseURL) {
		t.Fatalf("want ErrNoDatabaseURL, got %v", err)
	}
	mustContain(t, err, "--db", "PROJECTLENS_DATABASE_URL", "database_url")
}

func TestApplyDatabaseURLAndConnectionURL(t *testing.T) {
	reg := &Registry{DatabaseURL: "reg", Path: "/x/workspaces.yaml"}
	reg.ApplyDatabaseURL("flag", envOf("env"))
	if u, err := reg.ConnectionURL(); err != nil || u != "flag" {
		t.Fatalf("after --db: %q, %v", u, err)
	}

	reg = &Registry{Path: "/x/workspaces.yaml"}
	reg.ApplyDatabaseURL("", envOf(""))
	t.Setenv("PROJECTLENS_DATABASE_URL", "")
	_, err := reg.ConnectionURL()
	if !errors.Is(err, ErrNoDatabaseURL) {
		t.Fatalf("want ErrNoDatabaseURL, got %v", err)
	}
	mustContain(t, err, "/x/workspaces.yaml")

	t.Setenv("PROJECTLENS_DATABASE_URL", "env-late")
	if u, err := reg.ConnectionURL(); err != nil || u != "env-late" {
		t.Fatalf("unapplied registry should fall back to the env: %q, %v", u, err)
	}
}

func TestMemberConfigMustNotCarryDataDeclaration(t *testing.T) {
	base := resolved(t, t.TempDir())
	r := mkRepo(t, filepath.Join(base, "r"))
	_, err := loadYAML(t, t.TempDir(), dbLine+"workspaces:\n  - slug: w\n    config_path: "+absTestdata(t, "data_workspace.yaml")+
		"\n    repos: [{path: "+r+", slug: m, config_path: "+absTestdata(t, "data_member.yaml")+"}]\n")
	mustContain(t, err, "member m of workspace w: datastore.data belongs in the workspace config_path")
}

func TestLoadMemberConfigTakesDataFromWorkspace(t *testing.T) {
	r := "/some/repo"
	ws := &Workspace{Slug: "w", ConfigPath: absTestdata(t, "data_workspace.yaml")}
	// Member with its own config_path (no data): data still comes from the workspace.
	cfg, err := LoadMemberConfig(ws, Member{Slug: "m", Path: r, ConfigPath: absTestdata(t, "embed_other.yaml")}, "u")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Datastore.Data == nil || cfg.Datastore.Data.Catalogs[0].Class != "shop_lib.catalog.Containers" {
		t.Fatalf("Data = %+v", cfg.Datastore.Data)
	}
	// Member config without a workspace config: nil.
	cfg, err = LoadMemberConfig(&Workspace{Slug: "w"}, Member{Slug: "m", Path: r, ConfigPath: absTestdata(t, "data_member.yaml")}, "u")
	if err != nil || cfg.Datastore.Data != nil {
		t.Fatalf("Data = %+v, err = %v", cfg.Datastore.Data, err)
	}
	// Member without own config: workspace config as before.
	cfg, err = LoadMemberConfig(ws, Member{Slug: "m", Path: r}, "u")
	if err != nil || cfg.Datastore.Data == nil {
		t.Fatalf("Data = %+v, err = %v", cfg.Datastore.Data, err)
	}
}

func TestHostMapMembersMustBeWorkspaceMembers(t *testing.T) {
	base := resolved(t, t.TempDir())
	r := mkRepo(t, filepath.Join(base, "r"))
	// A map naming a workspace member loads.
	if _, err := loadYAML(t, t.TempDir(), dbLine+"workspaces:\n  - slug: w\n    config_path: "+absTestdata(t, "hostmap_workspace.yaml")+
		"\n    repos: [{path: "+r+", slug: m}]\n"); err != nil {
		t.Fatalf("valid host map: %v", err)
	}
	_, err := loadYAML(t, t.TempDir(), dbLine+"workspaces:\n  - slug: w\n    config_path: "+absTestdata(t, "hostmap_unknown_member.yaml")+
		"\n    repos: [{path: "+r+", slug: m}]\n")
	mustContain(t, err, `http_links.members[0].member "x" is not a member of workspace w`)
}

func TestMemberConfigMustNotCarryHostMap(t *testing.T) {
	base := resolved(t, t.TempDir())
	r := mkRepo(t, filepath.Join(base, "r"))
	_, err := loadYAML(t, t.TempDir(), dbLine+"workspaces:\n  - slug: w\n    config_path: "+absTestdata(t, "hostmap_workspace.yaml")+
		"\n    repos: [{path: "+r+", slug: m, config_path: "+absTestdata(t, "hostmap_member.yaml")+"}]\n")
	mustContain(t, err, "member m of workspace w: http_links.members belongs in the workspace config_path")
}
