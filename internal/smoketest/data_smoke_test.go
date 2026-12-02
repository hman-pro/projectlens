//go:build smoke

package smoketest

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/client"
	"gopkg.in/yaml.v3"

	"github.com/hman-pro/projectlens/internal/mcpserver"
	"github.com/hman-pro/projectlens/internal/workspace"
)

// dataMembers are the members of testdata/data-workspace (specs 003 and 004).
var dataMembers = []string{"billing-svc", "orders-svc", "records-lib", "shop-lib"}

// dataKey is one container answer: a database ("" when unknown) and a name.
type dataKey struct{ database, name string }

// dataExpect is one seeded `expect:` entry of the fixture.
type dataExpect struct {
	repo, file string
	line       int
	direction  string // read | write | both | reference
	class      string
	key        dataKey
}

// row renders an expected or answered access as a comparable string.
func dataRow(repo, file string, line int, direction, class string, candidates []string) string {
	s := fmt.Sprintf("%s %s:%d %s %s", repo, file, line, direction, class)
	if len(candidates) > 0 {
		s += " candidates=" + strings.Join(candidates, ",")
	}
	return s
}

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

// dataExpectations parses every `# expect:` / `// expect:` comment of the
// fixture: `<direction> <class> <database> <container>` entries separated by
// `;` ("-" = unknown database, readwrite = both), or `none`. It returns the
// entries and the "repo file:line" of every `none` comment. Spec 004 entries
// (`repo=` links across projects, `unresolved` calls) are skipped here.
func dataExpectations(t *testing.T, fixture string) ([]dataExpect, []string) {
	t.Helper()
	var entries []dataExpect
	var none []string
	for _, repo := range dataMembers {
		for rel, body := range readTree(t, filepath.Join(fixture, repo)) {
			if !strings.HasSuffix(rel, ".py") && !strings.HasSuffix(rel, ".cs") {
				continue
			}
			sc := bufio.NewScanner(strings.NewReader(body))
			for line := 1; sc.Scan(); line++ {
				text := sc.Text()
				i := strings.Index(text, "expect: ")
				if i < 0 || !(strings.Contains(text[:i], "# ") || strings.Contains(text[:i], "// ")) {
					continue
				}
				spec := strings.TrimSpace(text[i+len("expect: "):])
				if spec == "none" {
					none = append(none, fmt.Sprintf("%s %s:%d", repo, rel, line))
					continue
				}
				for _, e := range strings.Split(spec, ";") {
					f := strings.Fields(e)
					if isLinkExpect(f) {
						continue
					}
					if len(f) != 4 {
						t.Fatalf("%s/%s:%d: expect entry %q does not have 4 tokens", repo, rel, line, e)
					}
					dir, database := f[0], f[2]
					if dir == "readwrite" {
						dir = "both"
					}
					if database == "-" {
						database = ""
					}
					entries = append(entries, dataExpect{repo: repo, file: rel, line: line, direction: dir,
						class: f[1], key: dataKey{database: database, name: f[3]}})
				}
			}
		}
	}
	return entries, none
}

// isLinkExpect reports whether an `expect:` entry is spec 004's (a line
// linked across projects, or an unresolved call).
func isLinkExpect(fields []string) bool {
	if len(fields) > 0 && fields[0] == "unresolved" {
		return true
	}
	for _, f := range fields {
		if strings.HasPrefix(f, "repo=") {
			return true
		}
	}
	return false
}

// wantRows groups the expected rows by container. An ambiguous entry's
// candidates are the known databases its comment names for that container.
func wantRows(entries []dataExpect) map[dataKey][]string {
	out := map[dataKey][]string{}
	for _, e := range entries {
		var candidates []string
		if e.class == "ambiguous" {
			for _, o := range entries {
				if o.repo == e.repo && o.file == e.file && o.line == e.line && o.key.name == e.key.name &&
					o.key.database != "" && !slices.Contains(candidates, o.key.database) {
					candidates = append(candidates, o.key.database)
				}
			}
			sort.Strings(candidates)
		}
		out[e.key] = append(out[e.key], dataRow(e.repo, e.file, e.line, e.direction, e.class, candidates))
	}
	for k := range out {
		sort.Strings(out[k])
	}
	return out
}

// answerRows renders every line and reference line of a get_data_context
// answer, optionally only those of one repo.
func answerRows(p mcpserver.DataContextPayload, repo string) []string {
	rows := []string{}
	for _, r := range p.Repos {
		if repo != "" && r.Repo != repo {
			continue
		}
		for _, l := range append(append([]mcpserver.DataLine{}, r.Lines...), r.ReferenceLines...) {
			rows = append(rows, dataRow(r.Repo, l.FilePath, l.Line, l.Direction, l.ConfidenceClass, l.CandidateDatabases))
		}
	}
	sort.Strings(rows)
	return rows
}

// dataContext asks get_data_context for key; an unknown database is asked
// by name alone.
func dataContext(t *testing.T, c *client.Client, key dataKey) mcpserver.DataContextPayload {
	t.Helper()
	args := map[string]any{"name": key.name}
	if key.database != "" {
		args["database"] = key.database
	}
	p := callTool[mcpserver.DataContextPayload](t, c, "get_data_context", args)
	if p.NotFound || p.Ambiguous || p.Database != key.database || p.Truncated {
		t.Fatalf("get_data_context %+v = not_found %v ambiguous %v database %q truncated %v, want an answer for database %q",
			key, p.NotFound, p.Ambiguous, p.Database, p.Truncated, key.database)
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
	entries, none := dataExpectations(t, fixture)
	want := wantRows(entries)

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
		if key.name == "orders" {
			wantKind = "docstore" // SC-007: an SDK method only the declaration names
		}
		if p.Kind != wantKind {
			t.Errorf("get_data_context %+v kind = %q, want %q", key, p.Kind, wantKind)
		}
	}
	users := dataKey{database: "main", name: "users"}
	if len(want[users]) == 0 || len(want[dataKey{name: "orders"}]) == 0 {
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
			listed[dataKey{database: d.Database, name: c.Name}] = c
		}
	}
	var listedKeys, wantKeys []string
	for k := range listed {
		listedKeys = append(listedKeys, fmt.Sprintf("%s/%s", k.database, k.name))
	}
	for k := range want {
		wantKeys = append(wantKeys, fmt.Sprintf("%s/%s", k.database, k.name))
	}
	sort.Strings(listedKeys)
	sort.Strings(wantKeys)
	if !reflect.DeepEqual(listedKeys, wantKeys) || lp.UnresolvedCount != 0 {
		t.Errorf("list_data_containers = %v (unresolved %d), want %v and none unresolved", listedKeys, lp.UnresolvedCount, wantKeys)
	}
	for key := range want {
		p := dataContext(t, ws, key)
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
	people := dataContext(t, ws, dataKey{database: "main", name: "people"})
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
