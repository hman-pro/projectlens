package httpeval

import "slices"

// NotRuledOutCall is what the cannot-be-ruled-out rule reads of a stored
// call: its path facts and its current link outcome.
type NotRuledOutCall struct {
	State      string   // path state: resolved, partial or unresolved ("" reads as unresolved)
	Pattern    string   // path pattern ("*" for opaque parts); "" is "*"
	Method     string   // "?" or "" when unknown
	Outcome    string   // matched, model_linked, possible, unresolved or external
	Endpoint   string   // identity of the endpoint it is linked to, "" when not linked
	Candidates []string // identities of the endpoints the link step shortlisted for it
	Placed     string   // member the host map places it in, "" when not placed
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
	return SharedLiterals(c.Pattern, e.template(), FoldsCase(e.Language))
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
	listed := slices.Contains(c.Candidates, e.Identity)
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
	return MayReach(c.Pattern, e.template(), FoldsCase(e.Language))
}
