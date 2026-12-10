package httplink

// CutoffEntry is a measured probability cutoff for one model build.
type CutoffEntry struct {
	Model, Digest string
	Cutoff        float64
	HasCutoff     bool
	N             int
	MeasuredOn    string
}

// builtinCutoffs is filled by the cutoff measurement (task T040); empty until then.
var builtinCutoffs = []CutoffEntry{}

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
