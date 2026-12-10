package httplink

import "testing"

func TestPrecisionIn(t *testing.T) {
	table := []PrecisionEntry{
		{Decider: DeciderRules, Label: "matched", N: 19, Precision: 0.84, Low: 0.62, High: 0.94, Source: "s"},
		{Decider: DeciderModel, Model: "m:9b", Digest: "aaa", Label: "possible", N: 57, Precision: 0.77, Low: 0.65, High: 0.86, Source: "s"},
		{Decider: DeciderModel, Model: "m:9b", Digest: "aaa", Label: "model_linked", N: 9, Precision: 1, Low: 0.7, High: 1, Source: "s"},
	}
	cases := []struct {
		name                          string
		decider, model, digest, label string
		ok                            bool
		n                             int
	}{
		{"rules matched", DeciderRules, "", "", "matched", true, 19},
		{"rules ignores model fields", DeciderRules, "x", "y", "matched", true, 19},
		{"model possible", DeciderModel, "m:9b", "aaa", "possible", true, 57},
		{"other digest", DeciderModel, "m:9b", "bbb", "possible", false, 0},
		{"other model", DeciderModel, "other", "aaa", "possible", false, 0},
		{"no entry for label", DeciderRules, "", "", "possible", false, 0},
		{"N below 10 is not measured", DeciderModel, "m:9b", "aaa", "model_linked", false, 0},
		{"model entry not used for rules", DeciderRules, "", "", "model_linked", false, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e, ok := precisionIn(table, tc.decider, tc.model, tc.digest, tc.label)
			if ok != tc.ok || e.N != tc.n {
				t.Errorf("got %+v %v, want ok=%v n=%d", e, ok, tc.ok, tc.n)
			}
		})
	}
}

func TestPrecisionByProvenance(t *testing.T) {
	if e, ok := Precision("http_rule", "", "", "matched"); !ok || e.N != 19 || e.Precision != 0.84 {
		t.Errorf("rules matched: %+v %v", e, ok)
	}
	if e, ok := Precision("http_model", "nimble:9b", "13ae0a50610239c7cc52589608fc86f8405c5cf1daddd98798771a159e549792", "possible"); !ok || e.N != 57 {
		t.Errorf("nimble possible: %+v %v", e, ok)
	}
	if _, ok := Precision("http_model", "nimble:9b", "13ae0a50610239c7cc52589608fc86f8405c5cf1daddd98798771a159e549792", "model_linked"); ok {
		t.Error("model_linked has no entry")
	}
	if _, ok := Precision("syntax", "", "", "matched"); ok {
		t.Error("unknown provenance must not be measured")
	}
}
