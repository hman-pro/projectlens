//go:build integration && perf

package indexer

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"github.com/hman-pro/projectlens/internal/classifier"
	"github.com/hman-pro/projectlens/internal/config"
	"github.com/hman-pro/projectlens/internal/dataaccess"
	"github.com/hman-pro/projectlens/internal/mcpserver"
	"github.com/hman-pro/projectlens/internal/storage"
	"github.com/hman-pro/projectlens/internal/testdb"
)

// Speed checks of spec 004 (T021, research R10) on a generated workspace of
// 5 repositories × 500 functions: one Python library whose helpers reach a
// declared catalog's containers, and four consumers calling them through
// each way in. Nothing generated is committed.
//
//   - SC-004 (spec 004): with the data declaration, indexing takes at most
//     10% longer than before this feature.
//   - SC-005 (spec 003): without a declaration, indexing takes at most 10%
//     longer than before this feature (binding facts are collected on
//     every run since T027).
//   - SC-005 (spec 004): get_data_context answers within 1 s;
//     list_data_containers too (it reads every qualified call).
//
// "Before this feature" is the base commit, perfBaseRef: the test extracts
// it with git archive, builds the same small driver against both trees and
// times Indexer.Run in each, on fresh schemas, interleaved over perfRounds
// rounds; medians are compared. Run with:
//
//	go test -tags 'integration perf' -count=1 -timeout 30m -run TestDataLinksPerf -v ./internal/indexer/
const (
	perfLibModules = 10 // library modules: 25 functions + a class of 25 methods each
	// perfWildcards is how many helpers modules the package re-exports
	// with "from .helpers_KK import *"; the others by name. All of them:
	// before T028, recognition's re-export expansion (dataaccess
	// pyReexports.expand) grew about tenfold per wildcard, and 10 did not
	// finish (30 GB). perfDriverTimeout stops a recurrence early.
	perfWildcards       = perfLibModules
	perfConsumers       = 4
	perfConsumerModules = 10 // consumer modules: 40 functions + a class of 10 methods each
	perfRounds          = 5
	perfGrowth          = 0.10                  // SC-004 / SC-005: at most 10% longer
	perfFloor           = 50 * time.Millisecond // a growth this small always passes (base ~0.9 s)
	perfAnswerBudget    = time.Second
	perfAnswerRuns      = 5 // warm calls after the first
	// perfDriverTimeout bounds one member's index run (about 0.2 s), so a
	// blow-up fails the test instead of hanging and exhausting memory.
	perfDriverTimeout = 2 * time.Minute
	// perfBaseRef is the last main commit before spec 004 (the branch's
	// merge base). PROJECTLENS_PERF_BASE overrides it.
	perfBaseRef = "af37249263c780dcd24d99cb6a48f7bd1a0c7f8b"
	perfLib     = "shop-lib"
)

var perfContainers = []string{"users", "invoices", "groups"}

// perfDeclaration is the generated workspace's data declaration.
const perfDeclaration = `resolution:
  ambiguity_cap: 5
datastore:
  data:
    stores:
      - kind: cosmos
        databases: [main]
    catalogs:
      - { language: python, class: shop_lib.catalog.Containers, kind: cosmos }
    access_classes:
      - language: python
        class: shop_lib.db.MainDb
        kind: cosmos
        database: main
        methods:
          - { name: query,  container_arg: 0, direction: read }
          - { name: upsert, container_arg: 1, direction: write }
        container_getters:
          - { subscript: containers }
`

// perfWorkspace is the generated workspace: repository paths by slug (the
// library first) and the declaration file.
type perfWorkspace struct {
	slugs  []string
	repos  map[string]string
	config string
}

// generatePerfWorkspace writes the library and the consumers as git
// repositories under a temp dir.
func generatePerfWorkspace(t *testing.T) perfWorkspace {
	t.Helper()
	root := t.TempDir()
	ws := perfWorkspace{repos: map[string]string{}, config: filepath.Join(root, "index.yaml")}
	writeFile(t, ws.config, perfDeclaration)

	lib := filepath.Join(root, perfLib)
	ws.slugs, ws.repos[perfLib] = append(ws.slugs, perfLib), lib
	writeFile(t, filepath.Join(lib, "pyproject.toml"), "[project]\nname = \"shop-lib\"\nversion = \"0.1.0\"\n")
	pkg := filepath.Join(lib, "src", "shop_lib")
	var reexports strings.Builder
	reexports.WriteString("\"\"\"Re-exports of every helpers module (way 4).\"\"\"\n\n")
	for k := range perfLibModules {
		if k < perfWildcards {
			fmt.Fprintf(&reexports, "from .helpers_%02d import *\n", k)
		} else {
			fmt.Fprintf(&reexports, "from .helpers_%02d import helper_%02d_20, helper_%02d_21, helper_%02d_22, helper_%02d_23, helper_%02d_24\n", k, k, k, k, k, k)
		}
		writeFile(t, filepath.Join(pkg, fmt.Sprintf("helpers_%02d.py", k)), libModule(k))
	}
	writeFile(t, filepath.Join(pkg, "__init__.py"), reexports.String())
	writeFile(t, filepath.Join(pkg, "catalog.py"), `"""Container names (the declared catalog)."""

from enum import StrEnum


class Containers(StrEnum):
    users = "users"
    invoices = "invoices"
    groups = "groups"
`)
	writeFile(t, filepath.Join(pkg, "db.py"), `"""The declared access class."""


class MainDb:
    def __init__(self, client):
        self.client = client
        self.containers = {}

    def query(self, container, key):
        return self.containers[container].read_item(key, key)

    def upsert(self, item, container):
        return self.containers[container].upsert_item(item)
`)
	runGit(t, lib, "init", "-q", "-b", "main")
	commitAll(t, lib, "generated")

	for c := 1; c <= perfConsumers; c++ {
		slug := fmt.Sprintf("consumer-%d", c)
		dir := filepath.Join(root, slug)
		ws.slugs, ws.repos[slug] = append(ws.slugs, slug), dir
		writeFile(t, filepath.Join(dir, "pyproject.toml"), fmt.Sprintf("[project]\nname = %q\nversion = \"0.1.0\"\n", slug))
		cpkg := filepath.Join(dir, "src", fmt.Sprintf("consumer_%d", c))
		writeFile(t, filepath.Join(cpkg, "__init__.py"), "")
		for k := range perfConsumerModules {
			writeFile(t, filepath.Join(cpkg, fmt.Sprintf("handlers_%02d.py", k)), consumerModule(c, k))
		}
		runGit(t, dir, "init", "-q", "-b", "main")
		commitAll(t, dir, "generated")
	}
	return ws
}

// libModule is helpers_KK: helper_KK_JJ (j 0..24) and StoreKK.get_KK_JJ
// (j 0..23) reach container j%3, reading when j is even and writing when
// odd; helper_KK_20..24 reach helper_KK_19 through 1..5 hops instead.
func libModule(k int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "\"\"\"Generated helpers module %02d.\"\"\"\n\nfrom shop_lib.catalog import Containers\nfrom shop_lib.db import MainDb\n", k)
	access := func(j int) string {
		c := perfContainers[j%3]
		if j%2 == 0 {
			return fmt.Sprintf("db.query(Containers.%s, key)", c)
		}
		return fmt.Sprintf("db.upsert(key, Containers.%s)", c)
	}
	for j := range 25 {
		if j >= 20 {
			fmt.Fprintf(&b, "\n\ndef helper_%02d_%02d(key):\n    return helper_%02d_%02d(key)\n", k, j, k, j-1)
			continue
		}
		fmt.Fprintf(&b, "\n\ndef helper_%02d_%02d(key):\n    db = MainDb(None)\n    return %s\n", k, j, access(j))
	}
	fmt.Fprintf(&b, "\n\nclass Store%02d:\n    def __init__(self):\n        self.client = None\n", k)
	for j := range 24 {
		fmt.Fprintf(&b, "\n    def get_%02d_%02d(self, key):\n        db = MainDb(self.client)\n        return %s\n", k, j, access(j))
	}
	return b.String()
}

// consumerModule is handlers_KK of consumer c, calling library module
// L = (k+c) % 10. Function i (0..39) uses way i%4+1: 1 an imported function,
// 2 a module qualifier, 3 a constructor-built local, 4 a re-exported name;
// each odd i also calls i-1 (a hop inside the consumer). HandlerKK's nine
// methods use way 5 (a field).
func consumerModule(c, k int) string {
	l := (k + c) % perfLibModules
	var head, body strings.Builder
	fmt.Fprintf(&head, "\"\"\"Generated handlers module %02d of consumer %d.\"\"\"\n\nimport shop_lib.helpers_%02d as lib_%02d\nfrom shop_lib.helpers_%02d import Store%02d\n", k, c, l, l, l, l)
	for i := range 40 {
		n := i / 4
		var call string
		switch i % 4 {
		case 0:
			fmt.Fprintf(&head, "from shop_lib.helpers_%02d import helper_%02d_%02d\n", l, l, n)
			call = fmt.Sprintf("    return helper_%02d_%02d(key)\n", l, n)
		case 1:
			call = fmt.Sprintf("    return lib_%02d.helper_%02d_%02d(key)\n", l, l, 10+n)
		case 2:
			call = fmt.Sprintf("    store = Store%02d()\n    return store.get_%02d_%02d(key)\n", l, l, n)
		case 3:
			fmt.Fprintf(&head, "from shop_lib import helper_%02d_%02d as reexported_%02d\n", l, 20+n%5, i)
			call = fmt.Sprintf("    return reexported_%02d(key)\n", i)
		}
		fmt.Fprintf(&body, "\n\ndef handle_%02d_%02d(key):\n", k, i)
		if i%2 == 1 {
			fmt.Fprintf(&body, "    handle_%02d_%02d(key)\n", k, i-1)
		}
		body.WriteString(call)
	}
	fmt.Fprintf(&body, "\n\nclass Handler%02d:\n    def __init__(self):\n        self.store = Store%02d()\n", k, l)
	for m := range 9 {
		fmt.Fprintf(&body, "\n    def serve_%02d(self, key):\n        return self.store.get_%02d_%02d(key)\n", m, l, 10+m)
	}
	return head.String() + body.String()
}

func TestDataLinksPerf(t *testing.T) {
	ws := generatePerfWorkspace(t)
	t.Run("data answers within 1 s", func(t *testing.T) { perfDataAnswers(t, ws) })
	t.Run("index time against the base", func(t *testing.T) { perfIndexTime(t, ws) })
}

// perfDataAnswers indexes the workspace with this tree's indexer and times
// get_data_context and list_data_containers over all five members.
func perfDataAnswers(t *testing.T, ws perfWorkspace) {
	cfg, err := config.Load(ws.config)
	if err != nil {
		t.Fatal(err)
	}
	data, err := dataaccess.Compile(cfg.Datastore.Data, cfg.Resolution.AmbiguityCap)
	if err != nil {
		t.Fatal(err)
	}
	var parts []mcpserver.MemberParts
	for _, slug := range ws.slugs {
		db := testdb.Scratch(t, "perf_"+strings.ReplaceAll(slug, "-", "_"))
		opts := Options{Data: data, AmbiguityCap: cfg.Resolution.AmbiguityCap}
		if _, err := New(db, nil, nil, ws.repos[slug], classifier.DefaultConfig(), opts).Run(context.Background(), true); err != nil {
			t.Fatalf("index %s: %v", slug, err)
		}
		parts = append(parts, mcpserver.MemberParts{Slug: slug, StorageSchema: slug, DB: db})
	}
	srv := mcpserver.NewWorkspaceFromParts("perf", nil, parts, nil).MCPServer("")

	var ctxPayload mcpserver.DataContextPayload
	timeAnswer(t, srv.GetTool("get_data_context"), map[string]any{"name": "users", "database": "main"}, &ctxPayload)
	// Consumer code touches no container itself: every reader and writer
	// it has comes through shop-lib (counts are complete; lines are capped).
	counts := map[string]string{}
	for _, r := range ctxPayload.Repos {
		counts[r.Repo] = fmt.Sprintf("%d readers %d writers", r.Readers, r.Writers)
		if r.Repo != perfLib && r.Readers+r.Writers == 0 {
			t.Errorf("get_data_context users: %s has no reader or writer through %s; the answer measured is not the cross-repository one", r.Repo, perfLib)
		}
	}
	t.Logf("get_data_context users: %v, truncated %v, %d unresolved calls", counts, ctxPayload.Truncated, ctxPayload.UnresolvedCallCount)
	if len(ctxPayload.Repos) != len(ws.slugs) {
		t.Errorf("get_data_context users: %d repos, want all %d", len(ctxPayload.Repos), len(ws.slugs))
	}

	var list mcpserver.DataListPayload
	timeAnswer(t, srv.GetTool("list_data_containers"), map[string]any{}, &list)
	for _, d := range list.Databases {
		for _, c := range d.Containers {
			t.Logf("list_data_containers %s/%s/%s: readers %d writers %d repos %v", d.Kind, d.Database, c.Name, c.Readers, c.Writers, c.Repos)
			if len(c.Repos) != len(ws.slugs) {
				t.Errorf("list_data_containers %s: repos %v, want all %d", c.Name, c.Repos, len(ws.slugs))
			}
		}
	}
}

// timeAnswer calls tool once cold and perfAnswerRuns times warm, decodes the
// structured answer into out, and checks that the first call and the warm
// median answer within perfAnswerBudget.
func timeAnswer(t *testing.T, tool *server.ServerTool, args map[string]any, out any) {
	t.Helper()
	if tool == nil {
		t.Fatal("tool not registered")
	}
	name, _ := json.Marshal(args)
	var runs []time.Duration
	for i := 0; i <= perfAnswerRuns; i++ {
		start := time.Now()
		res, err := tool.Handler(context.Background(), mcp.CallToolRequest{Params: mcp.CallToolParams{Arguments: args}})
		runs = append(runs, time.Since(start))
		if err != nil || res.IsError {
			t.Fatalf("%s: %v %+v", name, err, res)
		}
		if i == 0 {
			raw, err := json.Marshal(res.StructuredContent)
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(raw, out); err != nil {
				t.Fatal(err)
			}
		}
	}
	cold, warm := runs[0], slices.Clone(runs[1:])
	slices.Sort(warm)
	t.Logf("%T %s: first %s, warm median %s, warm max %s (budget %s)", out, name,
		cold.Round(time.Millisecond), median(warm).Round(time.Millisecond), warm[len(warm)-1].Round(time.Millisecond), perfAnswerBudget)
	if cold >= perfAnswerBudget || median(warm) >= perfAnswerBudget {
		t.Errorf("%T %s: first %s, warm median %s; want both under %s", out, name, cold, median(warm), perfAnswerBudget)
	}
}

func median(ds []time.Duration) time.Duration {
	s := slices.Clone(ds)
	slices.Sort(s)
	return s[len(s)/2]
}

// perfDriver migrates a fresh schema with its tree's migrations, then times
// one full Indexer.Run of a repository into it and prints the nanoseconds.
// It is built against both trees, so it uses only APIs the base has too.
// Args: <schema> <repo> [<config with datastore.data>]; the database URL
// comes from PROJECTLENS_DATABASE_URL.
const perfDriver = `package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/hman-pro/projectlens/internal/classifier"
	"github.com/hman-pro/projectlens/internal/config"
	"github.com/hman-pro/projectlens/internal/dataaccess"
	"github.com/hman-pro/projectlens/internal/indexer"
	"github.com/hman-pro/projectlens/internal/storage"
	"github.com/hman-pro/projectlens/migrations"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "perfdriver:", err)
		os.Exit(1)
	}
}

func run() error {
	ctx := context.Background()
	url := os.Getenv("PROJECTLENS_DATABASE_URL")
	schema, repo := os.Args[1], os.Args[2]
	opts := indexer.Options{}
	if len(os.Args) > 3 {
		cfg, err := config.Load(os.Args[3])
		if err != nil {
			return fmt.Errorf("load config: %w", err)
		}
		opts.AmbiguityCap = cfg.Resolution.AmbiguityCap
		if opts.Data, err = dataaccess.Compile(cfg.Datastore.Data, cfg.Resolution.AmbiguityCap); err != nil {
			return fmt.Errorf("compile declaration: %w", err)
		}
	}
	root, err := storage.ConnectRoot(ctx, url)
	if err != nil {
		return fmt.Errorf("connect root: %w", err)
	}
	defer root.Close()
	if err := root.MigrateInSchema(ctx, migrations.FS, schema); err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	db, err := storage.ConnectScoped(ctx, url, schema, storage.PoolOptions{})
	if err != nil {
		return fmt.Errorf("connect scoped: %w", err)
	}
	defer db.Close()
	start := time.Now()
	if _, err := indexer.New(db, nil, nil, repo, classifier.DefaultConfig(), opts).Run(ctx, true); err != nil {
		return fmt.Errorf("index: %w", err)
	}
	fmt.Println(time.Since(start).Nanoseconds())
	return nil
}
`

// buildDriver builds perfDriver against the module at root into out, adding
// it through a build overlay so neither tree is written to.
func buildDriver(t *testing.T, root, out string) {
	t.Helper()
	dir := t.TempDir()
	src := filepath.Join(dir, "main.go")
	writeFile(t, src, perfDriver)
	overlay, err := json.Marshal(map[string]any{"Replace": map[string]string{
		filepath.Join(root, "cmd", "lens-perfdriver", "main.go"): src,
	}})
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "overlay.json"), string(overlay))
	cmd := exec.Command("go", "build", "-overlay", filepath.Join(dir, "overlay.json"), "-o", out, "./cmd/lens-perfdriver")
	cmd.Dir = root
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build driver in %s: %v\n%s", root, err, b)
	}
}

// baseTree extracts the base commit into a temp dir with git archive.
func baseTree(t *testing.T, repoRoot string) string {
	t.Helper()
	ref := os.Getenv("PROJECTLENS_PERF_BASE")
	if ref == "" {
		ref = perfBaseRef
	}
	dir := t.TempDir()
	tarball := filepath.Join(t.TempDir(), "base.tar")
	if b, err := exec.Command("git", "-C", repoRoot, "archive", "-o", tarball, ref).CombinedOutput(); err != nil {
		t.Skipf("skipping the index-time checks (SC-004, spec 003 SC-005): base commit %s is not in this clone "+
			"(shallow clone? run git fetch --unshallow, or set PROJECTLENS_PERF_BASE): %v\n%s", ref, err, b)
	}
	if b, err := exec.Command("tar", "-xf", tarball, "-C", dir).CombinedOutput(); err != nil {
		t.Fatalf("extract base: %v\n%s", err, b)
	}
	t.Logf("base: %s", ref)
	return dir
}

// perfIndexTime times full index runs of every member with the base and
// this tree, with and without the declaration, and compares medians.
func perfIndexTime(t *testing.T, ws perfWorkspace) {
	repoRoot, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	bins := t.TempDir()
	drivers := map[string]string{"base": filepath.Join(bins, "base"), "head": filepath.Join(bins, "head")}
	buildDriver(t, repoRoot, drivers["head"])
	buildDriver(t, baseTree(t, repoRoot), drivers["base"])

	root := testdb.Root(t)
	modes := []struct {
		name, sc, config string
	}{
		{"declared", "SC-004 (spec 004)", ws.config},
		{"undeclared", "SC-005 (spec 003)", ""},
	}
	// totals[mode][tree] per round; repoRuns[mode][tree][slug] per round.
	totals := map[string]map[string][]time.Duration{}
	repoRuns := map[string]map[string]map[string][]time.Duration{}
	for _, m := range modes {
		totals[m.name] = map[string][]time.Duration{}
		repoRuns[m.name] = map[string]map[string][]time.Duration{"base": {}, "head": {}}
	}
	for round := range perfRounds {
		trees := []string{"base", "head"}
		if round%2 == 1 {
			trees = []string{"head", "base"}
		}
		for _, m := range modes {
			for _, tree := range trees {
				var total time.Duration
				for _, slug := range ws.slugs {
					d := runDriver(t, root, drivers[tree], ws.repos[slug], m.config)
					repoRuns[m.name][tree][slug] = append(repoRuns[m.name][tree][slug], d)
					total += d
				}
				totals[m.name][tree] = append(totals[m.name][tree], total)
			}
		}
	}

	for _, m := range modes {
		base, head := median(totals[m.name]["base"]), median(totals[m.name]["head"])
		growth := float64(head-base) / float64(base)
		t.Logf("%s, %s: all 5 repos, median of %d rounds: base %s, head %s, growth %+.1f%% (base runs %v, head runs %v)",
			m.sc, m.name, perfRounds, base.Round(time.Millisecond), head.Round(time.Millisecond), growth*100,
			rounded(totals[m.name]["base"]), rounded(totals[m.name]["head"]))
		for _, slug := range ws.slugs {
			rb, rh := median(repoRuns[m.name]["base"][slug]), median(repoRuns[m.name]["head"][slug])
			t.Logf("  %s %s: base %s, head %s, growth %+.1f%%", m.name, slug,
				rb.Round(time.Millisecond), rh.Round(time.Millisecond), float64(rh-rb)/float64(rb)*100)
		}
		if allowed := max(time.Duration(float64(base)*perfGrowth), perfFloor); head-base > allowed {
			t.Errorf("%s, %s: index time grew from %s to %s (%+.1f%%); want at most %.0f%% (or %s)",
				m.sc, m.name, base, head, growth*100, perfGrowth*100, perfFloor)
		}
	}
}

func rounded(ds []time.Duration) []time.Duration {
	out := make([]time.Duration, len(ds))
	for i, d := range ds {
		out[i] = d.Round(time.Millisecond)
	}
	return out
}

// runDriver indexes repo with driver into a fresh schema, drops the schema
// and returns the run's time.
func runDriver(t *testing.T, root *storage.DB, driver, repo, cfgPath string) time.Duration {
	t.Helper()
	schema := testdb.SchemaName(t, "perf_run")
	testdb.DropOnCleanup(t, root, schema)
	args := []string{schema, repo}
	if cfgPath != "" {
		args = append(args, cfgPath)
	}
	ctx, cancel := context.WithTimeout(context.Background(), perfDriverTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, driver, args...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if ctx.Err() != nil {
		t.Fatalf("%s %s: no answer within %s (killed): %v\n%s", driver, repo, perfDriverTimeout, err, stderr.String())
	}
	if err != nil {
		t.Fatalf("%s %s: %v\n%s", driver, repo, err, stderr.String())
	}
	var ns int64
	if _, err := fmt.Sscan(strings.TrimSpace(string(out)), &ns); err != nil {
		t.Fatalf("%s %s: output %q: %v", driver, repo, out, err)
	}
	if _, err := root.Pool.Exec(context.Background(), "DROP SCHEMA "+storage.QuoteSchema(schema)+" CASCADE"); err != nil {
		t.Fatalf("drop %s: %v", schema, err)
	}
	return time.Duration(ns)
}
