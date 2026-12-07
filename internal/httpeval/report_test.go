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
		Totals:    Totals{Cases: 2, ShortlistRecall: 1},
		Deciders: []DeciderScore{
			{Name: "rules", Available: true, ConfidenceKind: "none",
				Counts: map[Outcome]int{CorrectLink: 1}, ByTag: map[string]map[Outcome]int{"lookalike": {CorrectLink: 1}},
				LatencyP50: 1500 * time.Millisecond},
			{Name: "qwen", Available: false, ConfidenceKind: "self_reported"},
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
	ds := m["deciders"].([]any)
	if len(ds) != 2 {
		t.Fatalf("deciders %d", len(ds))
	}
	for _, d := range ds {
		dm := d.(map[string]any)
		want(dm, "name", "available", "counts", "precision", "recall", "confidence_kind", "calibration",
			"calibration_below", "evidence_valid", "evidence_total", "latency_p50_ms", "latency_p95_ms", "by_tag")
		want(dm["counts"].(map[string]any), "correct_link", "wrong_link", "missed", "false_link", "correct_none", "error")
		if c, ok := dm["calibration"].([]any); !ok || len(c) != 0 {
			t.Errorf("calibration = %v, want []", dm["calibration"])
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
