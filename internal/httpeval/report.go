package httpeval

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"text/tabwriter"
)

type jsonBucket struct {
	Lo      float64 `json:"lo"`
	Hi      float64 `json:"hi"`
	N       int     `json:"n"`
	Correct int     `json:"correct"`
}

type jsonDecider struct {
	Name             string                     `json:"name"`
	Available        bool                       `json:"available"`
	Counts           map[Outcome]int            `json:"counts"`
	Precision        float64                    `json:"precision"`
	Recall           float64                    `json:"recall"`
	ConfidenceKind   string                     `json:"confidence_kind"`
	Calibration      []jsonBucket               `json:"calibration"`
	CalibrationBelow int                        `json:"calibration_below"`
	EvidenceValid    int                        `json:"evidence_valid"`
	EvidenceTotal    int                        `json:"evidence_total"`
	LatencyP50Ms     int64                      `json:"latency_p50_ms"`
	LatencyP95Ms     int64                      `json:"latency_p95_ms"`
	ByTag            map[string]map[Outcome]int `json:"by_tag"`
}

type jsonTotals struct {
	Cases               int     `json:"cases"`
	Stale               int     `json:"stale"`
	ShortlistRecall     float64 `json:"shortlist_recall"`
	FilesSkippedChanged int     `json:"files_skipped_changed"`
	FilesSkippedMissing int     `json:"files_skipped_missing"`
	ConfigDropped       int     `json:"config_dropped"`
	URLsStripped        int     `json:"urls_stripped"`
	ExcerptRedactions   int     `json:"excerpt_redactions"`
}

type jsonReport struct {
	Workspace string        `json:"workspace"`
	Totals    jsonTotals    `json:"totals"`
	Deciders  []jsonDecider `json:"deciders"`
}

func (r Report) toJSON() jsonReport {
	t := r.Totals
	out := jsonReport{
		Workspace: r.Workspace,
		Totals: jsonTotals{
			Cases: t.Cases, Stale: t.Stale, ShortlistRecall: t.ShortlistRecall,
			FilesSkippedChanged: t.FilesSkippedChanged, FilesSkippedMissing: t.FilesSkippedMissing,
			ConfigDropped: t.ConfigDropped, URLsStripped: t.URLsStripped, ExcerptRedactions: t.ExcerptRedactions,
		},
		Deciders: []jsonDecider{},
	}
	for _, d := range r.Deciders {
		counts := map[Outcome]int{}
		for _, o := range AllOutcomes {
			counts[o] = d.Counts[o]
		}
		byTag := d.ByTag
		if byTag == nil {
			byTag = map[string]map[Outcome]int{}
		}
		cal := []jsonBucket{}
		for _, b := range d.Calibration {
			cal = append(cal, jsonBucket{b.Lo, b.Hi, b.N, b.Correct})
		}
		out.Deciders = append(out.Deciders, jsonDecider{
			Name: d.Name, Available: d.Available, Counts: counts,
			Precision: d.Precision, Recall: d.Recall, ConfidenceKind: d.ConfidenceKind,
			Calibration: cal, CalibrationBelow: d.CalibrationBelow,
			EvidenceValid: d.EvidenceValid, EvidenceTotal: d.EvidenceTotal,
			LatencyP50Ms: d.LatencyP50.Milliseconds(), LatencyP95Ms: d.LatencyP95.Milliseconds(),
			ByTag: byTag,
		})
	}
	return out
}

// WriteJSON writes the report as indented JSON with the contract's keys.
func (r Report) WriteJSON(w io.Writer) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	if err := enc.Encode(r.toJSON()); err != nil {
		return fmt.Errorf("encode report: %w", err)
	}
	return nil
}

// WriteText writes the human-readable report.
func (r Report) WriteText(w io.Writer) error {
	t := r.Totals
	var err error
	pf := func(f string, a ...any) {
		if err == nil {
			_, err = fmt.Fprintf(w, f, a...)
		}
	}
	pf("Workspace: %s\n", r.Workspace)
	pf("Cases: %d (stale: %d)  shortlist recall: %.2f\n", t.Cases, t.Stale, t.ShortlistRecall)
	pf("Files skipped: %d changed, %d missing  config dropped: %d  URLs stripped: %d  excerpt redactions: %d\n",
		t.FilesSkippedChanged, t.FilesSkippedMissing, t.ConfigDropped, t.URLsStripped, t.ExcerptRedactions)
	for _, d := range r.Deciders {
		pf("\nDecider: %s", d.Name)
		if !d.Available {
			pf(" (unavailable)\n")
			continue
		}
		pf("\n")
		tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
		for _, o := range AllOutcomes {
			fmt.Fprintf(tw, "  %s\t%d\n", o, d.Counts[o])
		}
		fmt.Fprintf(tw, "  precision\t%.2f\n  recall\t%.2f\n", d.Precision, d.Recall)
		fmt.Fprintf(tw, "  latency p50/p95\t%dms / %dms\n", d.LatencyP50.Milliseconds(), d.LatencyP95.Milliseconds())
		fmt.Fprintf(tw, "  evidence valid\t%d / %d\n", d.EvidenceValid, d.EvidenceTotal)
		fmt.Fprintf(tw, "  confidence\t%s\n", d.ConfidenceKind)
		for _, b := range d.Calibration {
			closer := ")"
			if b.Hi >= 1 {
				closer = "]"
			}
			fmt.Fprintf(tw, "  calibration [%.1f,%.1f%s\t%d correct of %d\n", b.Lo, b.Hi, closer, b.Correct, b.N)
		}
		if d.ConfidenceKind != "none" {
			fmt.Fprintf(tw, "  calibration below 0.5\t%d\n", d.CalibrationBelow)
		}
		if e := tw.Flush(); err == nil {
			err = e
		}
		tags := make([]string, 0, len(d.ByTag))
		for tag := range d.ByTag {
			tags = append(tags, tag)
		}
		sort.Strings(tags)
		for _, tag := range tags {
			pf("  tag %s:", tag)
			for _, o := range AllOutcomes {
				if n := d.ByTag[tag][o]; n > 0 {
					pf(" %s=%d", o, n)
				}
			}
			pf("\n")
		}
	}
	if err != nil {
		return fmt.Errorf("write report: %w", err)
	}
	return nil
}
