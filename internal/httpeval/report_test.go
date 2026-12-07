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
		"files_skipped_missing", "config_dropped", "urls_stripped", "excerpt_redactions")
	for k, v := range map[string]float64{"cases": 2, "stale": 3, "shortlist_recall": 0.5, "files_skipped_changed": 4,
		"files_skipped_missing": 5, "config_dropped": 6, "urls_stripped": 7, "excerpt_redactions": 8} {
		if got := m["totals"].(map[string]any)[k]; got != v {
			t.Errorf("totals.%s = %v, want %v", k, got, v)
		}
	}
	ds := m["deciders"].([]any)
	if len(ds) != 2 {
		t.Fatalf("deciders %d", len(ds))
	}
	for _, d := range ds {
		dm := d.(map[string]any)
		want(dm, "name", "available", "counts", "precision", "recall", "confidence_kind", "calibration",
			"calibration_below", "evidence_valid", "evidence_total", "latency_p50_ms", "latency_p95_ms", "by_tag")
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
