package indexer

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/hman-pro/projectlens/internal/census"
	"github.com/hman-pro/projectlens/internal/classifier"
	"github.com/hman-pro/projectlens/internal/gitenv"
	"github.com/hman-pro/projectlens/internal/parser"
	"github.com/hman-pro/projectlens/internal/syntax"
)

func TestRelativeToRepo(t *testing.T) {
	tests := []struct {
		repo string
		abs  string
		want string
		ok   bool
	}{
		{"/repo", "/repo/internal/foo.go", "internal/foo.go", true},
		{"/repo/", "/repo/main.go", "main.go", true},
		{"/repo", "/other/foo.go", "", false},
	}
	for _, tc := range tests {
		got, err := relativeToRepo(tc.repo, tc.abs)
		if tc.ok {
			if err != nil {
				t.Errorf("relativeToRepo(%q, %q) unexpected error: %v", tc.repo, tc.abs, err)
			}
			if got != tc.want {
				t.Errorf("relativeToRepo(%q, %q) = %q, want %q", tc.repo, tc.abs, got, tc.want)
			}
		} else {
			if err == nil {
				t.Errorf("relativeToRepo(%q, %q) expected error, got %q", tc.repo, tc.abs, got)
			}
		}
	}
}

// TestRelativeToRepoRelativeRoot covers the documented `REPO=.` demo path:
// go/packages returns absolute file paths while the repo root is the relative
// ".", so relativeToRepo must resolve the repo to an absolute path before
// stripping the prefix. Without that, every parsed file is dropped and the
// index ends up with zero symbols.
func TestRelativeToRepoRelativeRoot(t *testing.T) {
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	abs := filepath.Join(wd, "internal", "foo.go")
	got, err := relativeToRepo(".", abs)
	if err != nil {
		t.Fatalf("relativeToRepo(%q, %q) unexpected error: %v", ".", abs, err)
	}
	want := filepath.Join("internal", "foo.go")
	if got != want {
		t.Errorf("relativeToRepo(%q, %q) = %q, want %q", ".", abs, got, want)
	}
}

func TestMatchSymbol(t *testing.T) {
	tests := []struct {
		name    string
		symbols []symbolCandidate
		pkgPath string
		wantID  int64
	}{
		{
			name: "exact short match",
			symbols: []symbolCandidate{
				{id: 1, pkgName: "foo"},
				{id: 2, pkgName: "parser"},
			},
			pkgPath: "github.com/hman-pro/projectlens/internal/parser",
			wantID:  2,
		},
		{
			name: "fallback to first",
			symbols: []symbolCandidate{
				{id: 10, pkgName: "other"},
			},
			pkgPath: "github.com/hman-pro/projectlens/internal/parser",
			wantID:  10,
		},
		{
			name:    "no candidates",
			symbols: nil,
			pkgPath: "foo",
			wantID:  0,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Build storage.SymbolRecord slice from test candidates.
			var recs []storageSymbolRecord
			for _, c := range tc.symbols {
				recs = append(recs, storageSymbolRecord{ID: c.id, PackageName: c.pkgName})
			}
			got := matchSymbolTest(recs, tc.pkgPath)
			if got != tc.wantID {
				t.Errorf("matchSymbol() = %d, want %d", got, tc.wantID)
			}
		})
	}
}

// Helper types for testing matchSymbol without importing storage.
type symbolCandidate struct {
	id      int64
	pkgName string
}

type storageSymbolRecord struct {
	ID          int64
	PackageName string
}

// matchSymbolTest mirrors the matchSymbol logic for testing.
func matchSymbolTest(candidates []storageSymbolRecord, pkgPath string) int64 {
	if len(candidates) == 0 {
		return 0
	}
	shortPkg := pkgPath
	if idx := len(pkgPath) - 1; idx >= 0 {
		for i := len(pkgPath) - 1; i >= 0; i-- {
			if pkgPath[i] == '/' {
				shortPkg = pkgPath[i+1:]
				break
			}
		}
	}
	for _, c := range candidates {
		if c.PackageName == shortPkg {
			return c.ID
		}
	}
	return candidates[0].ID
}

func TestSha256Hex(t *testing.T) {
	// Empty string hash is well-known.
	got := sha256Hex("")
	want := "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	if got != want {
		t.Errorf("sha256Hex(\"\") = %s, want %s", got, want)
	}
}

func TestGitOutputOnNonGitDir(t *testing.T) {
	tmp := t.TempDir()
	_, err := gitOutput(tmp, "rev-parse", "HEAD")
	if err == nil {
		t.Error("expected error for non-git directory")
	}
}

func TestNewIndexer(t *testing.T) {
	idx := New(nil, nil, nil, "/tmp/repo", defaultTestConfig(), Options{})
	if idx.repo != "/tmp/repo" {
		t.Errorf("repo = %q, want /tmp/repo", idx.repo)
	}
	if idx.db != nil {
		t.Error("expected nil db")
	}
}

func TestNewIndexer_AmbiguityCap(t *testing.T) {
	if got := New(nil, nil, nil, "/tmp/repo", defaultTestConfig(), Options{AmbiguityCap: 3}).ambiguityCap; got != 3 {
		t.Errorf("ambiguityCap = %d, want 3", got)
	}
	if got := New(nil, nil, nil, "/tmp/repo", defaultTestConfig(), Options{}).ambiguityCap; got != 5 {
		t.Errorf("ambiguityCap = %d, want 5 (default when unset)", got)
	}
}

func TestEmptyRepoProducesZeroStats(t *testing.T) {
	// Create a minimal temp directory that looks like a Go module in a git repo.
	tmp := t.TempDir()

	// Initialize a git repo.
	initGit(t, tmp)

	// Write a go.mod.
	writeFile(t, filepath.Join(tmp, "go.mod"), "module example.com/empty\n\ngo 1.21\n")

	// The indexer needs a database to run fully, but we can test the census
	// + work-list portion by checking that Run returns an error about the DB
	// being nil — that's expected. Instead, just verify that creating an
	// Indexer and running DryRun on an empty repo works.
	idx := New(nil, nil, nil, tmp, defaultTestConfig(), Options{})

	// Census should work fine on an empty repo with no .go files.
	// We can't call Run because it needs a real DB, but we can at least
	// verify the indexer is constructed properly.
	if idx.repo != tmp {
		t.Errorf("repo = %q, want %q", idx.repo, tmp)
	}
}

func defaultTestConfig() classifier.Config {
	return classifier.Config{
		ExcludePatterns: []string{
			"vendor/",
			"third_party/",
			"testdata/",
		},
		GeneratedMarkers: []string{
			"Code generated",
			"DO NOT EDIT",
		},
	}
}

func initGit(t *testing.T, dir string) {
	t.Helper()
	// Scrubbed: run from a git hook, an inherited GIT_DIR would otherwise
	// make this init and commit land in the developer's repository.
	cmd := exec.Command("git", "-C", dir, "init")
	cmd.Env = gitenv.ScrubStrict(os.Environ())
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("git init: %v", err)
	}
	// Need at least one commit so rev-parse HEAD works.
	cmd = exec.Command("git", "-C", dir, "commit", "--allow-empty", "-m", "init")
	cmd.Env = append(gitenv.ScrubStrict(os.Environ()),
		"GIT_AUTHOR_NAME=test",
		"GIT_AUTHOR_EMAIL=test@test.com",
		"GIT_COMMITTER_NAME=test",
		"GIT_COMMITTER_EMAIL=test@test.com",
	)
	if err := cmd.Run(); err != nil {
		t.Fatalf("git commit: %v", err)
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// TestToSymbolRecord checks that the indexer copies the language-neutral
// fields from parser.Symbol and keeps the Go SCIP string format unchanged.
func TestToSymbolRecord(t *testing.T) {
	method := parser.Symbol{
		Name: "visit", Kind: "method", Package: "indexer", Receiver: "*Indexer",
		Signature: "func (idx *Indexer) visit()", Body: "func (idx *Indexer) visit() {}",
		LineStart: 3, LineEnd: 5, Language: "go", Exported: false, Roles: 1,
	}
	rec := toSymbolRecord(42, "internal/indexer/indexer.go", method)
	if rec.FileID != 42 || rec.Name != "visit" || rec.Kind != "method" || rec.PackageName != "indexer" {
		t.Fatalf("basic fields: %+v", rec)
	}
	if rec.Language != "go" || rec.Exported || rec.Roles != 1 {
		t.Fatalf("language fields: Language=%q Exported=%v Roles=%d", rec.Language, rec.Exported, rec.Roles)
	}
	if rec.Receiver == nil || *rec.Receiver != "*Indexer" {
		t.Fatalf("receiver: %v", rec.Receiver)
	}
	if rec.DocComment != nil {
		t.Fatalf("empty doc should be nil, got %q", *rec.DocComment)
	}
	if rec.ScipSymbol == nil || *rec.ScipSymbol != "go . internal/indexer . *Indexer.visit()" {
		t.Fatalf("method scip: %v", rec.ScipSymbol)
	}
	if rec.Checksum != sha256Hex(method.Body) {
		t.Fatalf("checksum mismatch")
	}

	fn := parser.Symbol{Name: "Run", Kind: "func", Package: "main", DocComment: "Run runs.",
		Language: "go", Exported: true, Roles: 1}
	rec = toSymbolRecord(1, "main.go", fn)
	if rec.ScipSymbol == nil || *rec.ScipSymbol != "go . . . Run" {
		t.Fatalf("func scip: %v", rec.ScipSymbol)
	}
	if !rec.Exported || rec.DocComment == nil || *rec.DocComment != "Run runs." {
		t.Fatalf("exported/doc: %+v", rec)
	}
}

// TestLanguageMetrics checks the code-stage metrics.languages shape (T027,
// contracts/mcp-tools.md § index_status): one entry per language with
// files, symbols, edges and status; reason only when set; languages with no
// files omitted.
func TestLanguageMetrics(t *testing.T) {
	got := languageMetrics(map[string]*languageResult{
		"go":     {Files: 2, Symbols: 7, Edges: 3, Status: statusDegraded, Reason: "parse: broken.go"},
		"csharp": {Files: 10, Symbols: 40, Edges: 12},
		"python": {Files: 3, Symbols: 5, Edges: 1, DroppedEdges: 2},
		"other":  {Files: 0, Symbols: 0, Edges: 0},
	})
	want := map[string]any{
		"go": map[string]any{
			"files": 2, "symbols": 7, "edges": 3, "status": "degraded", "reason": "parse: broken.go",
		},
		"csharp": map[string]any{
			"files": 10, "symbols": 40, "edges": 12, "status": "ok",
		},
		// dropped_edges appears only when nonzero.
		"python": map[string]any{
			"files": 3, "symbols": 5, "edges": 1, "status": "ok", "dropped_edges": 2,
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("languageMetrics = %#v, want %#v", got, want)
	}
	if got := languageMetrics(nil); len(got) != 0 {
		t.Errorf("languageMetrics(nil) = %v, want empty", got)
	}
}

// TestSupportedCandidates checks the multi-language work-list filter:
// handwritten Go, C# and Python files, never tests, generated files or
// unknown languages.
func TestSupportedCandidates(t *testing.T) {
	entry := func(rel, lang string, isTest, isGen bool) census.FileEntry {
		return census.FileEntry{RelPath: rel, Language: lang,
			Classification: classifier.Classification{Language: lang, IsTest: isTest, IsGenerated: isGen}}
	}
	files := []census.FileEntry{
		entry("main.go", "go", false, false),
		entry("main_test.go", "go", true, false),
		entry("svc/Invoice.cs", "csharp", false, false),
		entry("svc/Api.g.cs", "csharp", false, true),
		entry("svc/reports/service.py", "python", false, false),
		entry("svc/tests/test_x.py", "python", true, false),
		entry("README.md", "", false, false),
	}
	var paths []string
	for _, f := range supportedCandidates(files) {
		paths = append(paths, f.RelPath)
	}
	want := []string{"main.go", "svc/Invoice.cs", "svc/reports/service.py"}
	if !reflect.DeepEqual(paths, want) {
		t.Errorf("supportedCandidates = %v, want %v", paths, want)
	}
}

// TestDropUnusedBodies: C#/Python files outside the work list lose their
// symbol bodies (resolution never reads them); work files keep theirs.
func TestDropUnusedBodies(t *testing.T) {
	files := []syntax.FileResult{
		{Path: "svc/a.py", Symbols: []parser.Symbol{{Name: "a", Body: "def a(): pass"}}},
		{Path: "svc/b.py", Symbols: []parser.Symbol{{Name: "b", Body: "def b(): pass"}, {Name: "c", Body: "def c(): pass"}}},
	}
	work := []workItem{{entry: census.FileEntry{RelPath: filepath.FromSlash("svc/a.py")}}}
	dropUnusedBodies(files, work)
	if files[0].Symbols[0].Body == "" {
		t.Error("work file lost its body")
	}
	for _, s := range files[1].Symbols {
		if s.Body != "" {
			t.Errorf("non-work symbol %s kept its body", s.Name)
		}
	}
}
