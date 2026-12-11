package httplink

// Deciders a precision entry can belong to.
const (
	DeciderRules = "rules"
	DeciderModel = "model"
)

// minPrecisionN is the smallest sample that counts as a measurement; an entry
// with fewer cases reads as not measured.
const minPrecisionN = 10

// PrecisionEntry is the measured precision of one label for one decider.
type PrecisionEntry struct {
	Decider, Model, Digest, Label string
	N                             int
	Precision, Low, High          float64
	Source                        string
}

// builtinPrecision holds the per-label precision measured on the public
// benchmark (method: bench/eval-http-oss/CUTOFF.md, "Precision per label",
// computed by cutoff.py; test_cutoff.py checks this table against it). One
// entry per line: the test parses it. model_linked has no entry.
var builtinPrecision = []PrecisionEntry{
	{Decider: DeciderRules, Label: "matched", N: 19, Precision: 0.84, Low: 0.62, High: 0.94, Source: "bench/eval-http-oss CUTOFF.md, 2026-12-10"},
	{Decider: DeciderModel, Model: "nimble:9b", Digest: "13ae0a50610239c7cc52589608fc86f8405c5cf1daddd98798771a159e549792", Label: "possible", N: 57, Precision: 0.77, Low: 0.65, High: 0.86, Source: "bench/eval-http-oss CUTOFF.md, 2026-12-10"},
}

// Precision looks up the measured precision of a label for the decider that
// produced a link: provenance http_rule is the rules decider, http_model the
// model named with its digest. No entry, or fewer than 10 cases, is not
// measured.
func Precision(provenance, model, digest, label string) (PrecisionEntry, bool) {
	switch provenance {
	case "http_rule":
		return precisionIn(builtinPrecision, DeciderRules, "", "", label)
	case "http_model":
		return precisionIn(builtinPrecision, DeciderModel, model, digest, label)
	}
	return PrecisionEntry{}, false
}

func precisionIn(t []PrecisionEntry, decider, model, digest, label string) (PrecisionEntry, bool) {
	for _, e := range t {
		if e.Decider != decider || e.Label != label {
			continue
		}
		if decider == DeciderModel && (e.Model != model || e.Digest != digest) {
			continue
		}
		if e.N < minPrecisionN {
			return PrecisionEntry{}, false
		}
		return e, true
	}
	return PrecisionEntry{}, false
}
