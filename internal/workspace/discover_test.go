package workspace

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func newWS(root string) *Workspace {
	return &Workspace{Slug: "w", Root: root}
}

func TestDiscoverFindsNestedAndStopsAtRepo(t *testing.T) {
	root := resolved(t, t.TempDir())
	mkRepo(t, filepath.Join(root, "a"))
	mkWorktreeRepo(t, filepath.Join(root, "group", "b"))
	// Nested repo below a member is not a member (FR-002).
	mkRepo(t, filepath.Join(root, "a", "vendored", "inner"))
	mkRepo(t, filepath.Join(root, "a", "sub"))

	ms, err := newWS(root).Members()
	if err != nil {
		t.Fatal(err)
	}
	if got := slugs(ms); !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Fatalf("slugs = %v", got)
	}
	if ms[0].Path != filepath.Join(root, "a") || ms[0].Source != SourceDiscovered {
		t.Fatalf("member a = %+v", ms[0])
	}
	if ms[0].StorageSchema != "ws_w__a" {
		t.Fatalf("schema = %q", ms[0].StorageSchema)
	}
}

func TestDiscoverMaxDepth(t *testing.T) {
	root := resolved(t, t.TempDir())
	mkRepo(t, filepath.Join(root, "d1"))
	mkRepo(t, filepath.Join(root, "x", "d2"))
	mkRepo(t, filepath.Join(root, "x", "y", "d3"))
	mkRepo(t, filepath.Join(root, "x", "y", "z", "d4"))

	ws := newWS(root)
	ms, err := ws.Members() // default depth 3
	if err != nil {
		t.Fatal(err)
	}
	if got := slugs(ms); !reflect.DeepEqual(got, []string{"d1", "d2", "d3"}) {
		t.Fatalf("default depth: %v", got)
	}
	ws.Discover.MaxDepth = 1
	ms, _ = ws.Members()
	if got := slugs(ms); !reflect.DeepEqual(got, []string{"d1"}) {
		t.Fatalf("depth 1: %v", got)
	}
	ws.Discover.MaxDepth = 10
	ms, _ = ws.Members()
	if len(ms) != 4 {
		t.Fatalf("depth 10: %v", slugs(ms))
	}
}

func TestDiscoverMaxDepthRange(t *testing.T) {
	for _, d := range []int{-1, 11} {
		ws := newWS(t.TempDir())
		ws.Discover.MaxDepth = d
		_, err := ws.Members()
		mustContain(t, err, "max_depth")
	}
}

func TestDiscoverIncludeExclude(t *testing.T) {
	root := resolved(t, t.TempDir())
	mkRepo(t, filepath.Join(root, "svc", "one"))
	mkRepo(t, filepath.Join(root, "svc", "two"))
	mkRepo(t, filepath.Join(root, "archive", "old"))
	mkRepo(t, filepath.Join(root, "tools"))

	ws := newWS(root)
	ws.Discover.Exclude = []string{"archive/**"}
	ms, _ := ws.Members()
	if got := slugs(ms); !reflect.DeepEqual(got, []string{"one", "tools", "two"}) {
		t.Fatalf("exclude: %v", got)
	}
	ws.Discover.Exclude = nil
	ws.Discover.Include = []string{"svc/**"}
	ms, _ = ws.Members()
	if got := slugs(ms); !reflect.DeepEqual(got, []string{"one", "two"}) {
		t.Fatalf("include: %v", got)
	}
}

func TestDiscoverSkipsHiddenNodeModulesVendor(t *testing.T) {
	root := resolved(t, t.TempDir())
	mkRepo(t, filepath.Join(root, ".hidden", "r1"))
	mkRepo(t, filepath.Join(root, "node_modules", "r2"))
	mkRepo(t, filepath.Join(root, "vendor", "r3"))
	mkRepo(t, filepath.Join(root, "ok", "r4"))
	ms, err := newWS(root).Members()
	if err != nil {
		t.Fatal(err)
	}
	if got := slugs(ms); !reflect.DeepEqual(got, []string{"r4"}) {
		t.Fatalf("got %v", got)
	}
}

func TestDiscoverDoesNotFollowSymlinks(t *testing.T) {
	root := resolved(t, t.TempDir())
	outside := mkRepo(t, filepath.Join(resolved(t, t.TempDir()), "elsewhere"))
	mkRepo(t, filepath.Join(root, "real"))
	if err := os.Symlink(outside, filepath.Join(root, "linked")); err != nil {
		t.Skip("symlinks unavailable")
	}
	// A symlink cycle must not hang the walk.
	if err := os.Symlink(root, filepath.Join(root, "loop")); err != nil {
		t.Fatal(err)
	}
	ms, err := newWS(root).Members()
	if err != nil {
		t.Fatal(err)
	}
	if got := slugs(ms); !reflect.DeepEqual(got, []string{"real"}) {
		t.Fatalf("got %v", got)
	}
}

func TestDiscoverSanitizesSlug(t *testing.T) {
	root := resolved(t, t.TempDir())
	mkRepo(t, filepath.Join(root, "My Repo"))
	ms, err := newWS(root).Members()
	if err != nil {
		t.Fatal(err)
	}
	if ms[0].Slug != "my-repo" {
		t.Fatalf("slug = %q", ms[0].Slug)
	}
}

func TestDiscoverUnsanitizableNameNeedsSlug(t *testing.T) {
	root := resolved(t, t.TempDir())
	mkRepo(t, filepath.Join(root, "---"))
	_, err := newWS(root).Members()
	mustContain(t, err, "slug:")
}

func TestExplicitEntriesAddedAndOverride(t *testing.T) {
	root := resolved(t, t.TempDir())
	found := mkRepo(t, filepath.Join(root, "billing-svc"))
	mkRepo(t, filepath.Join(root, "other"))
	extra := mkRepo(t, filepath.Join(resolved(t, t.TempDir()), "legacy"))
	cfg := writeFile(t, filepath.Join(t.TempDir(), "b.yaml"), "x: 1\n")

	ws := newWS(root)
	ws.Repos = []RepoDecl{
		{Path: found, Slug: "billing", ConfigPath: cfg},
		{Path: extra},
	}
	ms, err := ws.Members()
	if err != nil {
		t.Fatal(err)
	}
	if got := slugs(ms); !reflect.DeepEqual(got, []string{"billing", "legacy", "other"}) {
		t.Fatalf("got %v", got)
	}
	b := ms[0]
	if b.Source != SourceExplicit || b.ConfigPath != cfg || b.Path != found || b.StorageSchema != "ws_w__billing" {
		t.Fatalf("override not applied: %+v", b)
	}
}

func TestExplicitStorageSchemaOverrideWins(t *testing.T) {
	root := resolved(t, t.TempDir())
	r := mkRepo(t, filepath.Join(root, "a"))
	ws := newWS("")
	ws.Repos = []RepoDecl{{Path: r, StorageSchema: "my_custom"}}
	ms, err := ws.Members()
	if err != nil {
		t.Fatal(err)
	}
	if ms[0].StorageSchema != "my_custom" {
		t.Fatalf("schema = %q", ms[0].StorageSchema)
	}
}

func TestExplicitPathMustHoldGit(t *testing.T) {
	plain := t.TempDir()
	ws := newWS("")
	ws.Repos = []RepoDecl{{Path: plain, Slug: "x"}}
	_, err := ws.Members()
	mustContain(t, err, ".git", plain)
}

func TestDuplicateSlugInWorkspace(t *testing.T) {
	root := resolved(t, t.TempDir())
	a := mkRepo(t, filepath.Join(root, "g1", "api"))
	b := mkRepo(t, filepath.Join(root, "g2", "api"))
	_, err := newWS(root).Members()
	mustContain(t, err, `duplicate repo slug "api"`, "workspace w", a, b, "slug:")
}

func TestExplicitSlugValidation(t *testing.T) {
	r := mkRepo(t, filepath.Join(resolved(t, t.TempDir()), "r"))
	for slug, want := range map[string]string{"mcp": "reserved", "a__b": "__", "Bad": "slug"} {
		ws := newWS("")
		ws.Repos = []RepoDecl{{Path: r, Slug: slug}}
		_, err := ws.Members()
		mustContain(t, err, want)
	}
}

func TestMembersNeedsRootOrRepos(t *testing.T) {
	_, err := (&Workspace{Slug: "w"}).Members()
	mustContain(t, err, "root", "repos")
}

func TestRootMustBeDirectory(t *testing.T) {
	_, err := newWS(filepath.Join(t.TempDir(), "nope")).Members()
	mustContain(t, err, "root")
}

func TestExplicitDuplicatePathInWorkspace(t *testing.T) {
	r := mkRepo(t, filepath.Join(resolved(t, t.TempDir()), "r"))
	ws := newWS("")
	ws.Repos = []RepoDecl{{Path: r, Slug: "one"}, {Path: r, Slug: "two"}}
	_, err := ws.Members()
	mustContain(t, err, "listed more than once", r, "workspace w")
}

func TestAbsentExplicitRepoIsNotAnError(t *testing.T) {
	base := t.TempDir()
	live := mkRepo(t, filepath.Join(base, "live"))
	gone := filepath.Join(base, "Gone-Repo")
	ws := &Workspace{Slug: "w", Repos: []RepoDecl{{Path: live}, {Path: gone}, {Slug: "named", Path: filepath.Join(base, "x")}}}
	ms, err := ws.Members()
	if err != nil {
		t.Fatalf("Members: %v", err)
	}
	if len(ms) != 1 || ms[0].Slug != "live" {
		t.Fatalf("members = %+v", ms)
	}
	if got := strings.Join(ws.AbsentDeclared(), ","); got != "gone-repo,named" {
		t.Fatalf("AbsentDeclared = %s", got)
	}
	// An existing path without .git stays an error.
	nogit := filepath.Join(base, "nogit")
	if err := os.MkdirAll(nogit, 0o755); err != nil {
		t.Fatal(err)
	}
	_, err = (&Workspace{Slug: "w", Repos: []RepoDecl{{Path: nogit}}}).Members()
	mustContain(t, err, "not a git repository")
}

func TestAbsentDeclaredSlugCollisionsAreErrors(t *testing.T) {
	base := t.TempDir()
	live := mkRepo(t, filepath.Join(base, "dup"))
	// Absent entry colliding with a present member.
	ws := &Workspace{Slug: "w", Repos: []RepoDecl{{Path: live}, {Slug: "dup", Path: filepath.Join(base, "gone")}}}
	_, err := ws.Members()
	mustContain(t, err, "duplicate repo slug", "dup")
	// Two absent entries with the same slug.
	ws = &Workspace{Slug: "w", Repos: []RepoDecl{{Path: live}, {Slug: "a", Path: filepath.Join(base, "g1")}, {Slug: "a", Path: filepath.Join(base, "g2")}}}
	_, err = ws.Members()
	mustContain(t, err, "duplicate repo slug", "a")
}
