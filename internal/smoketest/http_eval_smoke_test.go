//go:build smoke

package smoketest

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// cliEvalHTTP mirrors `lens eval-http --json` (contracts/cli-eval-http.md).
type cliEvalHTTP struct {
	Workspace string `json:"workspace"`
	Totals    struct {
		Cases int `json:"cases"`
		Stale int `json:"stale"`
	} `json:"totals"`
	Deciders []struct {
		Name      string                    `json:"name"`
		Available bool                      `json:"available"`
		Counts    map[string]int            `json:"counts"`
		ByTag     map[string]map[string]int `json:"by_tag"`
	} `json:"deciders"`
}

// copyTree copies the files under src into dst.
func copyTree(t *testing.T, src, dst string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		files[filepath.ToSlash(rel)] = string(b)
		return nil
	})
	if err != nil {
		t.Fatalf("copy %s: %v", src, err)
	}
	return files
}

// TestSmoke_HTTPEval indexes the HTTP fixture workspace and checks the rules
// decider's outcome for every labelled case (testdata/http-workspace/README.md).
func TestSmoke_HTTPEval(t *testing.T) {
	ollama := NewFakeOllama(1024)
	defer ollama.Close()
	db := freshDatabase(t)

	src := filepath.Join(repoRoot(t), "testdata", "http-workspace")
	root := t.TempDir()
	var repos []any
	for _, slug := range []string{"catalog-api", "billing-api", "storefront"} {
		dir := filepath.Join(root, slug)
		makeRepo(t, dir, copyTree(t, filepath.Join(src, slug), dir))
		repos = append(repos, map[string]any{"slug": slug, "path": dir})
	}
	// An untracked config file is never read.
	hidden := filepath.Join(root, "storefront", "untracked.yaml")
	if err := os.WriteFile(hidden, []byte("hidden:\n  url: http://hidden-host:9999/never\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := writeConfig(t, ollama.URL)
	reg := writeRegistry(t, t.TempDir(), map[string]any{
		"workspaces": []any{map[string]any{"slug": "http-demo", "config_path": cfg, "repos": repos}},
	})
	env := smokeEnv(ollama.URL, db, reg)
	lens := func(args ...string) []string { return append(args, "--registry", reg, "--db", db) }

	runLens(t, env, lens("migrate")...)
	out := runLens(t, env, lens("index-all")...)
	for slug, l := range indexLines(out) {
		if l != "succeeded" {
			t.Errorf("index-all %s: %q, want succeeded", slug, l)
		}
	}
	embedBefore := ollama.EmbedCalls()

	outside := t.TempDir()
	casesPath := filepath.Join(outside, "cases.yaml")
	cases, err := os.ReadFile(filepath.Join(src, "cases.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(casesPath, cases, 0o644); err != nil {
		t.Fatal(err)
	}

	stdout, stderr, code := runLensCode(t, env, lens("eval-http", "--cases", casesPath, "--json")...)
	if code != 0 {
		t.Fatalf("eval-http exit %d\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}
	t.Logf("eval-http --json:\n%s", stdout)
	for _, leak := range []string{"hidden-host", "9999", "sk-fixture", "abc123", "user:pass"} {
		if strings.Contains(stdout+stderr, leak) {
			t.Errorf("output leaks %q", leak)
		}
	}
	var rep cliEvalHTTP
	if err := json.Unmarshal([]byte(stdout), &rep); err != nil {
		t.Fatalf("decode: %v\n%s", err, stdout)
	}
	if rep.Totals.Cases != 9 || rep.Totals.Stale != 0 {
		t.Errorf("totals cases=%d stale=%d, want 9 and 0", rep.Totals.Cases, rep.Totals.Stale)
	}
	if len(rep.Deciders) != 1 || rep.Deciders[0].Name != "rules" || !rep.Deciders[0].Available {
		t.Fatalf("deciders %+v, want only rules", rep.Deciders)
	}
	want := map[string]string{
		"direct": "correct_link", "config": "correct_link", "wrapper": "correct_link",
		"top-level": "correct_link", "lookalike": "correct_link",
		"external": "correct_none", "missing-config": "correct_none",
		"wrapper-chain": "missed", "prefix": "missed",
	}
	for tag, outcome := range want {
		if got := rep.Deciders[0].ByTag[tag]; got[outcome] != 1 || len(got) != 1 {
			t.Errorf("tag %s: %v, want exactly one %s", tag, got, outcome)
		}
	}
	if n := ollama.EmbedCalls(); n != embedBefore {
		t.Errorf("eval-http made %d embedding calls, want 0 (rules only)", n-embedBefore)
	}

	// An empty expect is an invalid cases file: exit 1, naming the caller.
	bad := filepath.Join(outside, "bad.yaml")
	badBody := "cases:\n  - caller: storefront:shop/catalog_client.py:13\n    expect:\n"
	if err := os.WriteFile(bad, []byte(badBody), 0o644); err != nil {
		t.Fatal(err)
	}
	_, stderr, code = runLensCode(t, env, lens("eval-http", "--cases", bad)...)
	if code != 1 || !strings.Contains(stderr, "storefront:shop/catalog_client.py:13") {
		t.Errorf("empty expect: exit %d, stderr %q, want exit 1 naming the caller", code, stderr)
	}

	// An unknown decider is an error listing the valid names.
	_, stderr, code = runLensCode(t, env, lens("eval-http", "--cases", casesPath, "--deciders", "gpt")...)
	if code != 1 || !strings.Contains(stderr, "rules, qwen, autotrust") {
		t.Errorf("unknown decider: exit %d, stderr %q, want exit 1 listing valid names", code, stderr)
	}
}
