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

// AnswerPart is the part of an endpoint's callers answer a call belongs to.
type AnswerPart int

const (
	AnswerNone        AnswerPart = iota // not in the answer
	AnswerNotRuledOut                   // cannot be ruled out as a caller
	AnswerNotFit                        // closed value set, none of whose values may reach the route
)

// Classify decides which part of the endpoint's callers answer the call
// belongs to (spec 010 FR-001, FR-002; spec 011 FR-015). A model link
// elsewhere (possible or model_linked, any path state) that lists the
// endpoint among its candidates is not ruled out. Otherwise a call must have
// a path not fully resolved, not be external, not be placed in another
// member, have a compatible method, not be linked to the endpoint and not be
// an unresolved call that already lists it. It is then not ruled out when a
// pattern MayReach the route, not fit when its value set is closed and no
// pattern does, and in no part when it is open and none does. A call is in at
// most one part; not fit is checked last.
func Classify(c NotRuledOutCall, e NotRuledOutEndpoint) AnswerPart {
	if c.Endpoint == e.Identity && c.Endpoint != "" {
		return AnswerNone
	}
	listed := c.Listed
	switch c.Outcome {
	case "possible", "model_linked":
		if c.Endpoint != "" && listed {
			return AnswerNotRuledOut
		}
	case "unresolved":
		if listed {
			return AnswerNone
		}
	case "external":
		return AnswerNone
	}
	if c.State == StateResolved {
		return AnswerNone
	}
	if c.Placed != "" && c.Placed != e.Member {
		return AnswerNone
	}
	if c.Method != "" && c.Method != "?" && len(e.Methods) > 0 && !slices.Contains(e.Methods, c.Method) {
		return AnswerNone
	}
	for _, p := range c.patterns() {
		if MayReach(p, e.template(), FoldsCase(e.Language)) {
			return AnswerNotRuledOut
		}
	}
	if c.Closed {
		return AnswerNotFit
	}
	return AnswerNone
}

// CannotRuleOut reports whether a call is in the cannot-be-ruled-out part.
func CannotRuleOut(c NotRuledOutCall, e NotRuledOutEndpoint) bool {
	return Classify(c, e) == AnswerNotRuledOut
}
