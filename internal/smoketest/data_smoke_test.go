//go:build smoke

package smoketest

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/client"
	"gopkg.in/yaml.v3"

	"github.com/hman-pro/projectlens/internal/dataexpect"
	"github.com/hman-pro/projectlens/internal/mcpserver"
	"github.com/hman-pro/projectlens/internal/workspace"
)

// dataMembers are the members of testdata/data-workspace (specs 003 and 004).
var dataMembers = []string{"billing-svc", "orders-svc", "records-lib", "shop-lib"}

// dataKey is one container answer: a database ("" when unknown) and a name.
type dataKey = dataexpect.Container

// readTree returns every file under dir keyed by its slash-separated
// relative path.
func readTree(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		body, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		files[filepath.ToSlash(rel)] = string(body)
		return nil
	})
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}
	return files
}

// dataExpectations returns the fixture's spec 003 rows per container and
// the "repo file:line" of every `expect: none` comment (dataexpect has the
// grammar). Spec 004 entries (`repo=`, `unresolved`) are skipped here.
func dataExpectations(t *testing.T, fixture string) (map[dataKey][]string, []string) {
	t.Helper()
	comments, err := dataexpect.Members(fixture, dataMembers)
	if err != nil {
		t.Fatal(err)
	}
	accesses, err := dataexpect.Accesses(comments)
	if err != nil {
		t.Fatal(err)
	}
	var none []string
	for _, c := range comments {
		if c.None {
			none = append(none, fmt.Sprintf("%s %s:%d", c.Repo, c.File, c.Line))
		}
	}
	return dataexpect.Rows(accesses), none
}

// crossRepoWants is what the fixture's spec 004 entries promise: each linked
// consumer line (`repo=`) and the number of `unresolved` entries, which is
// list_data_containers' unresolved_call_count.
type crossRepoWants struct {
	links      []crossRepoLink
	unresolved int
}

type crossRepoLink struct {
	repo, file string
	line       int
	link       dataexpect.Link
}

func crossRepoExpectations(t *testing.T, fixture string) crossRepoWants {
	t.Helper()
	comments, err := dataexpect.Members(fixture, dataMembers)
	if err != nil {
		t.Fatal(err)
	}
	var w crossRepoWants
	for _, c := range comments {
		for _, f := range c.Entries {
			if !dataexpect.IsLink(f) {
				continue
			}
			if f[0] == "unresolved" {
				if _, err := dataexpect.ParseUnresolved(f); err != nil {
					t.Fatalf("%s/%s:%d: %v", c.Repo, c.File, c.Line, err)
				}
				w.unresolved++
				continue
			}
			l, err := dataexpect.ParseLink(f)
			if err != nil {
				t.Fatalf("%s/%s:%d: %v", c.Repo, c.File, c.Line, err)
			}
			w.links = append(w.links, crossRepoLink{c.Repo, c.File, c.Line, l})
		}
	}
	return w
}

// answerRows renders every line and reference line of a get_data_context
// answer, optionally only those of one repo. Lines consumers get through a
// helper in another project (spec 004, via_repo set) are left out: they
// have their own scenario.
func answerRows(p mcpserver.DataContextPayload, repo string) []string {
	rows := []string{}
	for _, r := range p.Repos {
		if repo != "" && r.Repo != repo {
			continue
		}
		for _, l := range append(append([]mcpserver.DataLine{}, r.Lines...), r.ReferenceLines...) {
			if l.ViaRepo == "" {
				rows = append(rows, dataexpect.Row(r.Repo, l.FilePath, l.Line, l.Direction, l.ConfidenceClass, l.CandidateDatabases))
			}
		}
	}
	sort.Strings(rows)
	return rows
}

// dataContext asks get_data_context for key; an unknown database is asked
// by name alone.
func dataContext(t *testing.T, c *client.Client, key dataKey) mcpserver.DataContextPayload {
	t.Helper()
	args := map[string]any{"name": key.Name}
	if key.Database != "" {
		args["database"] = key.Database
	}
	p := callTool[mcpserver.DataContextPayload](t, c, "get_data_context", args)
	if p.NotFound || p.Ambiguous || p.Database != key.Database || p.Truncated {
		t.Fatalf("get_data_context %+v = not_found %v ambiguous %v database %q truncated %v, want an answer for database %q",
			key, p.NotFound, p.Ambiguous, p.Database, p.Truncated, key.Database)
	}
	return p
}

// writeDataConfig writes the smoke index.yaml (fake Ollama, no
// summarization) carrying the fixture's resolution and datastore.data, as
// the workspace's config_path.
func writeDataConfig(t *testing.T, ollamaURL, fixtureConfig string) string {
	t.Helper()
	read := func(p string) map[string]any {
		raw, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("read %s: %v", p, err)
		}
		var m map[string]any
		if err := yaml.Unmarshal(raw, &m); err != nil {
			t.Fatalf("parse %s: %v", p, err)
		}
		return m
	}
	base := writeConfig(t, ollamaURL)
	cfg, fix := read(base), read(fixtureConfig)
	cfg["resolution"] = fix["resolution"]
	ds, ok := cfg["datastore"].(map[string]any)
	if !ok {
		t.Fatalf("smoke config has no datastore section")
	}
	ds["data"] = fix["datastore"].(map[string]any)["data"]
	out, err := yaml.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	if err := os.WriteFile(base, out, 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return base
}

// TestSmoke_DataContainers indexes the spec 003 fixture workspace through
// the CLI and asks lens-mcp about its data containers (SC-001, SC-002,
// SC-004, SC-007).
func TestSmoke_DataContainers(t *testing.T) {
	ollama := NewFakeOllama(1024)
	defer ollama.Close()
	db := freshDatabase(t)

	fixture := filepath.Join(repoRoot(t), "testdata", "data-workspace")
	root := t.TempDir()
	for _, slug := range dataMembers {
		makeRepo(t, filepath.Join(root, slug), readTree(t, filepath.Join(fixture, slug)))
	}
	cfg := writeDataConfig(t, ollama.URL, filepath.Join(fixture, "index.yaml"))
	reg := writeRegistry(t, t.TempDir(), map[string]any{
		"workspaces": []any{map[string]any{"slug": "data", "root": root, "config_path": cfg}},
	})
	env := smokeEnv(ollama.URL, db, reg)
	lens := func(args ...string) []string { return append(args, "--registry", reg, "--db", db) }
	schema := func(slug string) string { return workspace.MemberSchemaName("data", slug) }

	runLens(t, env, lens("migrate")...)
	out := runLens(t, env, lens("index-all")...)
	lines := indexLines(out)
	for _, slug := range dataMembers {
		if lines[slug] != "succeeded" {
			t.Fatalf("index-all %s: %q, want succeeded\n%s", slug, lines[slug], out)
		}
	}

	base := startMCP(t, reg, env)
	ws := mcpClient(t, base+"/data/mcp")
	want, none := dataExpectations(t, fixture)

	// SC-001, SC-002, SC-007: each container's answer holds exactly the
	// seeded accesses, once each, with their direction and trust.
	got := map[dataKey][]string{}
	for key, rows := range want {
		p := dataContext(t, ws, key)
		got[key] = answerRows(p, "")
		if !reflect.DeepEqual(got[key], rows) {
			t.Errorf("get_data_context %+v:\n  got:  %s\n  want: %s", key,
				strings.Join(got[key], "\n        "), strings.Join(rows, "\n        "))
		}
		wantKind := "cosmos"
		if key.Name == "orders" {
			wantKind = "docstore" // SC-007: an SDK method only the declaration names
		}
		if p.Kind != wantKind {
			t.Errorf("get_data_context %+v kind = %q, want %q", key, p.Kind, wantKind)
		}
	}
	users := dataKey{Database: "main", Name: "users"}
	if len(want[users]) == 0 || len(want[dataKey{Name: "orders"}]) == 0 {
		t.Fatalf("fixture expectations lack users/main or the docstore orders: %v", want)
	}

	// SC-002: `expect: none` lines (excluded class and module, the catalog's
	// own definitions, the none-method, test files, vendored copies, a
	// container parameter) appear in no answer.
	for _, n := range none {
		for key, rows := range got {
			for _, r := range rows {
				if strings.HasPrefix(r, n+" ") {
					t.Errorf("%s (expect: none) answers %+v: %s", n, key, r)
				}
			}
		}
	}

	// SC-002: groups lives in two databases and is never merged.
	gp := callTool[mcpserver.DataContextPayload](t, ws, "get_data_context", map[string]any{"name": "groups"})
	wantCands := []mcpserver.DataCandidate{{Kind: "cosmos", Database: "archive"}, {Kind: "cosmos", Database: "main"}}
	if !gp.Ambiguous || !reflect.DeepEqual(gp.Candidates, wantCands) || gp.Repos != nil {
		t.Errorf("get_data_context groups = ambiguous %v candidates %+v repos %+v, want ambiguous over %+v with no lines",
			gp.Ambiguous, gp.Candidates, gp.Repos, wantCands)
	}

	// list_data_containers names exactly the expected containers, with the
	// counts get_data_context gives.
	lp := callTool[mcpserver.DataListPayload](t, ws, "list_data_containers", nil)
	listed := map[dataKey]mcpserver.DataContainer{}
	for _, d := range lp.Databases {
		for _, c := range d.Containers {
			listed[dataKey{Database: d.Database, Name: c.Name}] = c
		}
	}
	var listedKeys, wantKeys []string
	for k := range listed {
		listedKeys = append(listedKeys, fmt.Sprintf("%s/%s", k.Database, k.Name))
	}
	for k := range want {
		wantKeys = append(wantKeys, fmt.Sprintf("%s/%s", k.Database, k.Name))
	}
	sort.Strings(listedKeys)
	sort.Strings(wantKeys)
	if !reflect.DeepEqual(listedKeys, wantKeys) || lp.UnresolvedCount != 0 {
		t.Errorf("list_data_containers = %v (unresolved %d), want %v and none unresolved", listedKeys, lp.UnresolvedCount, wantKeys)
	}
	for key := range want {
		p := dataContext(t, ws, key)
		// Full counts: consumers linked through a library (spec 004) count
		// on both sides (FR-014).
		var readers, writers, refs int
		var repos []string
		for _, r := range p.Repos {
			readers, writers, refs = readers+r.Readers, writers+r.Writers, refs+r.References
			repos = append(repos, r.Repo)
		}
		c := listed[key]
		if c.Readers != readers || c.Writers != writers || c.References != refs || !reflect.DeepEqual(c.Repos, repos) {
			t.Errorf("list_data_containers %+v = %+v, get_data_context counts readers %d writers %d references %d repos %v",
				key, c, readers, writers, refs, repos)
		}
	}

	// Spec 004: consumers that reach a container only through a helper in
	// another repository are linked, with via_repo and hops as the fixture
	// says, and the overview counts the calls it could not attribute.
	cross := crossRepoExpectations(t, fixture)
	if lp.UnresolvedCallCount != cross.unresolved || cross.unresolved == 0 {
		t.Errorf("list_data_containers unresolved_call_count = %d, want %d (the fixture's `unresolved` entries)", lp.UnresolvedCallCount, cross.unresolved)
	}
	linkedByLang := map[string]int{}
	for _, w := range cross.links {
		p := dataContext(t, ws, dataKey(w.link.Container))
		found := false
		for _, r := range p.Repos {
			for _, l := range r.Lines {
				if r.Repo == w.repo && l.FilePath == w.file && l.Line == w.line && l.ViaRepo == w.link.ViaRepo &&
					l.Hops == w.link.Hops && l.Direction == w.link.Direction && l.ConfidenceClass == "inferred" {
					found = true
				}
			}
		}
		if !found {
			t.Errorf("get_data_context %+v lacks the linked line %s %s:%d (%s, via_repo %s, hops %d)",
				w.link.Container, w.repo, w.file, w.line, w.link.Direction, w.link.ViaRepo, w.link.Hops)
			continue
		}
		linkedByLang[filepath.Ext(w.file)]++
	}
	if linkedByLang[".py"] == 0 || linkedByLang[".cs"] == 0 {
		t.Errorf("linked cross-repository lines by extension = %v, want at least one .py and one .cs", linkedByLang)
	}

	// index_status reports each member's data and no unmatched declaration.
	st := callTool[mcpserver.IndexStatusPayload](t, ws, "index_status", nil)
	for _, m := range st.Members {
		if m.Data == nil || m.Data.Accesses == 0 || m.Data.Unresolved != 0 {
			t.Errorf("index_status %s data = %+v, want accesses and nothing unresolved", m.Repo, m.Data)
		}
	}
	if len(st.Members) != len(dataMembers) || len(st.DataDeclarationsUnmatched) != 0 {
		t.Errorf("index_status members %d, unmatched %v; want %d members and every declaration matched",
			len(st.Members), st.DataDeclarationsUnmatched, len(dataMembers))
	}

	// SC-004: rename users in shop-lib's catalog and re-index shop-lib only;
	// orders-svc's accesses follow the new value without being re-indexed.
	catalog := filepath.Join(root, "shop-lib", "src", "shop_lib", "catalog.py")
	src, err := os.ReadFile(catalog)
	if err != nil {
		t.Fatal(err)
	}
	renamed := strings.Replace(string(src), `users = "users"`, `users = "people"`, 1)
	if renamed == string(src) {
		t.Fatalf("catalog.py has no users = \"users\" line")
	}
	if err := os.WriteFile(catalog, []byte(renamed), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, filepath.Join(root, "shop-lib"), fixtureGitEnv(), "commit", "-q", "-am", "rename users")
	untouched := map[string]map[string]string{}
	for _, slug := range []string{"orders-svc", "billing-svc"} {
		untouched[slug] = memberFingerprint(t, db, schema(slug))
	}
	runLens(t, env, lens("index-all", "--repo", "shop-lib")...)
	for slug, before := range untouched {
		if after := memberFingerprint(t, db, schema(slug)); !reflect.DeepEqual(after, before) {
			t.Errorf("re-indexing shop-lib changed %s:\nbefore %v\nafter  %v", slug, before, after)
		}
	}
	people := dataContext(t, ws, dataKey{Database: "main", Name: "people"})
	wantOrders := []string{}
	for _, r := range want[users] {
		if strings.HasPrefix(r, "orders-svc ") {
			wantOrders = append(wantOrders, r)
		}
	}
	if rows := answerRows(people, "orders-svc"); len(wantOrders) == 0 || !reflect.DeepEqual(rows, wantOrders) {
		t.Errorf("get_data_context people/main orders-svc rows:\n  got:  %v\n  want: %v", rows, wantOrders)
	}
	after := dataContext(t, ws, users)
	if rows := answerRows(after, "orders-svc"); len(rows) != 0 {
		t.Errorf("get_data_context users/main still lists orders-svc after the rename: %v", rows)
	}
	if rows := answerRows(after, "billing-svc"); len(rows) == 0 {
		t.Errorf("get_data_context users/main lost billing-svc, whose own catalog still says users")
	}
}
