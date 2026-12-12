package httpeval

import "testing"

func TestCannotRuleOut(t *testing.T) {
	ep := NotRuledOutEndpoint{Identity: "e1", Member: "api", Methods: []string{"GET"}, Template: "/items/{id}", Language: "go"}
	base := NotRuledOutCall{State: StateUnresolved, Patterns: []string{"*"}, Method: "GET", Outcome: "unresolved"}
	with := func(f func(*NotRuledOutCall)) NotRuledOutCall { c := base; f(&c); return c }
	cases := []struct {
		name string
		call NotRuledOutCall
		ep   NotRuledOutEndpoint
		want bool
	}{
		{"opaque path, compatible method", base, ep, true},
		{"resolved path is ruled out", with(func(c *NotRuledOutCall) { c.State = StateResolved }), ep, false},
		{"partial path may reach", with(func(c *NotRuledOutCall) { c.State = StatePartial; c.Patterns = []string{"*/items/*"} }), ep, true},
		{"contradicting literals", with(func(c *NotRuledOutCall) { c.State = StatePartial; c.Patterns = []string{"*/orders/refunds"} }), ep, false},
		{"relative path matched by rules to endpoint A may reach B",
			with(func(c *NotRuledOutCall) {
				c.State, c.Patterns, c.Outcome, c.Endpoint = StatePartial, []string{"*/items/*"}, "matched", "eA"
			}), ep, true},
		{"external call", with(func(c *NotRuledOutCall) { c.Outcome = "external" }), ep, false},
		{"placed in another member", with(func(c *NotRuledOutCall) { c.Placed = "other" }), ep, false},
		{"placed in the endpoint's member", with(func(c *NotRuledOutCall) { c.Placed = "api" }), ep, true},
		{"method mismatch", with(func(c *NotRuledOutCall) { c.Method = "POST" }), ep, false},
		{"unknown method", with(func(c *NotRuledOutCall) { c.Method = "?" }), ep, true},
		{"empty method", with(func(c *NotRuledOutCall) { c.Method = "" }), ep, true},
		{"endpoint with no methods", with(func(c *NotRuledOutCall) { c.Method = "POST" }),
			NotRuledOutEndpoint{Identity: "e1", Member: "api", Template: "/items/{id}"}, true},
		{"linked to this endpoint", with(func(c *NotRuledOutCall) { c.Outcome = "possible"; c.Endpoint = "e1" }), ep, false},
		{"unresolved listing this endpoint", with(func(c *NotRuledOutCall) { c.Listed = true }), ep, false},
		{"unresolved listing others only", with(func(c *NotRuledOutCall) {}), ep, true},
		{"possible elsewhere listing this endpoint, resolved path",
			with(func(c *NotRuledOutCall) {
				c.State, c.Outcome, c.Endpoint, c.Listed = StateResolved, "possible", "e9", true
			}), ep, true},
		{"model_linked elsewhere listing this endpoint, contradicting path",
			with(func(c *NotRuledOutCall) {
				c.State, c.Patterns, c.Outcome, c.Endpoint, c.Listed = StatePartial, []string{"/orders/x"}, "model_linked", "e9", true
			}), ep, true},
		{"possible elsewhere not listing this endpoint",
			with(func(c *NotRuledOutCall) {
				c.State, c.Outcome, c.Endpoint, c.Listed = StateResolved, "possible", "e9", false
			}), ep, false},
		{"matched elsewhere with resolved path", with(func(c *NotRuledOutCall) {
			c.State, c.Outcome, c.Endpoint = StateResolved, "matched", "e9"
		}), ep, false},
		{"C# folds case", with(func(c *NotRuledOutCall) { c.State = StatePartial; c.Patterns = []string{"/API/Items"} }),
			NotRuledOutEndpoint{Identity: "e2", Member: "b", Template: "api/items", Language: "csharp"}, true},
		{"go does not fold case", with(func(c *NotRuledOutCall) { c.State = StatePartial; c.Patterns = []string{"/API/Items"} }),
			NotRuledOutEndpoint{Identity: "e2", Member: "b", Template: "api/items", Language: "go"}, false},
		{"closed set: one pattern may reach", with(func(c *NotRuledOutCall) {
			c.State, c.Closed, c.Patterns = StateSeveral, true, []string{"/orders/refunds", "/items/1"}
		}), ep, true},
		{"closed set: no pattern may reach", with(func(c *NotRuledOutCall) {
			c.State, c.Closed, c.Patterns = StateSeveral, true, []string{"/orders/refunds", "/orders/new"}
		}), ep, false},
		{"empty template falls back to norm", with(func(c *NotRuledOutCall) { c.State = StatePartial; c.Patterns = []string{"*/orders/refunds"} }),
			NotRuledOutEndpoint{Identity: "e2", Member: "b", Norm: "/items/{}"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := CannotRuleOut(tc.call, tc.ep); got != tc.want {
				t.Errorf("CannotRuleOut = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestSharedLiteralsOf(t *testing.T) {
	ep := NotRuledOutEndpoint{Template: "/items/{id}/reviews", Language: "go"}
	if got := ep.SharedLiterals(NotRuledOutCall{Patterns: []string{"*/items/*"}}); got != 1 {
		t.Errorf("shared = %d, want 1", got)
	}
}

func TestClassify(t *testing.T) {
	ep := NotRuledOutEndpoint{Identity: "e1", Member: "api", Methods: []string{"GET"}, Template: "/items/{id}", Language: "go"}
	closedMiss := NotRuledOutCall{State: StateSeveral, Closed: true, Patterns: []string{"/orders/refunds", "/orders/new"}, Method: "GET", Outcome: "unresolved"}
	with := func(f func(*NotRuledOutCall)) NotRuledOutCall { c := closedMiss; f(&c); return c }
	cases := []struct {
		name string
		call NotRuledOutCall
		want AnswerPart
	}{
		{"closed, one pattern reaches", with(func(c *NotRuledOutCall) { c.Patterns = []string{"/orders/new", "/items/1"} }), AnswerNotRuledOut},
		{"closed, none reaches", closedMiss, AnswerNotFit},
		{"open, none reaches", with(func(c *NotRuledOutCall) {
			c.State, c.Closed, c.Patterns = StatePartial, false, []string{"*/orders/refunds"}
		}), AnswerNone},
		{"open, reaches", with(func(c *NotRuledOutCall) { c.State, c.Closed, c.Patterns = StatePartial, false, []string{"*/items/*"} }), AnswerNotRuledOut},
		{"linked here beats not_fit", with(func(c *NotRuledOutCall) { c.Outcome, c.Endpoint = "possible", "e1" }), AnswerNone},
		{"unresolved listing it beats not_fit", with(func(c *NotRuledOutCall) { c.Listed = true }), AnswerNone},
		{"external beats not_fit", with(func(c *NotRuledOutCall) { c.Outcome = "external" }), AnswerNone},
		{"placed elsewhere beats not_fit", with(func(c *NotRuledOutCall) { c.Placed = "other" }), AnswerNone},
		{"method mismatch beats not_fit", with(func(c *NotRuledOutCall) { c.Method = "POST" }), AnswerNone},
		{"resolved beats not_fit", with(func(c *NotRuledOutCall) { c.State = StateResolved }), AnswerNone},
		{"model link elsewhere listing it, closed and not reaching", with(func(c *NotRuledOutCall) {
			c.Outcome, c.Endpoint, c.Listed = "model_linked", "e9", true
		}), AnswerNotRuledOut},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Classify(tc.call, ep); got != tc.want {
				t.Fatalf("Classify = %v, want %v", got, tc.want)
			}
			if got := CannotRuleOut(tc.call, ep); got != (tc.want == AnswerNotRuledOut) {
				t.Fatalf("CannotRuleOut = %v for %v", got, tc.want)
			}
		})
	}
}

// TestClassifyUnknownMountPrefix: a stored route may lack a mount prefix the
// extractor did not compose (`include_router(r, prefix=f"/{V.v2.value}")`),
// so a value whose trailing segments fit the route may reach it: it is not
// ruled out, never not fit.
func TestClassifyUnknownMountPrefix(t *testing.T) {
	ep := NotRuledOutEndpoint{Identity: "svc|/tasks/{}|get_task", Member: "svc", Methods: []string{"GET"},
		Template: "/tasks/{task_id}", Norm: "/tasks/{}", Language: "python"}
	closed := NotRuledOutCall{State: StateSeveral, Closed: true, Patterns: []string{"*/v2/tasks/*"}, Method: "GET", Outcome: "unresolved"}
	if got := Classify(closed, ep); got != AnswerNotRuledOut {
		t.Errorf("closed */v2/tasks/* vs /tasks/{task_id} = %v, want not ruled out", got)
	}
	rooted := NotRuledOutCall{State: StateSeveral, Closed: true, Patterns: []string{"/api/v2/tasks/7"}, Method: "GET", Outcome: "unresolved"}
	if got := Classify(rooted, ep); got != AnswerNotRuledOut {
		t.Errorf("rooted /api/v2/tasks/7 = %v, want not ruled out", got)
	}
	// A trailing "*" may hold the whole route (/v2/jobs/tasks/7).
	star := NotRuledOutCall{State: StateSeveral, Closed: true, Patterns: []string{"*/v2/jobs/*"}, Method: "GET", Outcome: "unresolved"}
	if got := Classify(star, ep); got != AnswerNotRuledOut {
		t.Errorf("*/v2/jobs/* = %v, want not ruled out", got)
	}
	// The route's own segments still have to fit the value's tail.
	other := NotRuledOutCall{State: StateSeveral, Closed: true, Patterns: []string{"*/v2/jobs/7"}, Method: "GET", Outcome: "unresolved"}
	if got := Classify(other, ep); got != AnswerNotFit {
		t.Errorf("*/v2/jobs/7 = %v, want not fit", got)
	}
	short := NotRuledOutCall{State: StateSeveral, Closed: true, Patterns: []string{"/tasks"}, Method: "GET", Outcome: "unresolved"}
	if got := Classify(short, ep); got != AnswerNotFit {
		t.Errorf("/tasks (shorter than the route) = %v, want not fit", got)
	}
}
