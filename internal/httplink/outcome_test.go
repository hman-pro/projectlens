package httplink

import (
	"testing"

	"github.com/hman-pro/projectlens/internal/httpeval"
)

func fp(f float64) *float64 { return &f }

func TestClassify(t *testing.T) {
	const ep = "orders|/orders/{}|Get"
	cases := []struct {
		name string
		in   Inputs
		want Outcome
	}{
		{"external beats rule match", Inputs{ExternalHost: "x.org", RuleMatch: ep, Model: ModelAnswered, Answer: ModelAnswer{Choice: ep, Score: 1}},
			Outcome{Label: External, Provenance: ProvRule, Class: ClassInferred, Confidence: fp(1), ExternalHost: "x.org"}},
		{"rule match", Inputs{RuleMatch: ep, Model: ModelOff},
			Outcome{Label: Matched, Provenance: ProvRule, Class: ClassInferred, Confidence: fp(1), EndpointIdentity: ep}},
		{"model above cutoff", Inputs{Model: ModelAnswered, Answer: ModelAnswer{Choice: ep, Score: 0.9}, Cutoff: 0.8, HasCutoff: true},
			Outcome{Label: ModelLinked, Provenance: ProvModel, Class: ClassInferred, Confidence: fp(0.9), EndpointIdentity: ep}},
		{"cutoff equality counts", Inputs{Model: ModelAnswered, Answer: ModelAnswer{Choice: ep, Score: 0.8}, Cutoff: 0.8, HasCutoff: true},
			Outcome{Label: ModelLinked, Provenance: ProvModel, Class: ClassInferred, Confidence: fp(0.8), EndpointIdentity: ep}},
		{"below cutoff", Inputs{Model: ModelAnswered, Answer: ModelAnswer{Choice: ep, Score: 0.79}, Cutoff: 0.8, HasCutoff: true},
			Outcome{Label: Possible, Provenance: ProvModel, Class: ClassAmbiguous, Confidence: fp(0.79), EndpointIdentity: ep}},
		{"no cutoff possible even at 1.0", Inputs{Model: ModelAnswered, Answer: ModelAnswer{Choice: ep, Score: 1}},
			Outcome{Label: Possible, Provenance: ProvModel, Class: ClassAmbiguous, Confidence: fp(1), EndpointIdentity: ep}},
		{"none", Inputs{Model: ModelAnswered, Answer: ModelAnswer{Choice: "none", Score: 0.7}},
			Outcome{Label: Unresolved, Confidence: fp(0.7), Note: NoteNone}},
		{"error", Inputs{Model: ModelAnswered, Answer: ModelAnswer{Choice: ep, Score: 1, ErrReason: "other error"}},
			Outcome{Label: Unresolved, Note: "other error"}},
		{"empty choice, no error", Inputs{Model: ModelAnswered, Answer: ModelAnswer{Score: 0.9}, Cutoff: 0.5, HasCutoff: true},
			Outcome{Label: Unresolved, Note: "reply has no choice"}},
		{"model off", Inputs{Model: ModelOff}, Outcome{Label: Unresolved, Note: NoteOff}},
		{"model unavailable", Inputs{Model: ModelUnavailable}, Outcome{Label: Unresolved, Note: NoteUnavailable}},
	}
	for _, tc := range cases {
		got := Classify(tc.in)
		if got.Label != tc.want.Label || got.Provenance != tc.want.Provenance || got.Class != tc.want.Class ||
			got.EndpointIdentity != tc.want.EndpointIdentity || got.ExternalHost != tc.want.ExternalHost || got.Note != tc.want.Note ||
			(got.Confidence == nil) != (tc.want.Confidence == nil) || got.Confidence != nil && *got.Confidence != *tc.want.Confidence {
			t.Errorf("%s: got %+v, want %+v", tc.name, got, tc.want)
		}
	}
}

func TestExternalHost(t *testing.T) {
	hosts := map[string]bool{"orders.internal": true}
	cases := []struct {
		name string
		c    httpeval.Caller
		want string
	}{
		{"nil res", httpeval.Caller{}, ""},
		{"unresolvable base never external", httpeval.Caller{Res: &httpeval.Resolution{}}, ""},
		{"member host", httpeval.Caller{Res: &httpeval.Resolution{Full: "http://orders.internal/x", Host: "orders.internal"}}, ""},
		{"relative", httpeval.Caller{Res: &httpeval.Resolution{Full: "/x"}}, ""},
		{"unknown host", httpeval.Caller{Res: &httpeval.Resolution{Full: "https://other.org/x", Host: "other.org"}}, "other.org"},
		{"several mixed hosts", httpeval.Caller{Res: &httpeval.Resolution{Full: "http://ext.example/x", Host: "ext.example", State: httpeval.StateSeveral, Closed: true,
			Values: []httpeval.ValueRes{{Host: "ext.example"}, {Host: "orders.internal"}}}}, ""},
		{"several value without host", httpeval.Caller{Res: &httpeval.Resolution{Full: "http://ext.example/x", Host: "ext.example", State: httpeval.StateSeveral, Closed: true,
			Values: []httpeval.ValueRes{{Host: "ext.example"}, {}}}}, ""},
		{"several shared external host", httpeval.Caller{Res: &httpeval.Resolution{Full: "http://ext.example/x", Host: "ext.example", State: httpeval.StateSeveral, Closed: true,
			Values: []httpeval.ValueRes{{Host: "ext.example"}, {Host: "ext.example"}}}}, "ext.example"},
		{"several shared member host", httpeval.Caller{Res: &httpeval.Resolution{State: httpeval.StateSeveral, Closed: true,
			Values: []httpeval.ValueRes{{Host: "orders.internal"}, {Host: "orders.internal"}}}}, ""},
		// Hosts compare case-insensitively, as the host map's Place does.
		{"several external host in two cases", httpeval.Caller{Res: &httpeval.Resolution{State: httpeval.StateSeveral, Closed: true,
			Values: []httpeval.ValueRes{{Host: "Ext.Example"}, {Host: "ext.example"}}}}, "ext.example"},
		{"several member host in another case", httpeval.Caller{Res: &httpeval.Resolution{State: httpeval.StateSeveral, Closed: true,
			Values: []httpeval.ValueRes{{Host: "Orders.Internal"}, {Host: "orders.internal"}}}}, ""},
		{"member host in another case", httpeval.Caller{Res: &httpeval.Resolution{Full: "http://Orders.Internal/x", Host: "Orders.Internal"}}, ""},
	}
	for _, tc := range cases {
		if got := ExternalHost(tc.c, hosts); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}
