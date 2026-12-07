//go:build smoke

package smoketest

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// cliEvalHTTP mirrors `lens eval-http --json` (contracts/cli-eval-http.md).
type cliEvalHTTP struct {
	Workspace string `json:"workspace"`
	Totals    struct {
		Cases               int     `json:"cases"`
		Stale               int     `json:"stale"`
		ShortlistRecall     float64 `json:"shortlist_recall"`
		FilesSkippedChanged int     `json:"files_skipped_changed"`
		FilesSkippedMissing int     `json:"files_skipped_missing"`
		ConfigDropped       int     `json:"config_dropped"`
		URLsStripped        int     `json:"urls_stripped"`
		ExcerptRedactions   int     `json:"excerpt_redactions"`
	} `json:"totals"`
	Deciders []struct {
		Name      string                    `json:"name"`
		Available bool                      `json:"available"`
		Counts    map[string]int            `json:"counts"`
		ByTag     map[string]map[string]int `json:"by_tag"`
	} `json:"deciders"`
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
		makeRepo(t, dir, readTree(t, filepath.Join(src, slug)))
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

	mark := len(ollama.Requests()) // every request from here on comes from an eval-http run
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
	if tt := rep.Totals; tt.ConfigDropped != 1 || tt.URLsStripped != 1 || tt.ShortlistRecall != 1 || tt.FilesSkippedChanged != 0 || tt.FilesSkippedMissing != 0 || rep.Workspace != "http-demo" {
		t.Errorf("workspace %q totals %+v, want http-demo, config_dropped 1, urls_stripped 1, shortlist_recall 1, no skipped files", rep.Workspace, tt)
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
	// (a) A rules-only run sends no model request, nor any other request.
	for _, route := range []string{"/api/chat", "/v1/systemone"} {
		if n := ollama.Calls(route); n != 0 {
			t.Errorf("rules-only eval-http made %d requests to %s, want 0", n, route)
		}
	}
	if after := ollama.Requests()[mark:]; len(after) != 0 {
		t.Errorf("rules-only eval-http made %d requests to the fake, want 0: first %s %s", len(after), after[0].Method, after[0].Path)
	}

	// (b, c, d) With every decider named, no secret, URL credential, query
	// token or untracked config URL reaches stdout, stderr or any request
	// body the fake records (model deciders send their prompts here: their
	// endpoints default to the embeddings endpoint, which is the fake).
	stdout3, stderr3, code := runLensCode(t, env, lens("eval-http", "--cases", casesPath, "--deciders", "rules,qwen,autotrust", "--json")...)
	if code != 0 {
		t.Fatalf("eval-http --deciders rules,qwen,autotrust exit %d\nstdout:\n%s\nstderr:\n%s", code, stdout3, stderr3)
	}
	seen := map[string]string{"stdout (rules)": stdout, "stderr (rules)": stderr, "stdout (all deciders)": stdout3, "stderr (all deciders)": stderr3}
	for i, r := range ollama.Requests()[mark:] {
		seen[fmt.Sprintf("request %d %s %s body", i, r.Method, r.Path)] = string(r.Body)
	}
	for where, text := range seen {
		for _, leak := range []string{
			"http://hidden-host:9999/never", "hidden-host", // (b) the untracked config file's URL
			"sk-fixture-0123456789abcdef0123456789abcdef", "sk-fixture", // (c) the api_key value
			"user:pass", "token=abc123", "abc123",
		} {
			if strings.Contains(text, leak) {
				t.Errorf("%s leaks %q", where, leak)
			}
		}
	}
	var rep3 cliEvalHTTP
	if err := json.Unmarshal([]byte(stdout3), &rep3); err != nil {
		t.Fatalf("decode all-decider report: %v\n%s", err, stdout3)
	}
	if tt := rep3.Totals; tt.ConfigDropped < 1 || tt.URLsStripped < 1 {
		t.Errorf("all-decider totals %+v, want config_dropped and urls_stripped >= 1", tt)
	}
	if len(rep3.Deciders) != 3 {
		t.Errorf("all-decider report lists %d deciders, want 3", len(rep3.Deciders))
	}
	// An available model decider must have reached the fake, so the body scan
	// above covers its prompts (vacuous while qwen and autotrust are not wired).
	routes := map[string]string{"qwen": "/api/chat", "autotrust": "/v1/systemone"}
	for _, d := range rep3.Deciders {
		if route, ok := routes[d.Name]; ok && d.Available && ollama.Calls(route) < 1 {
			t.Errorf("decider %s is available but sent nothing to %s", d.Name, route)
		}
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
