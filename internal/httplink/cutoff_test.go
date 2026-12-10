package httplink

import "testing"

func TestCutoffIn(t *testing.T) {
	table := []CutoffEntry{
		{Model: "m:9b", Digest: "aaa", Cutoff: 0.75, HasCutoff: true},
		{Model: "m:9b", Digest: "bbb", HasCutoff: false},
	}
	cases := []struct {
		model, digest string
		want          float64
		ok            bool
	}{
		{"m:9b", "aaa", 0.75, true},
		{"m:9b", "bbb", 0, false},
		{"m:9b", "ccc", 0, false},
		{"other", "aaa", 0, false},
	}
	for _, tc := range cases {
		got, ok := cutoffIn(table, tc.model, tc.digest)
		if got != tc.want || ok != tc.ok {
			t.Errorf("%s/%s: %v %v", tc.model, tc.digest, got, ok)
		}
	}
	if _, ok := Cutoff("m:9b", "aaa"); ok {
		t.Error("empty builtin table must report no cutoff")
	}
}
