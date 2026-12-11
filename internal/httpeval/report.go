package httpeval

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
	"text/tabwriter"
)

type jsonBucket struct {
	Lo      float64 `json:"lo"`
	Hi      float64 `json:"hi"`
	N       int     `json:"n"`
	Correct int     `json:"correct"`
}

type jsonCase struct {
	Caller  string   `json:"caller"`
	Expect  string   `json:"expect"`
	Choice  string   `json:"choice"`
	Score   *float64 `json:"score"`
	Outcome Outcome  `json:"outcome"`
	Tags    []string `json:"tags"`

	PathState   string `json:"path_state"`
	PathSource  string `json:"path_source"`
	Covered     bool   `json:"covered"`
	NotRuledOut int    `json:"not_ruled_out"`
	// WrongRuleMatch: rules linked the call to another endpoint on a resolved path.
	WrongRuleMatch bool `json:"wrong_rule_match_resolved"`
	// Spec 011: the stored value set's patterns and open reason, and whether
	// the call is in the labelled endpoint's not-fit part.
	PathValues     []string `json:"path_values"`
	PathOpenReason string   `json:"path_open_reason"`
	NotFit         bool     `json:"not_fit"`
	// WrongRuleMatchSeveral: rules linked another endpoint on a several path.
	WrongRuleMatchSeveral bool `json:"wrong_rule_match_several"`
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
	Model            string                     `json:"model"`
	OptionLimit      int                        `json:"option_limit"`
	InputLimitTokens int                        `json:"input_limit_tokens"`
	InputLimitBytes  int                        `json:"input_limit_bytes"`
	NumCtx           int                        `json:"num_ctx"`
	Fitted           int                        `json:"fitted"`
	Refitted         int                        `json:"refitted"`
	TooLarge         int                        `json:"too_large"`
	Capped           int                        `json:"capped"`
	Cases            []jsonCase                 `json:"cases"`
}

type jsonTotals struct {
	Cases               int            `json:"cases"`
	Stale               int            `json:"stale"`
	ShortlistRecall     float64        `json:"shortlist_recall"`
	FilesSkippedChanged int            `json:"files_skipped_changed"`
	FilesSkippedMissing int            `json:"files_skipped_missing"`
	ConfigDropped       int            `json:"config_dropped"`
	URLsStripped        int            `json:"urls_stripped"`
	ExcerptRedactions   int            `json:"excerpt_redactions"`
	Oracle              bool           `json:"oracle"`
	OraclePlaced        int            `json:"oracle_placed"`
	LinkCases           int            `json:"link_cases"`
	Covered             int            `json:"covered"`
	NotRuledOutMedian   int            `json:"not_ruled_out_median"`
	NotRuledOutP90      int            `json:"not_ruled_out_p90"`
	WrongRuleMatches    int            `json:"wrong_rule_match_resolved"`
	ValueSets           bool           `json:"value_sets"`
	PathStates          map[string]int `json:"path_states"`
	OpenReasons         map[string]int `json:"open_reasons"`
	NotFitLinkCases     int            `json:"not_fit_link_cases"`
	WrongRuleSeveral    int            `json:"wrong_rule_match_several"`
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
			Oracle: t.Oracle, OraclePlaced: t.OraclePlaced,
			LinkCases: t.LinkCases, Covered: t.Covered, NotRuledOutMedian: t.NotRuledOutMedian, NotRuledOutP90: t.NotRuledOutP90, WrongRuleMatches: t.WrongRuleMatches,
			ValueSets: t.ValueSets, PathStates: nonNil(t.PathStates), OpenReasons: nonNil(t.OpenReasons), NotFitLinkCases: t.NotFitLinkCases, WrongRuleSeveral: t.WrongRuleMatchesSeveral,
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
			cal = append(cal, jsonBucket(b))
		}
		cases := []jsonCase{}
		for _, c := range d.Cases {
			tags := c.Tags
			if tags == nil {
				tags = []string{}
			}
			vals := c.PathValues
			if vals == nil {
				vals = []string{}
			}
			cases = append(cases, jsonCase{PathValues: vals, PathOpenReason: c.OpenReason, NotFit: c.NotFit, WrongRuleMatchSeveral: c.WrongRuleMatchSeveral, Caller: c.Caller, Expect: c.Expect, Choice: c.Choice, Score: c.Score, Outcome: c.Outcome, Tags: tags,
				PathState: c.PathState, PathSource: c.PathSource, Covered: c.Covered, NotRuledOut: c.NotRuledOut, WrongRuleMatch: c.WrongRuleMatch})
		}
		out.Deciders = append(out.Deciders, jsonDecider{
			Name: d.Name, Available: d.Available, Counts: counts,
			Precision: d.Precision, Recall: d.Recall, ConfidenceKind: d.ConfidenceKind,
			Calibration: cal, CalibrationBelow: d.CalibrationBelow,
			EvidenceValid: d.EvidenceValid, EvidenceTotal: d.EvidenceTotal,
			LatencyP50Ms: d.LatencyP50.Milliseconds(), LatencyP95Ms: d.LatencyP95.Milliseconds(),
			ByTag: byTag,
			Model: d.Settings.Model, OptionLimit: d.Settings.OptionLimit,
			InputLimitTokens: d.Settings.InputTokens, InputLimitBytes: d.Settings.InputBytes, NumCtx: d.Settings.NumCtx,
			Fitted: d.Settings.Fitted, Refitted: d.Settings.Refitted, TooLarge: d.Settings.TooLarge, Capped: d.Settings.Capped,
			Cases: cases,
		})
	}
	return out
}

func nonNil(m map[string]int) map[string]int {
	if m == nil {
		return map[string]int{}
	}
	return m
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
	if t.Oracle {
		pf("Oracle shortlist: %d answers placed in the first %d candidates (shortlist recall is retrieval's own)\n", t.OraclePlaced, OracleSlots)
	}
	if t.LinkCases > 0 {
		pf("Covered: %d of %d link cases  cannot be ruled out per endpoint: median %d, p90 %d\n",
			t.Covered, t.LinkCases, t.NotRuledOutMedian, t.NotRuledOutP90)
		pf("Value sets: %v  path states: %s  open reasons: %s  not fit link cases: %d  wrong rule matches on several: %d\n",
			t.ValueSets, countList(t.PathStates), countList(t.OpenReasons), t.NotFitLinkCases, t.WrongRuleMatchesSeveral)
	}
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
		if st := d.Settings; st.Model != "" {
			var parts []string
			if st.OptionLimit > 0 {
				parts = append(parts, fmt.Sprintf("options %d", st.OptionLimit))
			}
			if st.InputTokens > 0 {
				parts = append(parts, fmt.Sprintf("input %d tokens", st.InputTokens))
			}
			if st.InputBytes > 0 {
				parts = append(parts, fmt.Sprintf("%d bytes", st.InputBytes))
			}
			if st.NumCtx > 0 {
				parts = append(parts, fmt.Sprintf("num_ctx %d", st.NumCtx))
			}
			fmt.Fprintf(tw, "  model\t%s%s\n", st.Model, parenthesized(parts))
			if st.Fitted+st.Refitted+st.TooLarge+st.Capped > 0 {
				fmt.Fprintf(tw, "  fitted\t%d of %d; refitted %d; too large %d; capped %d\n",
					st.Fitted, st.Asked, st.Refitted, st.TooLarge, st.Capped)
			}
		}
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

// parenthesized is " (a, b)" for parts, or "" when there are none.
func parenthesized(parts []string) string {
	if len(parts) == 0 {
		return ""
	}
	return " (" + strings.Join(parts, ", ") + ")"
}

// countList is "a=1 b=2" in key order, "none" for an empty map.
func countList(m map[string]int) string {
	if len(m) == 0 {
		return "none"
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = fmt.Sprintf("%s=%d", k, m[k])
	}
	return strings.Join(parts, " ")
}
