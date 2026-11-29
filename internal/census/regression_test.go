package census

import (
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/hman-pro/projectlens/internal/classifier"
	"github.com/hman-pro/projectlens/internal/config"
)

// TestWalk_GoCandidatesUnchangedForThisRepo pins SC-005: with the shipped
// configs/index.yaml, the Go files the census selects as index candidates
// (not test, not generated, not excluded) for ProjectLens itself are exactly
// the files the pre-feature census selected with classifier.DefaultConfig().
func TestWalk_GoCandidatesUnchangedForThisRepo(t *testing.T) {
	repo, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(filepath.Join(repo, "configs", "index.yaml"))
	if err != nil {
		t.Fatalf("load shipped config: %v", err)
	}

	res, err := Walk(repo, classifier.FromIndexConfig(cfg.Index))
	if err != nil {
		t.Fatalf("Walk: %v", err)
	}
	var got []string
	for _, f := range res.Files {
		if f.Language != classifier.LangGo || f.Classification.IsTest || f.Classification.IsGenerated {
			continue
		}
		got = append(got, filepath.ToSlash(f.RelPath))
	}
	sort.Strings(got)

	want := legacyGoCandidates(t, repo)
	if len(want) == 0 {
		t.Fatal("legacy reference found no Go files; wrong repo root?")
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Go candidate set changed:\n only new: %v\n only legacy: %v", diff(got, want), diff(want, got))
	}
}

// legacyGoCandidates is a frozen copy of the pre-feature census + classifier
// rules (substring excludes, path and 512-byte content markers, _test.go).
// Hidden directories are skipped: they hold tooling state such as
// .claude/worktrees checkouts, not repository content, and no tracked Go file
// lives in one (research R8).
func legacyGoCandidates(t *testing.T, repo string) []string {
	t.Helper()
	excludes := []string{"vendor/", "third_party/", "testdata/", "node_modules/"}
	pathMarkers := []string{"_generated.go", "_gen.go", ".pb.go", "_grpc.go", "_string.go", "zz_generated"}
	contentMarkers := []string{"Code generated", "DO NOT EDIT"}

	var out []string
	err := filepath.WalkDir(repo, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != repo && strings.HasPrefix(d.Name(), ".") {
				return fs.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") {
			return nil
		}
		rel, err := filepath.Rel(repo, p)
		if err != nil {
			return err
		}
		for _, e := range excludes {
			if strings.Contains(rel, e) {
				return nil
			}
		}
		if strings.HasSuffix(rel, "_test.go") {
			return nil
		}
		for _, m := range pathMarkers {
			if strings.Contains(rel, m) {
				return nil
			}
		}
		content, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		header := string(content)
		if len(header) > 512 {
			header = header[:512]
		}
		for _, m := range contentMarkers {
			if strings.Contains(header, m) {
				return nil
			}
		}
		out = append(out, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		t.Fatalf("legacy walk: %v", err)
	}
	sort.Strings(out)
	return out
}

func diff(a, b []string) []string {
	in := make(map[string]bool, len(b))
	for _, s := range b {
		in[s] = true
	}
	var out []string
	for _, s := range a {
		if !in[s] {
			out = append(out, s)
		}
	}
	return out
}
