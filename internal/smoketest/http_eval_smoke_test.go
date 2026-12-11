//go:build smoke

package smoketest

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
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
		Oracle              bool    `json:"oracle"`
		OraclePlaced        int     `json:"oracle_placed"`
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
	if rep.Totals.Oracle || rep.Totals.OraclePlaced != 0 {
		t.Errorf("normal run totals oracle=%v placed=%d, want false and 0", rep.Totals.Oracle, rep.Totals.OraclePlaced)
	}
	// --oracle is plumbed end to end: it succeeds, reports itself, and leaves
	// shortlist recall (retrieval's own figure) as in the normal run.
	stdoutO, stderrO, code := runLensCode(t, env, lens("eval-http", "--cases", casesPath, "--oracle", "--json")...)
	if code != 0 {
		t.Fatalf("eval-http --oracle exit %d\nstdout:\n%s\nstderr:\n%s", code, stdoutO, stderrO)
	}
	t.Logf("eval-http --oracle --json:\n%s", stdoutO)
	var repO cliEvalHTTP
	if err := json.Unmarshal([]byte(stdoutO), &repO); err != nil {
		t.Fatalf("decode oracle report: %v\n%s", err, stdoutO)
	}
	if !repO.Totals.Oracle || repO.Totals.ShortlistRecall != rep.Totals.ShortlistRecall {
		t.Errorf("oracle totals %+v, want oracle true and shortlist_recall %v", repO.Totals, rep.Totals.ShortlistRecall)
	}
	// Retrieval lists every answer within the first 15 candidates (recall 1.0),
	// so the oracle places none, and listed cases must get identical questions:
	// the rules decider scores the same as in the normal run.
	if repO.Totals.OraclePlaced != 0 {
		t.Errorf("oracle_placed = %d, want 0 (every answer already in the first 15)", repO.Totals.OraclePlaced)
	}
	if len(repO.Deciders) != 1 || !reflect.DeepEqual(repO.Deciders[0].ByTag, rep.Deciders[0].ByTag) || !reflect.DeepEqual(repO.Deciders[0].Counts, rep.Deciders[0].Counts) {
		t.Errorf("oracle deciders %+v, want the normal run's by_tag and counts %+v", repO.Deciders, rep.Deciders)
	}
	if len(rep.Deciders) != 1 || rep.Deciders[0].Name != "rules" || !rep.Deciders[0].Available {
		t.Fatalf("deciders %+v, want only rules", rep.Deciders)
	}
	// The wrapper call site's path is several (one value bound through the
	// wrapper's parameter, spec 011 FR-010): rules leave it.
	want := map[string]string{
		"direct": "correct_link", "config": "correct_link", "wrapper": "missed",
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
	// The errors are explained once on stderr, by reason, without reply text.
	if want := "autotrust: 9 decision errors: choice is not a listed option (9)\n"; strings.Count(stderrVerb, "decision error") != 1 ||
		!strings.Contains(stderrVerb, want) {
		t.Errorf("verbatim systemone stderr %q, want the one summary line %q", stderrVerb, want)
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
	// wrapper, config, lookalike, top-level, prefix and wrapper-chain (its
	// closed value set ranks the endpoint it reaches first, spec 011 FR-012:
	// 7 correct_link), and catalog main.go:10 for the two none cases (2
	// false_link). The fake systemone
	// re-keys the recording onto the prompt's candidate "1.", the same
	// top-ranked id, so autotrust links the same way, all at the recorded
	// 0.968.
	wantCounts := map[string]map[string]int{
		"rules":     {"correct_link": 4, "missed": 3, "correct_none": 2},
		"qwen":      {"correct_link": 7, "false_link": 2},
		"autotrust": {"correct_link": 7, "false_link": 2},
	}
	// Calibration buckets [0.5,0.7) [0.7,0.9) [0.9,1.0] as {n, correct}.
	wantCal := map[string][3][2]float64{
		"qwen":      {{0, 0}, {9, 7}, {0, 0}},
		"autotrust": {{0, 0}, {0, 0}, {9, 7}},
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
	// A: each fixture case's outcome, per decider, not only the totals. The
	// fake qwen and the re-keyed systemone both link the top-ranked
	// candidate: right for direct, wrapper, config, lookalike, top-level,
	// prefix and wrapper-chain, and catalog main.go:10 for the two none cases
	// (false links).
	wantTag := map[string]string{
		"direct": "correct_link", "config": "correct_link", "wrapper": "correct_link",
		"top-level": "correct_link", "lookalike": "correct_link", "prefix": "correct_link",
		"wrapper-chain": "correct_link", "external": "false_link", "missing-config": "false_link",
	}
	for _, i := range []int{1, 2} {
		d := rep3.Deciders[i]
		for tag, outcome := range wantTag {
			if got := d.ByTag[tag]; got[outcome] != 1 || len(got) != 1 {
				t.Errorf("%s tag %s: %v, want exactly one %s", d.Name, tag, got, outcome)
			}
		}
		if len(d.ByTag) != len(wantTag) {
			t.Errorf("%s by_tag has %d tags, want %d: %v", d.Name, len(d.ByTag), len(wantTag), d.ByTag)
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

	// T028: `eval-http candidates` writes the labelling file from the index,
	// listing every caller, and makes no request of any kind.
	mark = len(ollama.Requests())
	candPath := filepath.Join(outside, "candidates.yaml")
	cOut, cErr, code := runLensCode(t, env, lens("eval-http", "candidates", "--out", candPath)...)
	if code != 0 {
		t.Fatalf("candidates exit %d\nstdout:\n%s\nstderr:\n%s", code, cOut, cErr)
	}
	candBody, err := os.ReadFile(candPath)
	if err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(candPath); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("candidates file mode %v (err %v), want 0600", fi.Mode().Perm(), err)
	}
	expects := map[string]string{} // caller -> expect, from cases.yaml
	caller := ""
	for _, l := range strings.Split(string(cases), "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(l), "- caller: "); ok {
			caller = v
			if !strings.Contains(string(candBody), "- caller: "+v+"\n") {
				t.Errorf("candidates file lacks caller %s:\n%s", v, candBody)
			}
		} else if v, ok := strings.CutPrefix(strings.TrimSpace(l), "expect: "); ok {
			expects[caller] = v
		}
	}
	if len(expects) != 9 {
		t.Fatalf("parsed %d expects from cases.yaml, want 9", len(expects))
	}
	if n := ollama.Requests(); len(n) != mark {
		t.Errorf("candidates made %d requests to the fake, want 0", len(n)-mark)
	}
	for _, leak := range []string{"hidden-host", "9999", "sk-fixture", "abc123", "user:pass"} {
		if strings.Contains(string(candBody)+cOut+cErr, leak) {
			t.Errorf("candidates output leaks %q", leak)
		}
	}
	// Filled in from the README labels, the file runs: nothing stale.
	var filled strings.Builder
	cur := ""
	for _, l := range strings.Split(string(candBody), "\n") {
		if v, ok := strings.CutPrefix(l, "  - caller: "); ok {
			cur = v
		}
		if l == "    expect:" {
			exp, ok := expects[cur]
			if !ok {
				exp = "none" // a caller the fixture does not label
			}
			l = "    expect: " + exp
		}
		filled.WriteString(l + "\n")
	}
	filledPath := filepath.Join(outside, "filled.yaml")
	if err := os.WriteFile(filledPath, []byte(filled.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	fOut, fErr, code := runLensCode(t, env, lens("eval-http", "--cases", filledPath, "--json")...)
	if code != 0 {
		t.Fatalf("eval-http on the filled candidates exit %d\nstdout:\n%s\nstderr:\n%s", code, fOut, fErr)
	}
	var repFilled cliEvalHTTP
	if err := json.Unmarshal([]byte(fOut), &repFilled); err != nil {
		t.Fatalf("decode: %v\n%s", err, fOut)
	}
	if repFilled.Totals.Stale != 0 || repFilled.Totals.Cases != strings.Count(string(candBody), "- caller: ") {
		t.Errorf("filled candidates: stale %d cases %d, want 0 stale and every caller", repFilled.Totals.Stale, repFilled.Totals.Cases)
	}

	// --sample with a seed is reproducible, and records the seed.
	var samples [2]string
	for i := range samples {
		p := filepath.Join(outside, fmt.Sprintf("sample%d.yaml", i))
		if _, e, code := runLensCode(t, env, lens("eval-http", "candidates", "--out", p, "--sample", "3", "--seed", "7")...); code != 0 {
			t.Fatalf("candidates --sample exit %d\nstderr:\n%s", code, e)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		samples[i] = string(b)
	}
	if samples[0] != samples[1] {
		t.Errorf("same seed, different files:\n%s\n---\n%s", samples[0], samples[1])
	}
	if n := strings.Count(samples[0], "- caller: "); n != 3 || !strings.Contains(samples[0], "seed: 7\n") {
		t.Errorf("sample file has %d callers and seed line %v, want 3 and seed: 7:\n%s", n, strings.Contains(samples[0], "seed: 7"), samples[0])
	}

	// An existing file is never overwritten; a path inside a member is
	// refused before anything is created; --seed needs --sample.
	_, e, code := runLensCode(t, env, lens("eval-http", "candidates", "--out", candPath)...)
	if after, _ := os.ReadFile(candPath); code != 1 || !strings.Contains(e, "exists") || string(after) != string(candBody) {
		t.Errorf("existing --out: exit %d stderr %q (file kept: %v), want exit 1 saying it exists", code, e, string(after) == string(candBody))
	}
	inside := filepath.Join(root, "storefront", "candidates.yaml")
	_, e, code = runLensCode(t, env, lens("eval-http", "candidates", "--out", inside)...)
	if _, statErr := os.Stat(inside); code != 1 || !strings.Contains(e, "inside member repository") || statErr == nil {
		t.Errorf("--out inside a member: exit %d stderr %q stat err %v, want exit 1, refused, file not created", code, e, statErr)
	}
	_, e, code = runLensCode(t, env, lens("eval-http", "candidates", "--out", filepath.Join(outside, "seedonly.yaml"), "--seed", "3")...)
	if code != 1 || !strings.Contains(e, "--sample") {
		t.Errorf("--seed without --sample: exit %d stderr %q, want exit 1 naming --sample", code, e)
	}
	if _, statErr := os.Stat(filepath.Join(outside, "seedonly.yaml")); statErr == nil {
		t.Error("a refused --seed run created its output file")
	}
}
