package httpeval

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func sampleReport() Report {
	return Report{
		Workspace: "http-demo",
		Totals: Totals{Cases: 2, Stale: 3, ShortlistRecall: 0.5, FilesSkippedChanged: 4,
			FilesSkippedMissing: 5, ConfigDropped: 6, URLsStripped: 7, ExcerptRedactions: 8},
		Deciders: []DeciderScore{
			{Name: "rules", Available: true, ConfidenceKind: "none",
				Counts: map[Outcome]int{CorrectLink: 1}, ByTag: map[string]map[Outcome]int{"lookalike": {CorrectLink: 1}},
				LatencyP50: 1500 * time.Millisecond},
			{Name: "qwen", Available: false, ConfidenceKind: "self_reported",
				Calibration: []Bucket{{Lo: 0.5, Hi: 0.7}, {Lo: 0.7, Hi: 0.9}, {Lo: 0.9, Hi: 1}}},
		},
	}
}

func keys(m map[string]any) []string {
	var k []string
	for x := range m {
		k = append(k, x)
	}
	return k
}

func TestReportJSONKeys(t *testing.T) {
	var buf bytes.Buffer
	if err := sampleReport().WriteJSON(&buf); err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(buf.Bytes(), &m); err != nil {
		t.Fatal(err)
	}
	want := func(got map[string]any, ks ...string) {
		t.Helper()
		if len(got) != len(ks) {
			t.Errorf("keys %v, want %v", keys(got), ks)
		}
		for _, k := range ks {
			if _, ok := got[k]; !ok {
				t.Errorf("missing key %q in %v", k, keys(got))
			}
		}
	}
	want(m, "workspace", "totals", "deciders")
	want(m["totals"].(map[string]any), "cases", "stale", "shortlist_recall", "files_skipped_changed",
		"files_skipped_missing", "config_dropped", "urls_stripped", "excerpt_redactions", "oracle", "oracle_placed",
		"link_cases", "covered", "not_ruled_out_median", "not_ruled_out_p90", "wrong_rule_match_resolved",
		"value_sets", "path_states", "open_reasons", "not_fit_link_cases", "wrong_rule_match_several")
	for k, v := range map[string]float64{"cases": 2, "stale": 3, "shortlist_recall": 0.5, "files_skipped_changed": 4,
		"files_skipped_missing": 5, "config_dropped": 6, "urls_stripped": 7, "excerpt_redactions": 8, "oracle_placed": 0} {
		if got := m["totals"].(map[string]any)[k]; got != v {
			t.Errorf("totals.%s = %v, want %v", k, got, v)
		}
	}
	if got := m["totals"].(map[string]any)["oracle"]; got != false {
		t.Errorf("totals.oracle = %v, want false", got)
	}
	ds := m["deciders"].([]any)
	if len(ds) != 2 {
		t.Fatalf("deciders %d", len(ds))
	}
	for _, d := range ds {
		dm := d.(map[string]any)
		want(dm, "name", "available", "counts", "precision", "recall", "confidence_kind", "calibration",
			"calibration_below", "evidence_valid", "evidence_total", "latency_p50_ms", "latency_p95_ms", "by_tag",
			"model", "option_limit", "input_limit_tokens", "input_limit_bytes", "num_ctx",
			"fitted", "refitted", "too_large", "capped", "cases")
		want(dm["counts"].(map[string]any), "correct_link", "wrong_link", "missed", "false_link", "correct_none", "error")
		wantCal := 0
		if dm["confidence_kind"] != "none" {
			wantCal = 3
		}
		if c, ok := dm["calibration"].([]any); !ok || len(c) != wantCal {
			t.Errorf("calibration = %v, want %d buckets", dm["calibration"], wantCal)
		}
		if _, ok := dm["by_tag"].(map[string]any); !ok {
			t.Errorf("by_tag = %v, want object", dm["by_tag"])
		}
	}
	if ds[0].(map[string]any)["latency_p50_ms"].(float64) != 1500 {
		t.Errorf("latency ms")
	}
	if ds[1].(map[string]any)["available"] != false {
		t.Errorf("unavailable shape")
	}
}

func TestReportJSONCalibrationKeys(t *testing.T) {
	r := Report{Deciders: []DeciderScore{{Name: "a", Available: true, ConfidenceKind: "probability",
		Calibration: []Bucket{{0.5, 0.7, 1, 1}, {0.7, 0.9, 0, 0}, {0.9, 1, 0, 0}}}}}
	var buf bytes.Buffer
	if err := r.WriteJSON(&buf); err != nil {
		t.Fatal(err)
	}
	var m struct {
		Deciders []struct {
			Calibration []map[string]any `json:"calibration"`
		} `json:"deciders"`
	}
	if err := json.Unmarshal(buf.Bytes(), &m); err != nil {
		t.Fatal(err)
	}
	c := m.Deciders[0].Calibration
	if len(c) != 3 || len(c[0]) != 4 {
		t.Fatalf("calibration %v", c)
	}
	for _, k := range []string{"lo", "hi", "n", "correct"} {
		if _, ok := c[0][k]; !ok {
			t.Errorf("missing %q", k)
		}
	}
}

func TestReportWriteText(t *testing.T) {
	var buf bytes.Buffer
	if err := sampleReport().WriteText(&buf); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, s := range []string{"http-demo", "rules", "qwen", "unavailable", "correct_link", "lookalike"} {
		if !strings.Contains(out, s) {
			t.Errorf("text missing %q:\n%s", s, out)
		}
	}
}

func settingsReport() Report {
	return Report{Workspace: "w", Deciders: []DeciderScore{
		{Name: "rules", Available: true, ConfidenceKind: "none"},
		{Name: "autotrust", Available: true, ConfidenceKind: "probability", Settings: DeciderSettings{
			Model: "nimble:9b", OptionLimit: 16, InputTokens: 8192, InputBytes: 65536, NumCtx: 0,
			Asked: 10, Fitted: 3, Refitted: 1, TooLarge: 2, Capped: 4}},
		{Name: "qwen", Available: true, ConfidenceKind: "self_reported", Settings: DeciderSettings{
			Model: "qwen3-coder:30b", NumCtx: 32768, Asked: 5}},
	}}
}

func TestReportJSONSettings(t *testing.T) {
	var buf bytes.Buffer
	if err := settingsReport().WriteJSON(&buf); err != nil {
		t.Fatal(err)
	}
	var m struct {
		Deciders []map[string]any `json:"deciders"`
	}
	if err := json.Unmarshal(buf.Bytes(), &m); err != nil {
		t.Fatal(err)
	}
	want := []map[string]any{
		{"model": "", "option_limit": 0.0, "input_limit_tokens": 0.0, "input_limit_bytes": 0.0, "num_ctx": 0.0,
			"fitted": 0.0, "refitted": 0.0, "too_large": 0.0, "capped": 0.0},
		{"model": "nimble:9b", "option_limit": 16.0, "input_limit_tokens": 8192.0, "input_limit_bytes": 65536.0, "num_ctx": 0.0,
			"fitted": 3.0, "refitted": 1.0, "too_large": 2.0, "capped": 4.0},
		{"model": "qwen3-coder:30b", "option_limit": 0.0, "input_limit_tokens": 0.0, "input_limit_bytes": 0.0, "num_ctx": 32768.0,
			"fitted": 0.0, "refitted": 0.0, "too_large": 0.0, "capped": 0.0},
	}
	for i, w := range want {
		for k, v := range w {
			if got := m.Deciders[i][k]; got != v {
				t.Errorf("decider %d %s = %v, want %v", i, k, got, v)
			}
		}
	}
}

func TestReportTextSettings(t *testing.T) {
	var buf bytes.Buffer
	if err := settingsReport().WriteText(&buf); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	if !strings.Contains(out, "nimble:9b (options") {
		t.Errorf("model line has a wrong gap before the parts:\n%s", out)
	}
	for _, s := range []string{
		"model\tnimble:9b (options 16, input 8192 tokens, 65536 bytes)",
		"fitted\t3 of 10; refitted 1; too large 2; capped 4",
		"model\tqwen3-coder:30b (num_ctx 32768)",
	} {
		// the tabwriter pads with spaces, so compare with whitespace runs collapsed
		if !strings.Contains(squash(out), squash(s)) {
			t.Errorf("text report lacks %q:\n%s", s, out)
		}
	}
	if n := strings.Count(out, "\n  fitted"); n != 1 {
		t.Errorf("fit line printed %d times, want once (only the autotrust counts are non-zero):\n%s", n, out)
	}
	if n := strings.Count(out, "  model"); n != 2 {
		t.Errorf("model lines = %d, want 2 (rules has none):\n%s", n, out)
	}
}

func squash(s string) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(s, "\t", " ")), " ")
}

func TestReportOracleTotals(t *testing.T) {
	r := sampleReport()
	var plain bytes.Buffer
	if err := r.WriteText(&plain); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(plain.String(), "Oracle") {
		t.Errorf("non-oracle text mentions Oracle:\n%s", plain.String())
	}
	r.Totals.Oracle, r.Totals.OraclePlaced = true, 4
	var buf bytes.Buffer
	if err := r.WriteText(&buf); err != nil {
		t.Fatal(err)
	}
	line := "Oracle shortlist: 4 answers placed in the first 15 candidates (shortlist recall is retrieval's own)\n"
	lines := strings.SplitAfter(plain.String(), "\n")
	want := lines[0] + lines[1] + line + strings.Join(lines[2:], "")
	if buf.String() != want {
		t.Errorf("oracle text:\n%s\nwant:\n%s", buf.String(), want)
	}
	var js bytes.Buffer
	if err := r.WriteJSON(&js); err != nil {
		t.Fatal(err)
	}
	var m struct{ Totals map[string]any }
	if err := json.Unmarshal(js.Bytes(), &m); err != nil {
		t.Fatal(err)
	}
	if m.Totals["oracle"] != true || m.Totals["oracle_placed"] != float64(4) {
		t.Errorf("totals %v, want oracle true and oracle_placed 4", m.Totals)
	}
}

func TestReportJSONCases(t *testing.T) {
	sc := 0.95
	r := Report{Workspace: "w", Deciders: []DeciderScore{
		{Name: "autotrust", Available: true, ConfidenceKind: "probability", Cases: []CaseAnswer{
			{Caller: "m:a.go:1", Expect: "n:b.go:2", Choice: "n:b.go:2", Score: &sc, Outcome: CorrectLink, Tags: []string{"x"}},
			{Caller: "m:a.go:3", Expect: "none", Outcome: ErrorOutcome},
		}},
		{Name: "qwen", Available: false, ConfidenceKind: "none"},
	}}
	var buf bytes.Buffer
	if err := r.WriteJSON(&buf); err != nil {
		t.Fatal(err)
	}
	var m struct {
		Deciders []struct {
			Cases []map[string]any `json:"cases"`
		} `json:"deciders"`
	}
	if err := json.Unmarshal(buf.Bytes(), &m); err != nil {
		t.Fatal(err)
	}
	cs := m.Deciders[0].Cases
	if len(cs) != 2 {
		t.Fatalf("cases = %v", cs)
	}
	for _, c := range cs {
		if len(c) != 15 {
			t.Errorf("keys %v", keys(c))
		}
		for _, k := range []string{"caller", "expect", "choice", "score", "outcome", "tags", "path_state", "path_source", "covered", "not_ruled_out", "wrong_rule_match_resolved", "path_values", "path_open_reason", "not_fit", "wrong_rule_match_several"} {
			if _, ok := c[k]; !ok {
				t.Errorf("missing %q", k)
			}
		}
	}
	if cs[0]["score"] != 0.95 || cs[0]["outcome"] != "correct_link" {
		t.Errorf("case 0 = %v", cs[0])
	}
	if v, ok := cs[1]["score"]; !ok || v != nil {
		t.Errorf("score = %v, want null", v)
	}
	if tg, ok := cs[1]["tags"].([]any); !ok || len(tg) != 0 {
		t.Errorf("tags = %v, want []", cs[1]["tags"])
	}
	if !strings.Contains(buf.String(), `"score": null`) {
		t.Errorf("no literal null score")
	}
	if c := m.Deciders[1].Cases; c == nil || len(c) != 0 {
		t.Errorf("unavailable cases = %v, want []", c)
	}
	var txt bytes.Buffer
	if err := r.WriteText(&txt); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(txt.String(), "m:a.go:1") {
		t.Errorf("text prints cases")
	}
}
