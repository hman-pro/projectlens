//go:build smoke

package smoketest

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/mark3labs/mcp-go/client"

	"github.com/hman-pro/projectlens/internal/mcpserver"
	"github.com/hman-pro/projectlens/internal/workspace"
)

// Each member defines Greeter in its own language. beta's Greet calls
// Format (a call edge), and beta has three commits touching Greeter.cs and
// Audit.cs (history and coupling in a non-home member).
var (
	alphaFiles = map[string]string{
		"go.mod": "module example.com/alpha\n\ngo 1.22\n",
		"greeter/greeter.go": `package greeter

// Greeter greets visitors to alpha.
type Greeter struct{ Name string }

// Greet returns a greeting for the visitor.
func (g Greeter) Greet() string { return helper(g.Name) }

func helper(name string) string { return "hello " + name }
`,
	}
	betaFiles = map[string]string{
		"Beta.csproj": `<Project Sdk="Microsoft.NET.Sdk">
  <PropertyGroup>
    <TargetFramework>net8.0</TargetFramework>
  </PropertyGroup>
</Project>
`,
		"Greeter.cs": `namespace Beta;

/// <summary>Greeter greets visitors to beta.</summary>
public class Greeter
{
    public string Greet(string name) => Format(name);

    private static string Format(string name) => "hello " + name;
}
`,
		"Audit.cs": `namespace Beta;

/// <summary>Audit records each greeting.</summary>
public class Audit
{
    public void Record(string message) { }
}
`,
	}
	gammaFiles = map[string]string{
		"pyproject.toml":    "[project]\nname = \"gamma\"\nversion = \"0.1.0\"\n",
		"gamma/__init__.py": "",
		"gamma/greeter.py": `class Greeter:
    """Greeter greets visitors to gamma."""

    def greet(self, name):
        return _format(name)


def _format(name):
    return "hello " + name
`,
	}
	deltaFiles = map[string]string{
		"go.mod":   "module example.com/delta\n\ngo 1.22\n",
		"delta.go": "package delta\n\n// Delta joins the workspace late.\nfunc Delta() {}\n",
	}
)

// greeterFile is the file defining Greeter in each member.
var greeterFile = map[string]string{
	"alpha": "greeter/greeter.go",
	"beta":  "Greeter.cs",
	"gamma": "gamma/greeter.py",
}

// makeRepo writes files into dir and commits them as one git repository.
func makeRepo(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for rel, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", p, err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatalf("write %s: %v", p, err)
		}
	}
	env := fixtureGitEnv()
	git(t, dir, env, "init", "-q", "-b", "main")
	git(t, dir, env, "add", "-f", ".")
	git(t, dir, env, "commit", "-q", "-m", "initial")
}

// appendCommit appends a comment line to each file and commits.
func appendCommit(t *testing.T, dir, msg string, files ...string) {
	t.Helper()
	for _, f := range files {
		fh, err := os.OpenFile(filepath.Join(dir, f), os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			t.Fatalf("open %s: %v", f, err)
		}
		if _, err := fmt.Fprintf(fh, "// %s\n", msg); err != nil {
			fh.Close()
			t.Fatalf("append %s: %v", f, err)
		}
		if err := fh.Close(); err != nil {
			t.Fatalf("close %s: %v", f, err)
		}
	}
	git(t, dir, fixtureGitEnv(), "commit", "-q", "-am", msg)
}

func gitHead(t *testing.T, dir string) string {
	t.Helper()
	out, err := gitOutput(dir, "rev-parse", "HEAD")
	if err != nil {
		t.Fatalf("rev-parse in %s: %v", dir, err)
	}
	return strings.TrimSpace(string(out))
}

// cliStatus mirrors `lens status --json` (contracts/cli.md).
type cliStatus struct {
	Workspace    string                      `json:"workspace"`
	Members      []workspace.MemberStatus    `json:"members"`
	WorkspaceRun *workspace.WorkspaceRunView `json:"workspace_run,omitempty"`
	// HTTPLinks is the latest HTTP link run (spec 009), set once one has run.
	HTTPLinks *workspace.HTTPLinkRunView `json:"http_links,omitempty"`
}

// cliSync mirrors `lens workspace sync --json` (contracts/cli.md).
type cliSync struct {
	Workspace   string   `json:"workspace"`
	Added       []string `json:"added"`
	Missing     []string `json:"missing"`
	Reactivated []string `json:"reactivated"`
	Unchanged   []string `json:"unchanged"`
}

// memberFingerprint is a digest of one member schema's rows: run history,
// files, symbols, chunks, embeddings and edges. Equal fingerprints mean the
// member's data and run history are unchanged.
func memberFingerprint(t *testing.T, db, schema string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, tbl := range []string{"index_runs", "files", "symbols", "chunks", "embeddings", "edges"} {
		q := fmt.Sprintf(`SELECT count(*)::text || ':' || md5(coalesce(string_agg(t::text, '|' ORDER BY t::text), '')) FROM %s t`, table(schema, tbl))
		out[tbl] = queryStrings(t, db, q)[0]
	}
	return out
}

// memberCounts returns the files, symbols, chunks and edges row counts.
func memberCounts(t *testing.T, db, schema string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, tbl := range []string{"files", "symbols", "chunks", "edges"} {
		out[tbl] = queryStrings(t, db, "SELECT count(*)::text FROM "+table(schema, tbl))[0]
	}
	return out
}

func schemaExists(t *testing.T, db, schema string) bool {
	t.Helper()
	return len(queryStrings(t, db, "SELECT nspname::text FROM pg_namespace WHERE nspname = $1", schema)) == 1
}

// indexLines returns index-all's per-member summary lines, keyed by repo.
func indexLines(out string) map[string]string {
	lines := map[string]string{}
	for _, l := range strings.Split(out, "\n") {
		repo, rest, ok := strings.Cut(l, ": ")
		if ok && !strings.ContainsAny(repo, " =") && repo != "" &&
			(strings.HasPrefix(rest, "succeeded") || strings.HasPrefix(rest, "failed") || strings.HasPrefix(rest, "skipped")) {
			lines[repo] = rest
		}
	}
	return lines
}

func hitRepos(hits []mcpserver.SymbolHit) []string {
	seen := map[string]bool{}
	var out []string
	for _, h := range hits {
		if !seen[h.Repo] {
			seen[h.Repo] = true
			out = append(out, h.Repo)
		}
	}
	sort.Strings(out)
	return out
}

func knowledgeTitles(entries []mcpserver.KnowledgeHit) []string {
	out := []string{}
	for _, e := range entries {
		out = append(out, e.KnowledgeScope+"/"+e.Repo+":"+e.Title)
	}
	return out
}

func findKnowledge(entries []mcpserver.KnowledgeHit, title string) (mcpserver.KnowledgeHit, bool) {
	for _, e := range entries {
		if e.Title == title {
			return e, true
		}
	}
	return mcpserver.KnowledgeHit{}, false
}

// TestSmoke_Workspace drives a three-repository workspace discovered from one
// root through the CLI and lens-mcp (SC-001 to SC-006; SC-009 with
// TestSmoke_FullLoop for SC-007).
func TestSmoke_Workspace(t *testing.T) {
	ollama := NewFakeOllama(1024)
	defer ollama.Close()
	db := freshDatabase(t)

	root := t.TempDir()
	repoDir := func(slug string) string { return filepath.Join(root, slug) }
	makeRepo(t, repoDir("alpha"), alphaFiles)
	makeRepo(t, repoDir("beta"), betaFiles)
	appendCommit(t, repoDir("beta"), "rev 2", "Greeter.cs", "Audit.cs")
	appendCommit(t, repoDir("beta"), "rev 3", "Greeter.cs", "Audit.cs")
	makeRepo(t, repoDir("gamma"), gammaFiles)

	cfg := writeConfig(t, ollama.URL)
	reg := writeRegistry(t, t.TempDir(), map[string]any{
		"workspaces": []any{map[string]any{"slug": "smoke", "root": root, "config_path": cfg}},
	})
	env := smokeEnv(ollama.URL, db, reg)
	lens := func(args ...string) []string { return append(args, "--registry", reg, "--db", db) }
	schema := func(slug string) string { return "ws_smoke__" + slug }

	// SC-001: one command indexes all three members.
	runLens(t, env, lens("migrate")...)
	out := runLens(t, env, lens("index-all")...)
	lines := indexLines(out)
	for _, slug := range []string{"alpha", "beta", "gamma"} {
		if lines[slug] != "succeeded" {
			t.Errorf("index-all %s: %q, want succeeded\n%s", slug, lines[slug], out)
		}
	}
	if len(lines) != 3 {
		t.Errorf("index-all summary lines = %v, want alpha, beta and gamma", lines)
	}

	st := lensJSON[cliStatus](t, env, lens("status", "--json")...)
	var statusRepos []string
	for _, m := range st.Members {
		statusRepos = append(statusRepos, m.Repo)
		head := gitHead(t, repoDir(m.Repo))
		if m.State != "ready" || m.IndexedCommit != head || m.Head != head || m.Stale == nil || *m.Stale {
			t.Errorf("status %s = state %q indexed %q head %q stale %v, want ready at %s and fresh",
				m.Repo, m.State, m.IndexedCommit, m.Head, m.Stale, head)
		}
	}
	if st.Workspace != "smoke" || strings.Join(statusRepos, ",") != "alpha,beta,gamma" {
		t.Fatalf("status workspace %q members %v, want smoke with alpha,beta,gamma", st.Workspace, statusRepos)
	}
	if wr := st.WorkspaceRun; wr == nil || wr.Command != "index-all" || wr.Status != "completed" || len(wr.Members) != 3 {
		t.Errorf("status workspace_run = %+v, want a completed index-all over 3 members", st.WorkspaceRun)
	}

	// SC-002: re-indexing alpha leaves beta and gamma untouched, and alpha's
	// own re-index gives the same data as the workspace-wide run.
	alphaBefore := memberCounts(t, db, schema("alpha"))
	alphaRuns := func() string {
		return queryStrings(t, db, "SELECT count(*)::text FROM "+table(schema("alpha"), "index_runs"))[0]
	}
	alphaRunsBefore := alphaRuns()
	betaBefore := memberFingerprint(t, db, schema("beta"))
	gammaBefore := memberFingerprint(t, db, schema("gamma"))
	runLens(t, env, lens("index-all", "--repo", "alpha", "--full")...)
	if got := memberFingerprint(t, db, schema("beta")); !reflect.DeepEqual(got, betaBefore) {
		t.Errorf("re-indexing alpha changed beta:\nbefore %v\nafter  %v", betaBefore, got)
	}
	if got := memberFingerprint(t, db, schema("gamma")); !reflect.DeepEqual(got, gammaBefore) {
		t.Errorf("re-indexing alpha changed gamma:\nbefore %v\nafter  %v", gammaBefore, got)
	}
	if got := alphaRuns(); got == alphaRunsBefore {
		t.Errorf("index-all --repo alpha recorded no alpha run (%s before and after)", got)
	}
	if got := memberCounts(t, db, schema("alpha")); !reflect.DeepEqual(got, alphaBefore) {
		t.Errorf("alpha alone indexed %v, the workspace run %v", got, alphaBefore)
	}
	if n := queryStrings(t, db, "SELECT count(*)::text FROM "+table(schema("alpha"), "symbols")+" WHERE name = 'Greeter'"); n[0] == "0" {
		t.Errorf("alpha has no Greeter symbol after re-index")
	}

	// SC-002: a broken member fails alone while the others index fully. Its
	// .git points nowhere, so the code stage cannot read HEAD. (With no
	// source files the code stage never asks git, and index-all only warns
	// about the failed history stage, as it did for a single repository.)
	broken := repoDir("broken")
	if err := os.MkdirAll(broken, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(broken, ".git"), []byte("gitdir: /nonexistent/projectlens-smoke\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(broken, "broken.go"), []byte("package broken\n\nfunc Broken() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, code := runLensCode(t, env, lens("index-all")...)
	lines = indexLines(stdout + stderr)
	if code != 1 {
		t.Errorf("index-all with a broken member exited %d, want 1\n%s%s", code, stdout, stderr)
	}
	if !strings.HasPrefix(lines["broken"], "failed (") {
		t.Errorf("broken member: %q, want failed (<reason>)\n%s%s", lines["broken"], stdout, stderr)
	}
	for _, slug := range []string{"alpha", "beta", "gamma"} {
		if lines[slug] != "succeeded" {
			t.Errorf("index-all with a broken member: %s %q, want succeeded", slug, lines[slug])
		}
	}
	// The code stage fails before it records a run, so the failure shows in
	// the workspace run, and broken has no indexed run.
	bst := lensJSON[cliStatus](t, env, lens("status", "--json")...)
	bs := map[string]workspace.MemberStatus{}
	for _, m := range bst.Members {
		bs[m.Repo] = m
	}
	if bs["broken"].State != "not_indexed" || bs["alpha"].State != "ready" {
		t.Errorf("status after the broken run: broken %q, alpha %q; want not_indexed and ready", bs["broken"].State, bs["alpha"].State)
	}
	if wr := bst.WorkspaceRun; wr == nil || wr.Status != "failed" || wr.Members["broken"].Outcome != "failed" ||
		wr.Members["broken"].Reason == "" || wr.Members["alpha"].Outcome != "succeeded" {
		t.Errorf("status workspace_run after the broken run = %+v, want failed with broken failed (reason) and alpha succeeded", bst.WorkspaceRun)
	}
	if err := os.RemoveAll(broken); err != nil {
		t.Fatal(err)
	}
	if sy := lensJSON[cliSync](t, env, lens("workspace", "sync", "--json")...); !slices.Equal(sy.Missing, []string{"broken"}) {
		t.Errorf("sync after removing broken = %+v, want missing [broken]", sy)
	}
	runLens(t, env, lens("workspace", "prune", "broken")...)
	if schemaExists(t, db, schema("broken")) {
		t.Errorf("schema %s survived prune", schema("broken"))
	}

	// MCP: every member is served under /smoke.
	base := startMCP(t, reg, env)
	alpha := mcpClient(t, base+"/smoke/alpha/mcp")
	betaC := mcpClient(t, base+"/smoke/beta/mcp")

	t.Run("SC-003 scope", func(t *testing.T) { checkWorkspaceScope(t, alpha) })
	t.Run("SC-004 non-home member", func(t *testing.T) { checkNonHomeMember(t, alpha, betaC) })
	t.Run("SC-005 knowledge", func(t *testing.T) {
		checkWorkspaceKnowledge(t, alpha, betaC, mcpClient(t, base+"/smoke/gamma/mcp"))
	})
	t.Run("workspace endpoint", func(t *testing.T) {
		ws := mcpClient(t, base+"/smoke/mcp")
		is := callTool[mcpserver.IndexStatusPayload](t, ws, "index_status", nil)
		var repos []string
		for _, m := range is.Members {
			repos = append(repos, m.Repo)
			if m.State != "ready" {
				t.Errorf("index_status %s state %q, want ready", m.Repo, m.State)
			}
		}
		if is.Workspace != "smoke" || is.Home != "" || strings.Join(repos, ",") != "alpha,beta,gamma" {
			t.Errorf("index_status from /smoke/mcp = workspace %q home %q members %v, want smoke, no home, alpha,beta,gamma",
				is.Workspace, is.Home, repos)
		}
		fs := callTool[mcpserver.FindSymbolPayload](t, ws, "find_symbol", map[string]any{"name": "Greeter"})
		if got := hitRepos(fs.Hits); strings.Join(got, ",") != "alpha,beta,gamma" {
			t.Errorf("find_symbol Greeter from /smoke/mcp: hits from %v, want alpha,beta,gamma", got)
		}
	})

	// SC-006: add delta, remove gamma, re-discover; gamma's data stays until pruned.
	makeRepo(t, repoDir("delta"), deltaFiles)
	if err := os.RemoveAll(repoDir("gamma")); err != nil {
		t.Fatal(err)
	}
	sy := lensJSON[cliSync](t, env, lens("workspace", "sync", "--json")...)
	if !slices.Equal(sy.Added, []string{"delta"}) || !slices.Equal(sy.Missing, []string{"gamma"}) {
		t.Errorf("sync = %+v, want added [delta] and missing [gamma]", sy)
	}
	if !schemaExists(t, db, schema("gamma")) {
		t.Fatalf("schema %s dropped before prune", schema("gamma"))
	}
	if n := queryStrings(t, db, "SELECT count(*)::text FROM "+table(schema("gamma"), "symbols")); n[0] == "0" {
		t.Errorf("gamma's symbols are gone before prune")
	}
	states := map[string]string{}
	for _, m := range lensJSON[cliStatus](t, env, lens("status", "--json")...).Members {
		states[m.Repo] = m.State
	}
	if states["gamma"] != "missing" || states["delta"] != "not_indexed" || states["alpha"] != "ready" {
		t.Errorf("status states after sync = %v, want gamma missing, delta not_indexed, alpha ready", states)
	}
	pruned := runLens(t, env, lens("workspace", "prune", "gamma")...)
	if !strings.Contains(pruned, "pruned gamma") {
		t.Errorf("prune output = %q, want it to name gamma", pruned)
	}
	if schemaExists(t, db, schema("gamma")) {
		t.Errorf("schema %s survived prune", schema("gamma"))
	}
	if rows := queryStrings(t, db, "SELECT slug FROM "+table("ws_smoke", "repos")+" ORDER BY slug"); strings.Join(rows, ",") != "alpha,beta,delta" {
		t.Errorf("catalog repos after prune = %v, want alpha,beta,delta", rows)
	}
}

// checkWorkspaceScope covers SC-003 from alpha's session.
func checkWorkspaceScope(t *testing.T, alpha *client.Client) {
	def := callTool[mcpserver.FindSymbolPayload](t, alpha, "find_symbol", map[string]any{"name": "Greeter"})
	if len(def.Hits) == 0 || strings.Join(hitRepos(def.Hits), ",") != "alpha" {
		t.Errorf("find_symbol Greeter (default scope) hits from %v, want only alpha", hitRepos(def.Hits))
	}
	if def.Scope == nil || def.Scope.Requested != "home" || strings.Join(def.Scope.Members, ",") != "alpha" {
		t.Errorf("default scope = %+v, want home over alpha", def.Scope)
	}

	all := callTool[mcpserver.FindSymbolPayload](t, alpha, "find_symbol", map[string]any{"name": "Greeter", "repo": "*"})
	if got := hitRepos(all.Hits); strings.Join(got, ",") != "alpha,beta,gamma" {
		t.Errorf("find_symbol Greeter repo=* hits from %v, want alpha,beta,gamma", got)
	}
	for repo, file := range greeterFile {
		found := false
		for _, h := range all.Hits {
			if h.Repo == repo && h.Name == "Greeter" && h.Evidence.FilePath == file {
				found = true
			}
		}
		if !found {
			t.Errorf("find_symbol Greeter repo=* lacks %s's Greeter in %s: %v", repo, file, hitLabels(all.Hits))
		}
	}
	if all.Scope == nil || all.Scope.Requested != "*" || strings.Join(all.Scope.Members, ",") != "alpha,beta,gamma" || len(all.Scope.Skipped) != 0 {
		t.Errorf("repo=* scope = %+v, want * over alpha,beta,gamma with nothing skipped", all.Scope)
	}

	beta := callTool[mcpserver.FindSymbolPayload](t, alpha, "find_symbol", map[string]any{"name": "Greeter", "repo": "beta"})
	if len(beta.Hits) == 0 || strings.Join(hitRepos(beta.Hits), ",") != "beta" {
		t.Errorf("find_symbol Greeter repo=beta hits from %v, want only beta", hitRepos(beta.Hits))
	}

	sc := callTool[mcpserver.SearchCodePayload](t, alpha, "search_code", map[string]any{"query": "Greeter greets visitors", "repo": "*"})
	if sc.Degradation.Degraded || sc.Scope == nil || strings.Join(sc.Scope.Members, ",") != "alpha,beta,gamma" {
		t.Errorf("search_code repo=* degraded %+v scope %+v, want undegraded over alpha,beta,gamma", sc.Degradation, sc.Scope)
	}
	if got := hitRepos(sc.Hits); strings.Join(got, ",") != "alpha,beta,gamma" {
		t.Errorf("search_code repo=* hits from %v, want alpha,beta,gamma", got)
	}

	msg := callToolError(t, alpha, "find_symbol", map[string]any{"name": "Greeter", "repo": "nope"})
	if !strings.Contains(msg, `unknown repo "nope"; members: alpha, beta, gamma`) {
		t.Errorf("find_symbol repo=nope error = %q, want it to list the members", msg)
	}
}

// checkNonHomeMember covers SC-004: alpha naming beta gets what beta's own
// session gets.
func checkNonHomeMember(t *testing.T, alpha, beta *client.Client) {
	ctxArgs := map[string]any{"name": "Greet"}
	named := callTool[mcpserver.SymbolContextPayload](t, alpha, "get_symbol_context", with(ctxArgs, "repo", "beta"))
	if named.NotFound || named.Repo != "beta" || named.Target.Repo != "beta" || named.Target.Evidence.FilePath != "Greeter.cs" {
		t.Fatalf("get_symbol_context Greet repo=beta = not_found %v repo %q target %+v, want beta's Greet in Greeter.cs",
			named.NotFound, named.Repo, named.Target)
	}
	if !hasHit(named.Callees, "Format") {
		t.Errorf("Greet callees = %v, want Format", trustLabels(named.Callees))
	}
	fmtCtx := callTool[mcpserver.SymbolContextPayload](t, alpha, "get_symbol_context", map[string]any{"name": "Format", "repo": "beta"})
	if !hasHit(fmtCtx.Callers, "Greet") {
		t.Errorf("Format callers = %v, want Greet", trustLabels(fmtCtx.Callers))
	}
	if home := callTool[mcpserver.SymbolContextPayload](t, beta, "get_symbol_context", ctxArgs); !reflect.DeepEqual(named, home) {
		t.Errorf("get_symbol_context from alpha naming beta differs from beta's session:\nnamed %+v\nhome  %+v", named, home)
	}

	histArgs := map[string]any{"name": "Greeter.cs"}
	hist := callTool[mcpserver.ChangeHistoryPayload](t, alpha, "get_change_history", with(histArgs, "repo", "beta"))
	if hist.NotFound || hist.Repo != "beta" || hist.TargetKind != "file" || len(hist.Records) != 3 {
		t.Errorf("get_change_history Greeter.cs repo=beta = %+v, want 3 records for the beta file", hist)
	}
	if home := callTool[mcpserver.ChangeHistoryPayload](t, beta, "get_change_history", histArgs); !reflect.DeepEqual(hist, home) {
		t.Errorf("get_change_history from alpha naming beta differs from beta's session:\nnamed %+v\nhome  %+v", hist, home)
	}

	cp := callTool[mcpserver.CouplingPayload](t, alpha, "get_coupling", with(histArgs, "repo", "beta"))
	var coupled []string
	for _, e := range cp.Coupled {
		coupled = append(coupled, e.FilePath)
	}
	if cp.NotFound || cp.Repo != "beta" || !slices.Contains(coupled, "Audit.cs") {
		t.Errorf("get_coupling Greeter.cs repo=beta = repo %q not_found %v coupled %v, want Audit.cs", cp.Repo, cp.NotFound, coupled)
	}
	if home := callTool[mcpserver.CouplingPayload](t, beta, "get_coupling", histArgs); !reflect.DeepEqual(cp, home) {
		t.Errorf("get_coupling from alpha naming beta differs from beta's session:\nnamed %+v\nhome  %+v", cp, home)
	}
}

// checkWorkspaceKnowledge covers SC-005.
func checkWorkspaceKnowledge(t *testing.T, alpha, beta, gamma *client.Client) {
	const wsTitle, alphaTitle = "smoke: workspace greeting rule", "smoke: alpha greeting detail"
	ws := callTool[mcpserver.SaveKnowledgePayload](t, alpha, "save_knowledge", map[string]any{
		"scope": "workspace", "category": "convention", "title": wsTitle,
		"body": "Every Greeter says hello first.",
	})
	if ws.ID <= 0 || ws.KnowledgeScope != "workspace" || ws.Repo != "" || !ws.Embedded {
		t.Errorf("save_knowledge scope=workspace = %+v, want an embedded workspace entry without repo", ws)
	}
	own := callTool[mcpserver.SaveKnowledgePayload](t, alpha, "save_knowledge", map[string]any{
		"category": "lesson", "title": alphaTitle, "body": "alpha's Greeter keeps its name in a struct field.",
		"anchors": []map[string]string{{"type": "symbol", "ref": "Greeter"}},
	})
	if own.ID <= 0 || own.KnowledgeScope != "repo" || own.Repo != "alpha" || own.AnchorsResolved != 1 {
		t.Errorf("save_knowledge (repo scope) = %+v, want an alpha entry with 1 anchor resolved", own)
	}

	query := map[string]any{"query": "greeting"}
	for name, c := range map[string]*client.Client{"beta": beta, "gamma": gamma, "alpha": alpha} {
		got := callTool[mcpserver.SearchKnowledgePayload](t, c, "search_knowledge", query)
		e, ok := findKnowledge(got.Entries, wsTitle)
		if !ok || e.KnowledgeScope != "workspace" || e.Repo != "" {
			t.Errorf("search_knowledge from %s = %v, want the workspace entry", name, knowledgeTitles(got.Entries))
		}
		_, sawAlpha := findKnowledge(got.Entries, alphaTitle)
		if want := name == "alpha"; sawAlpha != want {
			t.Errorf("search_knowledge from %s found alpha's entry = %v, want %v: %v", name, sawAlpha, want, knowledgeTitles(got.Entries))
		}
	}
	named := callTool[mcpserver.SearchKnowledgePayload](t, beta, "search_knowledge", with(query, "repo", "alpha"))
	if e, ok := findKnowledge(named.Entries, alphaTitle); !ok || e.KnowledgeScope != "repo" || e.Repo != "alpha" {
		t.Errorf("search_knowledge from beta with repo=alpha = %v, want alpha's entry", knowledgeTitles(named.Entries))
	}
	if _, ok := findKnowledge(named.Entries, wsTitle); !ok {
		t.Errorf("search_knowledge from beta with repo=alpha = %v, want the workspace entry too", knowledgeTitles(named.Entries))
	}
}

// with returns a copy of args with key set to value.
func with(args map[string]any, key string, value any) map[string]any {
	out := make(map[string]any, len(args)+1)
	for k, v := range args {
		out[k] = v
	}
	out[key] = value
	return out
}
