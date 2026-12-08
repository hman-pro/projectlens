package httpeval

import (
	"fmt"
	"reflect"
	"testing"
)

// Indexes below were computed once with FNV-32a over the caller id.
const (
	callerA = "storefront:shop/billing_client.py:18" // %15=2, %11=7, %1=0
	callerB = "storefront:shop/orders_client.py:42"  // %15=0, %11=4
	callerC = "storefront:web/cart.py:7"             // %15=13, %11=8
)

func TestOracleIndex(t *testing.T) {
	tests := []struct {
		caller string
		slots  int
		want   int
	}{
		{callerA, 15, 2}, {callerB, 15, 0}, {callerC, 15, 13},
		{callerA, 11, 7}, {callerB, 11, 4}, {callerC, 11, 8},
		{callerA, 1, 0},
	}
	for _, tc := range tests {
		if got := oracleIndex(tc.caller, tc.slots); got != tc.want {
			t.Errorf("oracleIndex(%q, %d) = %d, want %d", tc.caller, tc.slots, got, tc.want)
		}
	}
}

func oracleCands(n int) []Endpoint {
	out := make([]Endpoint, n)
	for i := range out {
		out[i] = Endpoint{Ref: Ref{Member: "api", File: fmt.Sprintf("r%d.py", i), Line: i + 1}, Handler: fmt.Sprintf("h%d", i)}
	}
	return out
}

func idsOf(c []Endpoint) []string {
	out := make([]string, len(c))
	for i, e := range c {
		out[i] = e.ID()
	}
	return out
}

func TestPlaceAnswer(t *testing.T) {
	answer := Endpoint{Ref: Ref{Member: "api", File: "want.py", Line: 99}, Handler: "wanted"}
	with := func(n, at int) []Endpoint {
		c := oracleCands(n)
		c[at] = answer
		return c
	}
	insert := func(rest []Endpoint, at int) []string {
		ids := idsOf(rest)
		return append(ids[:at:at], append([]string{answer.ID()}, ids[at:]...)...)
	}
	full := oracleCands(ShortlistSize)
	tests := []struct {
		name   string
		cands  []Endpoint
		caller string
		want   []string
		placed bool
	}{
		{"index 3 unchanged", with(20, 3), callerA, idsOf(with(20, 3)), false},
		{"index 14 unchanged", with(20, 14), callerA, idsOf(with(20, 14)), false},
		{"index 18 of 20 moved", with(20, 18), callerA, insert(without(with(20, 18), 18), 2), true},
		{"index 15 of 20 moved, other caller", with(20, 15), callerC, insert(without(with(20, 15), 15), 13), true},
		{"absent from full list drops last", full, callerA, insert(full[:19], 2), true},
		{"absent from full list, index 0", full, callerB, insert(full[:19], 0), true},
		{"absent from list of 10", oracleCands(10), callerA, insert(oracleCands(10), 7), true},
		{"absent from list of 10, other caller", oracleCands(10), callerC, insert(oracleCands(10), 8), true},
		{"absent from empty list", nil, callerA, []string{answer.ID()}, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			before := idsOf(tc.cands)
			got, placed := placeAnswer(tc.cands, answer, tc.caller)
			if placed != tc.placed {
				t.Errorf("placed = %v, want %v", placed, tc.placed)
			}
			if !reflect.DeepEqual(idsOf(got), tc.want) {
				t.Errorf("ids = %v\nwant  %v", idsOf(got), tc.want)
			}
			if !reflect.DeepEqual(idsOf(tc.cands), before) {
				t.Errorf("input modified: %v, was %v", idsOf(tc.cands), before)
			}
			again, placed2 := placeAnswer(tc.cands, answer, tc.caller)
			if placed2 != placed || !reflect.DeepEqual(again, got) {
				t.Errorf("not deterministic")
			}
		})
	}
}

func without(c []Endpoint, i int) []Endpoint {
	out := append([]Endpoint{}, c[:i]...)
	return append(out, c[i+1:]...)
}

func TestPlaceAnswerNeverAliases(t *testing.T) {
	cands := oracleCands(ShortlistSize)
	snapshot := append([]Endpoint{}, cands...)
	got, placed := placeAnswer(cands, Endpoint{Ref: Ref{Member: "api", File: "x.py", Line: 1}}, callerA)
	if !placed {
		t.Fatal("not placed")
	}
	got[0].Handler = "mutated"
	if !reflect.DeepEqual(cands, snapshot) {
		t.Error("result aliases the input")
	}
}

// A candidate sharing the answer's id but another handler counts as listed (FR-005).
func TestPlaceAnswerListedByID(t *testing.T) {
	cands := oracleCands(20)
	want := cands[4]
	want.Handler = "another handler"
	got, placed := placeAnswer(cands, want, callerA)
	if placed || !reflect.DeepEqual(got, cands) {
		t.Errorf("placed = %v, list changed", placed)
	}
}

// An answer listed at 15-19 is re-inserted as the listed candidate itself
// (FR-004), not the passed-in endpoint that merely shares its id.
func TestPlaceAnswerReinsertsListedCandidate(t *testing.T) {
	cands := oracleCands(20)
	listed := cands[17]
	listed.Handler = "listed-handler"
	listed.Template = "listed-template"
	cands[17] = listed
	want := Endpoint{Ref: listed.Ref, Handler: "other-handler"}
	got, placed := placeAnswer(cands, want, callerA)
	if !placed {
		t.Fatal("not placed")
	}
	if !reflect.DeepEqual(got[2], listed) {
		t.Errorf("got[2] = %+v, want the listed candidate %+v", got[2], listed)
	}
}
