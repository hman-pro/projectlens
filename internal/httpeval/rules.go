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
	path, ok := resolvePath(q.Caller, q.Config, hosts)
	if !ok {
		return Answer{Choice: "none"}
	}
	var matches, exact []Endpoint
	for _, e := range q.Candidates {
		if IsTestDouble(e.File) {
			continue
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
		return Answer{Choice: matches[0].ID()}
	}
	return Answer{Choice: "none"}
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
