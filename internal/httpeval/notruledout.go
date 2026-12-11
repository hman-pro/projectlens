package httpeval

import "slices"

// NotRuledOutCall is what the cannot-be-ruled-out rule reads of a stored
// call: its path facts and its current link outcome.
type NotRuledOutCall struct {
	State    string   // path state: resolved, partial or unresolved ("" reads as unresolved)
	Patterns []string // path patterns ("*" for opaque parts): one for an open call, every pattern of a closed set; none reads as "*"
	Closed   bool     // the call's value set is closed (every pattern is a known value)
	Method   string   // "?" or "" when unknown
	Outcome  string   // matched, model_linked, possible, unresolved or external
	Endpoint string   // identity of the endpoint it is linked to, "" when not linked
	Listed   bool     // the endpoint asked about is among the endpoints the link step shortlisted for it
	Placed   string   // member the host map places it in, "" when not placed
}

// NotRuledOutEndpoint is the endpoint side of the rule.
type NotRuledOutEndpoint struct {
	Identity, Member string
	Methods          []string
	Template, Norm   string // raw route template; Norm is the fallback when Template is empty
	Language         string
}

func (e NotRuledOutEndpoint) template() string {
	if e.Template != "" {
		return e.Template
	}
	return e.Norm
}

// SharedLiterals counts the literal segments the call's pattern shares with
// the endpoint's route: the order of the cannot-be-ruled-out list.
func (e NotRuledOutEndpoint) SharedLiterals(c NotRuledOutCall) int {
	best := 0
	for _, p := range c.patterns() {
		if n := SharedLiterals(p, e.template(), FoldsCase(e.Language)); n > best {
			best = n
		}
	}
	return best
}

// patterns is the call's patterns, "*" when none were stored. An open call
// has one pattern, so only the first counts.
func (c NotRuledOutCall) patterns() []string {
	switch {
	case len(c.Patterns) == 0:
		return []string{""}
	case !c.Closed:
		return c.Patterns[:1]
	}
	return c.Patterns
}

// CannotRuleOut reports whether a call cannot be ruled out as a caller of
// the endpoint (spec 010 FR-001, FR-002): either a model link elsewhere
// (possible or model_linked, any path state) that lists the endpoint among
// its candidates, or a call with a path not fully resolved, not external,
// not placed in another member, with a compatible method, not linked to the
// endpoint, not an unresolved call that already lists it, whose pattern
// MayReach the route. A call is in at most one part of an endpoint's answer.
func CannotRuleOut(c NotRuledOutCall, e NotRuledOutEndpoint) bool {
	if c.Endpoint == e.Identity && c.Endpoint != "" {
		return false
	}
	listed := c.Listed
	switch c.Outcome {
	case "possible", "model_linked":
		if c.Endpoint != "" && listed {
			return true
		}
	case "unresolved":
		if listed {
			return false
		}
	case "external":
		return false
	}
	if c.State == StateResolved {
		return false
	}
	if c.Placed != "" && c.Placed != e.Member {
		return false
	}
	if c.Method != "" && c.Method != "?" && len(e.Methods) > 0 && !slices.Contains(e.Methods, c.Method) {
		return false
	}
	for _, p := range c.patterns() {
		if MayReach(p, e.template(), FoldsCase(e.Language)) {
			return true
		}
	}
	return false
}
