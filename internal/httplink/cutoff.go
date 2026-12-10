package httplink

// CutoffEntry is a measured probability cutoff for one model build.
type CutoffEntry struct {
	Model, Digest string
	Cutoff        float64
	HasCutoff     bool
	N             int
	MeasuredOn    string
}

// builtinCutoffs holds the measured cutoffs (method: research R7 of spec 009,
// bench/eval-http-oss/cutoff.py and CUTOFF.md). nimble:9b has no cutoff: the
// lowest score with development precision >= 0.90 over >= 20 link choices
// (0.713, n 51) reached 0.85 on the held-out set, so its choices stay possible.
var builtinCutoffs = []CutoffEntry{
	{Model: "nimble:9b", Digest: "13ae0a50610239c7cc52589608fc86f8405c5cf1daddd98798771a159e549792",
		HasCutoff: false, N: 51, MeasuredOn: "2026-12-10"},
}

// Cutoff looks up the built-in cutoff for a model name and digest.
func Cutoff(model, digest string) (float64, bool) { return cutoffIn(builtinCutoffs, model, digest) }

// cutoffIn matches on equal model name and digest; an entry without a cutoff
// reports (0, false).
func cutoffIn(t []CutoffEntry, model, digest string) (float64, bool) {
	for _, e := range t {
		if e.Model == model && e.Digest == digest {
			if !e.HasCutoff {
				return 0, false
			}
			return e.Cutoff, true
		}
	}
	return 0, false
}
