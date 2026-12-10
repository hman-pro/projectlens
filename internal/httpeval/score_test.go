package httpeval

import (
	"errors"
	"math"
	"testing"
	"time"
)

const (
	epA = "billing-api:Controllers/InvoicesController.cs:22"
	epB = "catalog-api:main.go:31"
	cl1 = "storefront:shop/billing_client.py:18"
	cl2 = "storefront:shop/items_client.py:9"
)

func scoreFixture() ScoreInput {
	return ScoreInput{
		Workspace: "http-demo",
		Callers: map[string]CallerInfo{
			cl1: {Shortlist: []string{epA, epB}, Spans: []Span{{File: "shop/billing_client.py", Start: 10, End: 30}, {File: "shop/wrapper.py", Start: 1, End: 10}}},
			cl2: {Shortlist: []string{epB}, Spans: []Span{{File: "shop/items_client.py", Start: 1, End: 20}}},
		},
		Endpoints: map[string]Span{
			epA: {File: "Controllers/InvoicesController.cs", Start: 20, End: 40},
			epB: {File: "main.go", Start: 30, End: 50},
		},
	}
}

func score1(t *testing.T, in ScoreInput, d DeciderInput) DeciderScore {
	t.Helper()
	in.Deciders = []DeciderInput{d}
	r := Score(in)
	if len(r.Deciders) != 1 {
		t.Fatalf("deciders = %d", len(r.Deciders))
	}
	return r.Deciders[0]
}

func TestScoreEachOutcome(t *testing.T) {
	in := scoreFixture()
	// extra callers so each outcome has its own non-stale case
	for _, id := range []string{"c3", "c4", "c5", "c6"} {
		in.Callers["storefront:"+id+":1"] = CallerInfo{}
	}
	in.Cases = []Case{
		{Caller: cl1, Expect: epA},                  // correct_link
		{Caller: cl2, Expect: epA},                  // wrong_link
		{Caller: "storefront:c3:1", Expect: epA},    // missed
		{Caller: "storefront:c4:1", Expect: "none"}, // false_link
		{Caller: "storefront:c5:1", Expect: "none"}, // correct_none
		{Caller: "storefront:c6:1", Expect: epA},    // error
	}
	ans := map[string]Answer{
		cl1:               {Choice: epA},
		cl2:               {Choice: epB},
		"storefront:c3:1": {Choice: "none"},
		"storefront:c4:1": {Choice: epB},
		"storefront:c5:1": {Choice: "none"},
		"storefront:c6:1": {Err: errors.New("boom")},
	}
	s := score1(t, in, DeciderInput{Name: "rules", Available: true, Kind: "none", Answers: ans})
	for o, want := range map[Outcome]int{CorrectLink: 1, WrongLink: 1, Missed: 1, FalseLink: 1, CorrectNone: 1, ErrorOutcome: 1} {
		if s.Counts[o] != want {
			t.Errorf("%s = %d, want %d", o, s.Counts[o], want)
		}
	}
	// precision 1/(1+1+1); recall 1/4 link-expecting cases
	if s.Precision != 1.0/3 || s.Recall != 0.25 {
		t.Errorf("precision %v recall %v", s.Precision, s.Recall)
	}
}

func TestScoreStaleExcluded(t *testing.T) {
	in := scoreFixture()
	in.Cases = []Case{
		{Caller: "storefront:gone.py:1", Expect: epA, Tags: []string{"x"}},
		{Caller: cl1, Expect: "billing-api:gone.cs:1", Tags: []string{"x"}},
		{Caller: cl2, Expect: epB},
	}
	in.Stats = CorpusStats{FilesSkippedChanged: 1, FilesSkippedMissing: 2, ConfigDropped: 3}
	in.Redaction = RedactionCounts{URLsStripped: 4, ExcerptRedactions: 5}
	in.Deciders = []DeciderInput{{Name: "rules", Available: true, Kind: "none",
		Answers: map[string]Answer{cl2: {Choice: epB}, cl1: {Choice: epA}}}}
	r := Score(in)
	if r.Totals.Cases != 3 || r.Totals.Stale != 2 {
		t.Errorf("totals %+v", r.Totals)
	}
	tt := r.Totals
	if tt.FilesSkippedChanged != 1 || tt.FilesSkippedMissing != 2 || tt.ConfigDropped != 3 || tt.URLsStripped != 4 || tt.ExcerptRedactions != 5 {
		t.Errorf("totals pass-through %+v", tt)
	}
	d := r.Deciders[0]
	n := 0
	for _, c := range d.Counts {
		n += c
	}
	if n != 1 || d.Counts[CorrectLink] != 1 {
		t.Errorf("counts %v", d.Counts)
	}
	if len(d.ByTag) != 0 {
		t.Errorf("stale cases leaked into by-tag: %v", d.ByTag)
	}
	if tt.ShortlistRecall != 1 {
		t.Errorf("recall %v", tt.ShortlistRecall)
	}
}

func TestScoreZeroDenominators(t *testing.T) {
	in := scoreFixture()
	in.Cases = []Case{{Caller: cl1, Expect: "none"}}
	s := score1(t, in, DeciderInput{Name: "rules", Available: true, Kind: "none",
		Answers: map[string]Answer{cl1: {Choice: "none"}}})
	if s.Precision != 0 || s.Recall != 0 {
		t.Errorf("precision %v recall %v", s.Precision, s.Recall)
	}
	if r := Score(in); r.Totals.ShortlistRecall != 0 {
		t.Errorf("shortlist recall %v", r.Totals.ShortlistRecall)
	}
}

func TestScoreShortlistRecall(t *testing.T) {
	in := scoreFixture()
	in.Cases = []Case{{Caller: cl1, Expect: epA}, {Caller: cl2, Expect: epA}} // cl2 shortlist lacks epA
	if r := Score(in); r.Totals.ShortlistRecall != 0.5 {
		t.Errorf("shortlist recall %v", r.Totals.ShortlistRecall)
	}
}

func TestScoreCalibrationBuckets(t *testing.T) {
	in := scoreFixture()
	probs := []float64{0.3, 0.5, 0.69, 0.7, 0.89, 0.9, 1.0}
	ans := map[string]Answer{}
	for i, p := range probs {
		id := "storefront:p" + string(rune('a'+i)) + ":1"
		in.Callers[id] = CallerInfo{}
		in.Cases = append(in.Cases, Case{Caller: id, Expect: epA})
		choice := epA
		if i == 2 { // wrong, in the first band
			choice = epB
		}
		ans[id] = Answer{Choice: choice, Probs: map[string]float64{choice: p}}
	}
	s := score1(t, in, DeciderInput{Name: "autotrust", Available: true, Kind: "probability", Answers: ans})
	if s.CalibrationBelow != 1 {
		t.Errorf("below = %d", s.CalibrationBelow)
	}
	want := []Bucket{{Lo: 0.5, Hi: 0.7, N: 2, Correct: 1}, {Lo: 0.7, Hi: 0.9, N: 2, Correct: 2}, {Lo: 0.9, Hi: 1.0, N: 2, Correct: 2}}
	if len(s.Calibration) != 3 {
		t.Fatalf("calibration %v", s.Calibration)
	}
	for i, b := range want {
		if s.Calibration[i] != b {
			t.Errorf("bucket %d = %+v, want %+v", i, s.Calibration[i], b)
		}
	}
}

func TestScoreCalibrationIgnoresInvalidProbs(t *testing.T) {
	in := scoreFixture()
	ans := map[string]Answer{}
	for i, p := range []float64{math.NaN(), -0.1, 1.5, 0.8} {
		id := "storefront:q" + string(rune('a'+i)) + ":1"
		in.Callers[id] = CallerInfo{}
		in.Cases = append(in.Cases, Case{Caller: id, Expect: epA})
		ans[id] = Answer{Choice: epA, Probs: map[string]float64{epA: p}}
	}
	s := score1(t, in, DeciderInput{Name: "m", Available: true, Kind: "probability", Answers: ans})
	n := 0
	for _, b := range s.Calibration {
		n += b.N
	}
	if n != 1 || s.CalibrationBelow != 0 {
		t.Errorf("n=%d below=%d", n, s.CalibrationBelow)
	}
}

func TestScoreNoConfidenceNoCalibration(t *testing.T) {
	in := scoreFixture()
	in.Cases = []Case{{Caller: cl1, Expect: epA}}
	s := score1(t, in, DeciderInput{Name: "rules", Available: true, Kind: "none",
		Answers: map[string]Answer{cl1: {Choice: epA, Probs: map[string]float64{epA: 0.1}}}})
	if len(s.Calibration) != 0 || s.CalibrationBelow != 0 || s.ConfidenceKind != "none" {
		t.Errorf("%+v", s)
	}
}

func TestScoreEvidenceValidity(t *testing.T) {
	in := scoreFixture()
	in.Cases = []Case{{Caller: cl1, Expect: epA}}
	ev := []LineRef{
		{File: "shop/billing_client.py", Start: 12, End: 15},            // in caller symbol
		{File: "Controllers/InvoicesController.cs", Start: 22, End: 25}, // in endpoint symbol
		{File: "shop/billing_client.py", Start: 25, End: 35},            // spills out
		{File: "other.py", Start: 12, End: 15},                          // wrong file
		{File: "Controllers/InvoicesController.cs", Start: 41, End: 42}, // outside
		{File: "main.go", Start: 35, End: 40},                           // non-chosen endpoint span
		{File: "shop/wrapper.py", Start: 5, End: 6},                     // wrapper span
	}
	s := score1(t, in, DeciderInput{Name: "m", Available: true, Kind: "self_reported",
		Answers: map[string]Answer{cl1: {Choice: epA, Evidence: ev}}})
	if s.EvidenceTotal != 7 || s.EvidenceValid != 3 {
		t.Errorf("evidence %d/%d", s.EvidenceValid, s.EvidenceTotal)
	}
}

func TestScoreLatencyPercentiles(t *testing.T) {
	in := scoreFixture()
	ans := map[string]Answer{}
	for i := 1; i <= 10; i++ {
		id := "storefront:l" + string(rune('a'+i)) + ":1"
		in.Callers[id] = CallerInfo{}
		in.Cases = append(in.Cases, Case{Caller: id, Expect: "none"})
		ans[id] = Answer{Choice: "none", Latency: time.Duration(i) * time.Second}
	}
	s := score1(t, in, DeciderInput{Name: "m", Available: true, Kind: "none", Answers: ans})
	if s.LatencyP50 != 5*time.Second || s.LatencyP95 != 10*time.Second {
		t.Errorf("p50 %v p95 %v", s.LatencyP50, s.LatencyP95)
	}
}

func TestScoreByTagAndUnavailable(t *testing.T) {
	in := scoreFixture()
	in.Cases = []Case{{Caller: cl1, Expect: epA, Tags: []string{"wrapper", "lookalike"}}, {Caller: cl2, Expect: "none", Tags: []string{"wrapper"}}}
	s := score1(t, in, DeciderInput{Name: "rules", Available: true, Kind: "none",
		Answers: map[string]Answer{cl1: {Choice: epA}, cl2: {Choice: epB}}})
	if s.ByTag["wrapper"][CorrectLink] != 1 || s.ByTag["wrapper"][FalseLink] != 1 || s.ByTag["lookalike"][CorrectLink] != 1 {
		t.Errorf("by tag %v", s.ByTag)
	}
	u := score1(t, in, DeciderInput{Name: "qwen", Available: false, Kind: "self_reported"})
	if u.Available || u.Counts[CorrectLink] != 0 || len(u.Counts) != 6 || len(u.Calibration) != 3 {
		t.Errorf("unavailable %+v", u)
	}
}

func TestScoreCases(t *testing.T) {
	in := scoreFixture()
	in.Callers["storefront:c3:1"] = CallerInfo{}
	in.Callers["storefront:c4:1"] = CallerInfo{}
	in.Cases = []Case{
		{Caller: cl1, Expect: epA, Tags: []string{"t1"}},
		{Caller: cl2, Expect: epA},
		{Caller: "storefront:c3:1", Expect: epA},
		{Caller: "storefront:gone:1", Expect: epA},  // stale
		{Caller: "storefront:c4:1", Expect: "none"}, // unanswered
	}
	ans := map[string]Answer{
		cl1:               {Choice: epA, Probs: map[string]float64{epA: 0.95}},
		cl2:               {Choice: epB, Probs: map[string]float64{epB: 0.8}},
		"storefront:c3:1": {Choice: "none", Probs: map[string]float64{"none": 0.6}},
	}
	s := score1(t, in, DeciderInput{Name: "autotrust", Available: true, Kind: "probability", Answers: ans})
	if len(s.Cases) != 4 {
		t.Fatalf("cases = %d, want 4 (stale excluded)", len(s.Cases))
	}
	f := func(v float64) *float64 { return &v }
	want := []CaseAnswer{
		{Caller: cl1, Expect: epA, Choice: epA, Score: f(0.95), Outcome: CorrectLink, Tags: []string{"t1"}},
		{Caller: cl2, Expect: epA, Choice: epB, Score: f(0.8), Outcome: WrongLink},
		{Caller: "storefront:c3:1", Expect: epA, Choice: "none", Score: f(0.6), Outcome: Missed},
		{Caller: "storefront:c4:1", Expect: "none", Outcome: ErrorOutcome},
	}
	for i, w := range want {
		g := s.Cases[i]
		if g.Caller != w.Caller || g.Expect != w.Expect || g.Choice != w.Choice || g.Outcome != w.Outcome ||
			(g.Score == nil) != (w.Score == nil) || (g.Score != nil && *g.Score != *w.Score) ||
			len(g.Tags) != len(w.Tags) {
			t.Errorf("case %d = %+v, want %+v", i, g, w)
		}
	}
}

func TestScoreCasesNoConfidenceKind(t *testing.T) {
	in := scoreFixture()
	in.Cases = []Case{{Caller: cl1, Expect: epA}}
	ans := map[string]Answer{cl1: {Choice: epA, Probs: map[string]float64{epA: 0.9}}}
	s := score1(t, in, DeciderInput{Name: "rules", Available: true, Kind: "none", Answers: ans})
	if len(s.Cases) != 1 || s.Cases[0].Score != nil || s.Cases[0].Choice != epA {
		t.Errorf("cases = %+v", s.Cases)
	}
}

func TestScoreCasesErroredAndInvalid(t *testing.T) {
	in := scoreFixture()
	in.Cases = []Case{{Caller: cl1, Expect: epA}, {Caller: cl2, Expect: epB}}
	ans := map[string]Answer{
		cl1: {Err: errors.New("boom"), Choice: epA, Probs: map[string]float64{epA: 0.9}},
		cl2: {Choice: epB, Probs: map[string]float64{epB: 1.5}},
	}
	s := score1(t, in, DeciderInput{Name: "autotrust", Available: true, Kind: "probability", Answers: ans})
	if s.Cases[0].Choice != "" || s.Cases[0].Score != nil || s.Cases[0].Outcome != ErrorOutcome {
		t.Errorf("errored = %+v", s.Cases[0])
	}
	if s.Cases[1].Score != nil {
		t.Errorf("out of range score = %v", *s.Cases[1].Score)
	}
}

func TestScoreCasesUnavailable(t *testing.T) {
	in := scoreFixture()
	in.Cases = []Case{{Caller: cl1, Expect: epA}}
	s := score1(t, in, DeciderInput{Name: "qwen", Available: false, Kind: "probability"})
	if len(s.Cases) != 0 {
		t.Errorf("cases = %+v", s.Cases)
	}
}
