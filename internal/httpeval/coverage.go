package httpeval

import (
	"context"
	"slices"
	"sort"
)

// Placement is what eval-http needs of the workspace link step to measure
// what the callers answer does (spec 010 R7): the declared host map and the
// external-host rule. Both live in package httplink, which imports this
// package, so the command passes them in. The zero value places nothing and
// finds no external call.
type Placement struct {
	// Place returns the member a call's resolved base names (the host map).
	Place func(Resolution) (member string, ok bool)
	// Hosts are the host map's declared hosts; they count as workspace hosts.
	Hosts map[string]bool
	// External returns the absolute host of a call that no member's config or
	// the host map names, "" when the call is not external.
	External func(c Caller, workspaceHosts map[string]bool) string
}

// callFacts is what the cannot-be-ruled-out rule reads of one call, as the
// link step would store it, with the rules decider as the only decider.
type callFacts struct {
	call   NotRuledOutCall
	target string   // identity of the endpoint the rules decider linked, "" when none
	source string   // the path source, "" when resolved
	cands  []string // identities of the endpoints the shortlist names
	// openReason is why the call's value set is open, "" otherwise.
	openReason string
}

// measureCoverage measures, for every live case, the call's path state and
// source and, for a link case, whether its labelled endpoint is in the
// callers answer and how large the cannot-be-ruled-out part of that endpoint
// is. Endpoints are what the link step reads: folded by identity per member
// (foldEndpoints, as ExtractFacts stores them) and expanded per method, so a
// handler registered under several methods is one endpoint with the union of
// the methods; candidates and the rules target are compared by identity. It
// runs the answer's own functions: the host map's Place, Shortlist, the
// rules decider and CannotRuleOut, over every call of the corpus.
func measureCoverage(ctx context.Context, c *Corpus, callers []Caller, eps []Endpoint, first map[string]Endpoint,
	cases []Case, pl Placement) map[string]CaseCoverage {
	cfgOf := map[string][]ConfigValue{}
	for _, v := range c.Config {
		cfgOf[v.Member] = append(cfgOf[v.Member], v)
	}
	filesOf := map[string][]FileText{}
	for _, f := range c.Files {
		filesOf[f.Member] = append(filesOf[f.Member], f)
	}
	rawOf := map[string][]Endpoint{}
	var members []string
	for _, e := range eps {
		if _, ok := rawOf[e.Member]; !ok {
			members = append(members, e.Member)
		}
		rawOf[e.Member] = append(rawOf[e.Member], e)
	}
	sort.Strings(members)
	var all []Endpoint
	epsByMember := map[string][]Endpoint{}
	factOf := map[string]FactEndpoint{} // identity to its folded endpoint
	for _, m := range members {
		folded := foldEndpoints(filesOf[m], rawOf[m])
		for _, fe := range folded {
			factOf[EndpointIdentity(m, fe.Key)] = fe
		}
		epsByMember[m] = ExpandEndpoints(m, folded)
		all = append(all, epsByMember[m]...)
	}
	hosts := configHosts(c.Config)
	for h := range pl.Hosts {
		hosts[h] = true
	}
	rules := NewRules(c.Config)
	red := NewRedactor() // its counts are not the report's

	facts := make(map[string]callFacts, len(callers))
	for _, cl := range callers {
		state, source := callerPath(cl)
		f := callFacts{call: NotRuledOutCall{State: state, Method: cl.Method}, source: source}
		if cl.Res != nil {
			f.openReason = cl.Res.OpenReason
			f.call.Patterns, f.call.Closed = []string{cl.Res.Pattern}, cl.Res.Closed
			if cl.Res.Closed {
				f.call.Patterns = cl.Res.Patterns
			}
		}
		use := all
		if pl.Place != nil && cl.Res != nil {
			if mem, ok := pl.Place(*cl.Res); ok {
				f.call.Placed, use = mem, epsByMember[mem]
			}
		}
		cands, ids := DedupeByIdentity(Shortlist(cl, cfgOf[cl.Member], use))
		f.cands = ids
		switch {
		case pl.External != nil && pl.External(cl, hosts) != "":
			f.call.Outcome = "external"
		default:
			q := BuildQuestion(cl, cfgOf[cl.Member], cands, hosts, red)
			if a := rules.Decide(ctx, q); a.Choice != NoneChoice {
				f.target = IdentityOf(a.Choice, cands, ids)
				f.call.Outcome, f.call.Endpoint = "matched", f.target
			} else {
				f.call.Outcome = "unresolved"
			}
		}
		facts[cl.ID()] = f
	}

	sizes := map[string]int{} // endpoint identity to its cannot-be-ruled-out size
	out := map[string]CaseCoverage{}
	for _, cs := range cases {
		f, known := facts[cs.Caller]
		if !known {
			continue
		}
		cv := CaseCoverage{PathState: f.call.State, PathSource: f.source, OpenReason: f.openReason}
		if f.call.Closed {
			cv.PathValues = f.call.Patterns
		}
		e, ok := first[cs.Expect]
		if cs.Expect == NoneChoice || !ok {
			out[cs.Caller] = cv
			continue
		}
		id := EndpointIdentity(e.Member, EndpointKey(e))
		fe := factOf[id]
		ep := NotRuledOutEndpoint{Identity: id, Member: e.Member, Methods: fe.Methods, Template: fe.Template,
			Norm: fe.Norm, Language: fe.Language}
		size, done := sizes[id]
		if !done {
			for _, g := range facts {
				g.call.Listed = slices.Contains(g.cands, id)
				if CannotRuleOut(g.call, ep) {
					size++
				}
			}
			sizes[id] = size
		}
		listed := slices.Contains(f.cands, id)
		f.call.Listed = listed
		cv.NotRuledOut = size
		part := Classify(f.call, ep)
		cv.NotFit = part == AnswerNotFit
		cv.Covered = f.target == id ||
			(f.call.Outcome == "unresolved" && listed) ||
			part == AnswerNotRuledOut
		other := f.target != "" && f.target != id
		cv.WrongRuleMatch = other && f.call.State == StateResolved
		cv.WrongRuleMatchSeveral = other && f.call.State == StateSeveral
		out[cs.Caller] = cv
	}
	return out
}
