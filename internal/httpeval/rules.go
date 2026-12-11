package httpeval

import (
	"context"
	"strings"

	"github.com/hman-pro/projectlens/internal/classifier"
)

// Rules is the rule-based decider: it resolves the caller's URL to a path and
// links it only when exactly one candidate fits. Base variables resolve
// against Question.Config (the caller member's values); the external-host rule
// uses the hosts of every member's config, injected at construction.
type Rules struct{ hosts map[string]bool }

// NewRules builds the decider from every workspace member's config values. A
// nil *Rules is safe and knows only the question's own config hosts.
func NewRules(all []ConfigValue) *Rules { return &Rules{hosts: configHosts(all)} }

// Name returns the decider name used in --deciders and reports.
func (*Rules) Name() string { return "rules" }

// Decide links the caller to the one method-compatible candidate whose
// normalised template matches the resolved path. A literal caller segment
// matches a {} template segment; a {} caller segment matches only {}. Literal
// segments compare case-insensitively for a C# endpoint (ASP.NET routing
// ignores case) and exactly otherwise (foldsCase). An endpoint in test-double
// code (IsTestDouble: a fake, mock or stub server) never settles a call; it
// stays on the shortlist for the model. When
// several candidates match, those equal to the resolved path outright win; a
// remaining tie, no match or an unresolvable path answers none.
func (r *Rules) Decide(_ context.Context, q Question) Answer {
	hosts := configHosts(q.Config)
	if r == nil {
		r = &Rules{}
	}
	for h := range r.hosts {
		hosts[h] = true
	}
	if res := q.Caller.Res; res != nil && res.State == StateSeveral {
		return decideSeveral(q, res, hosts)
	}
	path, ok := resolvePath(q.Caller, q.Config, hosts)
	if !ok {
		return Answer{Choice: "none"}
	}
	if e, ok := matchEndpoint(q, path); ok {
		return Answer{Choice: e.ID()}
	}
	return Answer{Choice: "none"}
}

// decideSeveral links a call with a closed set of several values (spec 011
// FR-010) only when its values are own-local, share one host, every one
// resolves to a path known from the root (no value relative to an unknown
// base) and every path reaches the same one endpoint. Res.Full
// holds the text rule's value and is never matched.
func decideSeveral(q Question, res *Resolution, hosts map[string]bool) Answer {
	none := Answer{Choice: "none"}
	if !res.Closed || !res.OwnLocal || len(res.Values) == 0 {
		return none
	}
	var chosen Endpoint
	for i, v := range res.Values {
		if !strings.EqualFold(v.Host, res.Values[0].Host) {
			return none
		}
		if relativeFull(v.Full) || strings.HasPrefix(v.Pattern, "*") {
			// Relative to a base the rules do not know (`jobs` may be
			// /api/v2/jobs): its path from the root is unknown.
			return none
		}
		path, ok := finishPath(v.Full, hosts)
		if !ok {
			return none
		}
		e, ok := matchEndpoint(q, path)
		if !ok || i > 0 && e.ID() != chosen.ID() {
			return none
		}
		chosen = e
	}
	return Answer{Choice: chosen.ID()}
}

// catchAllRoute reports whether a raw route template has a catch-all
// segment ({x:path}, {*x}, {**x}, {x...}, <path:x>).
func catchAllRoute(tmpl string) bool {
	for _, s := range strings.Split(tmpl, "/") {
		if isCatchAll(s) {
			return true
		}
	}
	return false
}

// matchEndpoint returns the one method-compatible candidate a resolved path
// matches (an outright equal one wins a tie); false for none or a tie. A
// catch-all route is never a match.
func matchEndpoint(q Question, path string) (Endpoint, bool) {
	var matches, exact []Endpoint
	for _, e := range q.Candidates {
		if IsTestDouble(e.File) || catchAllRoute(e.Template) {
			continue // a catch-all fits any path, so it never decides
		}
		if !methodsCompatible(q.Caller.Method, e.Method) {
			continue
		}
		norm := e.Norm
		if norm == "" {
			norm = Normalize(e.Template)
		}
		fold := foldsCase(e)
		if norm == path || fold && strings.EqualFold(norm, path) {
			exact = append(exact, e)
		}
		if segmentsMatch(path, norm, fold) {
			matches = append(matches, e)
		}
	}
	if len(exact) > 0 {
		matches = exact
	}
	if len(matches) == 1 {
		return matches[0], true
	}
	return Endpoint{}, false
}

// segmentsMatch compares a resolved caller path with a normalised template;
// fold compares literal segments case-insensitively.
func segmentsMatch(path, tmpl string, fold bool) bool {
	a, b := strings.Split(path, "/"), strings.Split(tmpl, "/")
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] && b[i] != "{}" && !(fold && strings.EqualFold(a[i], b[i])) {
			return false
		}
	}
	return true
}

// foldsCase reports whether an endpoint's route matches case-insensitively:
// ASP.NET Core routing ignores case (and a [controller] token keeps the
// class's PascalCase), while Flask, FastAPI, Django and Go routers do not.
func foldsCase(e Endpoint) bool { return FoldsCase(e.Language) }

// FoldsCase reports whether routes of an endpoint in the language match
// case-insensitively (C#).
func FoldsCase(language string) bool { return language == classifier.LangCSharp }

// RouteMatches reports whether a resolved path (or a normalised route
// template) matches an endpoint's normalised route by the segment rule
// calls use: a {} segment of norm matches any segment; foldCase compares
// literal segments case-insensitively.
func RouteMatches(path, norm string, foldCase bool) bool { return segmentsMatch(path, norm, foldCase) }
