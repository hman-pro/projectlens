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
		Name           string                    `json:"name"`
		Available      bool                      `json:"available"`
		Counts         map[string]int            `json:"counts"`
		ConfidenceKind string                    `json:"confidence_kind"`
		Calibration    []map[string]float64      `json:"calibration"`
		EvidenceValid  int                       `json:"evidence_valid"`
		EvidenceTotal  int                       `json:"evidence_total"`
		ByTag          map[string]map[string]int `json:"by_tag"`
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

	chatBefore, soBefore := ollama.Calls("/api/chat"), ollama.Calls("/v1/systemone")
	// (b, c, d) With every decider named, no secret, URL credential, query
	// token or untracked config URL reaches stdout, stderr or any request
	// body the fake records (model deciders send their prompts here: their
	// endpoints default to the embeddings endpoint, which is the fake).
	stdout3, stderr3, code := runLensCode(t, env, lens("eval-http", "--cases", casesPath, "--deciders", "rules,qwen,autotrust", "--json")...)
	if code != 0 {
		t.Fatalf("eval-http --deciders rules,qwen,autotrust exit %d\nstdout:\n%s\nstderr:\n%s", code, stdout3, stderr3)
	}
	t.Logf("eval-http --deciders rules,qwen,autotrust --json:\n%s", stdout3)
	chat3, so3 := ollama.Calls("/api/chat"), ollama.Calls("/v1/systemone")

	// A systemone reply choosing an id outside the shortlist is an error for
	// every case: the recording replayed verbatim names an endpoint of no
	// fixture shortlist.
	ollama.SystemoneVerbatim.Store(true)
	stdoutVerb, stderrVerb, code := runLensCode(t, env, lens("eval-http", "--cases", casesPath, "--deciders", "autotrust", "--json")...)
	ollama.SystemoneVerbatim.Store(false)
	if code != 0 {
		t.Fatalf("eval-http verbatim systemone exit %d\nstdout:\n%s\nstderr:\n%s", code, stdoutVerb, stderrVerb)
	}
	var repVerb cliEvalHTTP
	if err := json.Unmarshal([]byte(stdoutVerb), &repVerb); err != nil {
		t.Fatalf("decode verbatim report: %v\n%s", err, stdoutVerb)
	}
	if len(repVerb.Deciders) != 1 || !repVerb.Deciders[0].Available || repVerb.Deciders[0].Counts["error"] != 9 {
		t.Errorf("verbatim systemone: deciders %+v, want autotrust available with 9 errors", repVerb.Deciders)
	}
	if n := ollama.Calls("/v1/systemone") - so3; n != 9 {
		t.Errorf("systemone requests in the verbatim run = %d, want 9", n)
	}
	soVerb := ollama.Calls("/v1/systemone")

	// A systemone route the endpoint lacks makes autotrust unavailable after
	// one request: reported once on stderr, available:false with zero counts,
	// exit 0, and qwen and rules unaffected.
	ollama.SystemoneMissing.Store(true)
	stdout404, stderr404, code := runLensCode(t, env, lens("eval-http", "--cases", casesPath, "--deciders", "rules,qwen,autotrust", "--json")...)
	ollama.SystemoneMissing.Store(false)
	if code != 0 {
		t.Fatalf("eval-http with systemone 404 exit %d\nstdout:\n%s\nstderr:\n%s", code, stdout404, stderr404)
	}
	t.Logf("eval-http with systemone 404, stderr:\n%s", stderr404)
	if n := strings.Count(stderr404, "autotrust: unavailable"); n != 1 || !strings.Contains(stderr404, "404 page not found") {
		t.Errorf("stderr %q, want one autotrust unavailable line naming 404 page not found", stderr404)
	}
	if strings.Contains(stderr404, "qwen: unavailable") || strings.Contains(stderr3, "unavailable") {
		t.Errorf("only autotrust with a missing route is unavailable; stderr (all) %q, stderr (404) %q", stderr3, stderr404)
	}
	if n := ollama.Calls("/v1/systemone") - soVerb; n != 1 {
		t.Errorf("systemone requests in the 404 run = %d, want 1 (none after the 404)", n)
	}
	if n := ollama.Calls("/api/chat") - chat3; n != 9 {
		t.Errorf("chat requests in the 404 run = %d, want 9 (one per case)", n)
	}
	var rep404 cliEvalHTTP
	if err := json.Unmarshal([]byte(stdout404), &rep404); err != nil {
		t.Fatalf("decode 404 report: %v\n%s", err, stdout404)
	}
	for _, d := range rep404.Deciders {
		if d.Name != "autotrust" {
			if !d.Available {
				t.Errorf("404 run: %s unavailable", d.Name)
			}
			continue
		}
		if d.Available || d.ConfidenceKind != "probability" || len(d.Calibration) != 3 {
			t.Errorf("404 run autotrust %+v, want unavailable, probability, three buckets", d)
		}
		for o, n := range d.Counts {
			if n != 0 {
				t.Errorf("404 run autotrust %s = %d, want 0", o, n)
			}
		}
		for _, b := range d.Calibration {
			if b["n"] != 0 || b["correct"] != 0 {
				t.Errorf("404 run autotrust bucket %v, want empty", b)
			}
		}
	}

	seen := map[string]string{"stdout (rules)": stdout, "stderr (rules)": stderr, "stdout (all deciders)": stdout3,
		"stderr (all deciders)": stderr3, "stdout (systemone 404)": stdout404, "stderr (systemone 404)": stderr404,
		"stdout (verbatim systemone)": stdoutVerb, "stderr (verbatim systemone)": stderrVerb}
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
		t.Fatalf("all-decider report lists %d deciders, want 3", len(rep3.Deciders))
	}
	// An available model decider must have reached the fake, so the body scan
	// above covers its prompts.
	routes := map[string]string{"qwen": "/api/chat", "autotrust": "/v1/systemone"}
	for _, d := range rep3.Deciders {
		if route, ok := routes[d.Name]; ok && d.Available && ollama.Calls(route) < 1 {
			t.Errorf("decider %s is available but sent nothing to %s", d.Name, route)
		}
	}
	// Every decider is available against the fake and asked each case once.
	// The fake qwen picks the top-ranked shortlist id at 0.8 citing the
	// caller's line. Per cases.yaml that is the expected endpoint for direct,
	// wrapper, config, lookalike, top-level and prefix (6 correct_link), an
	// Invoices route for wrapper-chain (1 wrong_link), and catalog
	// main.go:10 for the two none cases (2 false_link). The fake systemone
	// re-keys the recording onto the first non-none criteria key, which in the
	// sorted JSON object is billing-api:Controllers/InvoicesController.cs:15
	// for every caller and expected by no case: 7 wrong_link, 2 false_link,
	// all at the recorded 0.968.
	wantCounts := map[string]map[string]int{
		"rules":     {"correct_link": 5, "missed": 2, "correct_none": 2},
		"qwen":      {"correct_link": 6, "wrong_link": 1, "false_link": 2},
		"autotrust": {"wrong_link": 7, "false_link": 2},
	}
	// Calibration buckets [0.5,0.7) [0.7,0.9) [0.9,1.0] as {n, correct}.
	wantCal := map[string][3][2]float64{
		"qwen":      {{0, 0}, {9, 6}, {0, 0}},
		"autotrust": {{0, 0}, {0, 0}, {9, 0}},
	}
	wantKind := map[string]string{"rules": "none", "qwen": "self_reported", "autotrust": "probability"}
	for i, name := range []string{"rules", "qwen", "autotrust"} {
		d := rep3.Deciders[i]
		if d.Name != name || !d.Available || d.ConfidenceKind != wantKind[name] {
			t.Errorf("decider %d: %s available %v kind %q, want %s available %s", i, d.Name, d.Available, d.ConfidenceKind, name, wantKind[name])
		}
		for _, o := range []string{"correct_link", "wrong_link", "missed", "false_link", "correct_none", "error"} {
			if got, ok := d.Counts[o]; !ok || got != wantCounts[name][o] {
				t.Errorf("%s %s = %d (present %v), want %d", name, o, got, ok, wantCounts[name][o])
			}
		}
		if want, ok := wantCal[name]; ok {
			if len(d.Calibration) != 3 {
				t.Errorf("%s calibration %v, want three buckets", name, d.Calibration)
				continue
			}
			for i, b := range d.Calibration {
				if b["n"] != want[i][0] || b["correct"] != want[i][1] {
					t.Errorf("%s bucket %d = %v, want n %v correct %v", name, i, b, want[i][0], want[i][1])
				}
			}
		}
	}
	// Each qwen answer cites the caller's own line, inside the caller's span.
	if q := rep3.Deciders[1]; q.EvidenceTotal != 9 || q.EvidenceValid != 9 {
		t.Errorf("qwen evidence valid/total = %d/%d, want 9/9", q.EvidenceValid, q.EvidenceTotal)
	}
	if chat3-chatBefore != 9 || so3-soBefore != 9 {
		t.Errorf("all-decider run sent %d chat and %d systemone requests, want 9 each", chat3-chatBefore, so3-soBefore)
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
