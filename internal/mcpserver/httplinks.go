package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"

	"github.com/hman-pro/projectlens/internal/httpeval"
	"github.com/hman-pro/projectlens/internal/httplink"
	"github.com/hman-pro/projectlens/internal/storage"
	"github.com/hman-pro/projectlens/internal/workspace"
)

const (
	// unresolvedCap is how many unresolved callers a callers answer lists
	// unless unresolved_repo narrows it to one member.
	unresolvedCap = 50
	// servedCallerCap is how many linked callers a symbol context lists per
	// endpoint it serves.
	servedCallerCap = 10

	noLinkRunText = "no link run yet; run lens index-links or index the workspace"
)

// handleGetHTTPLinks answers get_http_links from the workspace catalog.
func (w *Workspace) handleGetHTTPLinks(ctx context.Context, req mcp.CallToolRequest, home string) (*mcp.CallToolResult, error) {
	mode := req.GetString("mode", "")
	switch mode {
	case "callers":
		return w.httpCallers(ctx, req, home)
	case "dependencies":
		return w.httpDependencies(ctx, req, home)
	case "dependents":
		return w.httpDependents(ctx, req, home)
	case "map":
		return w.httpMap(ctx)
	case "":
		return mcp.NewToolResultError("get_http_links: missing required argument 'mode'"), nil
	}
	return mcp.NewToolResultError(fmt.Sprintf("get_http_links: unknown mode %q; use callers, dependencies, dependents or map", mode)), nil
}

func (w *Workspace) httpCallers(ctx context.Context, req mcp.CallToolRequest, home string) (*mcp.CallToolResult, error) {
	symbol, route := req.GetString("symbol", ""), req.GetString("route", "")
	if symbol == "" && route == "" {
		return mcp.NewToolResultError("get_http_links: mode callers needs 'symbol' (a handler), or 'repo' with 'route' (and optionally 'method')"), nil
	}
	res, err := w.resolve(ctx, home, req.GetString("repo", ""))
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	repo := ""
	if res.single {
		repo = res.targets[0].slug
	}
	if symbol == "" && repo == "" {
		return mcp.NewToolResultError("get_http_links: a route lookup needs 'repo', the member that serves it"), nil
	}
	if w.catalog == nil {
		return mcp.NewToolResultError("get_http_links: this server has no workspace catalog"), nil
	}
	method, unresolvedRepo, notFitRepo := req.GetString("method", ""), req.GetString("unresolved_repo", ""), req.GetString("not_fit_repo", "")
	// Any unresolved_repo, "*" included, lifts the cap; "*" then means every member.
	limit := unresolvedCap
	if unresolvedRepo != "" {
		limit = 0
	}
	if unresolvedRepo != "" {
		if _, err := w.resolve(ctx, "", unresolvedRepo); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		if unresolvedRepo == "*" {
			unresolvedRepo = ""
		}
	}

	if notFitRepo != "" {
		if _, err := w.resolve(ctx, "", notFitRepo); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
	}

	payload := HTTPCallersPayload{NotFit: []HTTPCaller{}, NotFitByMember: map[string]int{}, MembersWithoutValueSets: []string{},
		Mode: "callers", Candidates: nil, Unresolved: []HTTPCaller{}, MembersWithoutFacts: []string{},
		NotRuledOut: []HTTPCaller{}, NotRuledOutByMember: map[string]int{}, MembersWithoutPathState: []string{},
		Callers: HTTPCallersByLabel{Matched: []HTTPCaller{}, ModelLinked: []HTTPCaller{}, Possible: []HTTPCaller{}}}
	err = w.catalog.HTTPLinkSnapshot(ctx, func(r *storage.HTTPLinkReader) error {
		var err error
		if payload.LinkRun, err = workspace.ReadHTTPLinkRunView(ctx, r); err != nil {
			return err
		}
		payload.HostMapDeclared = payload.LinkRun != nil && payload.LinkRun.HostMap != nil && payload.LinkRun.HostMap.Declared
		if payload.MembersWithoutFacts, err = r.HTTPLinkRunMembersWithoutFacts(ctx); err != nil {
			return err
		}
		if payload.MembersWithoutFacts == nil {
			payload.MembersWithoutFacts = []string{}
		}
		if payload.MembersWithoutPathState, err = r.HTTPLinkRunMembersWithoutPathState(ctx); err != nil {
			return err
		}
		if payload.MembersWithoutPathState == nil {
			payload.MembersWithoutPathState = []string{}
		}
		if payload.MembersWithoutValueSets, err = r.HTTPLinkRunMembersWithoutValueSets(ctx); err != nil {
			return err
		}
		if payload.MembersWithoutValueSets == nil {
			payload.MembersWithoutValueSets = []string{}
		}
		var matches []storage.HTTPLinkEndpointRow
		if symbol != "" {
			matches, err = r.HTTPLinkEndpointsByHandler(ctx, repo, symbol)
		} else {
			var all []storage.HTTPLinkEndpointRow
			if all, err = r.HTTPLinkEndpointsByRepo(ctx, repo); err == nil {
				matches = matchRoute(all, method, route)
			}
		}
		if err != nil {
			return err
		}
		switch len(matches) {
		case 0:
			payload.NotFound = true
			return nil
		case 1:
		default:
			payload.Ambiguous = true
			for _, e := range matches {
				payload.Candidates = append(payload.Candidates, toHTTPEndpoint(e))
			}
			return nil
		}
		ep := toHTTPEndpoint(matches[0])
		payload.Endpoint = &ep
		calls, err := r.HTTPLinkCallsToEndpoint(ctx, ep.Identity)
		if err != nil {
			return err
		}
		for _, c := range calls {
			hc := toHTTPCaller(c)
			switch c.Outcome {
			case "matched":
				payload.Callers.Matched = append(payload.Callers.Matched, hc)
			case "model_linked":
				payload.Callers.ModelLinked = append(payload.Callers.ModelLinked, hc)
			default:
				payload.Callers.Possible = append(payload.Callers.Possible, hc)
			}
		}
		rows, total, err := r.HTTPUnresolvedForEndpoint(ctx, ep.Identity, unresolvedRepo, limit)
		if err != nil {
			return err
		}
		for _, c := range rows {
			payload.Unresolved = append(payload.Unresolved, toHTTPCaller(c))
		}
		payload.UnresolvedTotal = total
		payload.UnresolvedCapped = total > len(rows)

		kept, notFit, err := classifyCalls(ctx, r, matches[0])
		if err != nil {
			return err
		}
		for _, c := range notFit {
			payload.NotFitByMember[c.Repo]++
			if notFitRepo == "*" || notFitRepo == c.Repo {
				payload.NotFit = append(payload.NotFit, toHTTPCaller(c))
			}
		}
		payload.NotFitTotal = len(notFit)
		if unresolvedRepo != "" {
			kept = slices.DeleteFunc(kept, func(c storage.HTTPLinkCallRow) bool { return c.Repo != unresolvedRepo })
		}
		payload.NotRuledOutTotal = len(kept)
		for _, c := range kept {
			payload.NotRuledOutByMember[c.Repo]++
		}
		if limit > 0 && len(kept) > limit {
			kept = kept[:limit]
			payload.NotRuledOutCapped = true
		}
		for _, c := range kept {
			payload.NotRuledOut = append(payload.NotRuledOut, toHTTPCaller(c))
		}
		return nil
	})
	if err != nil {
		return w.httpLinksError(err), nil
	}
	text := renderHTTPCallers(payload)
	if payload.NotFound && symbol != "" && res.requested == "home" {
		text += "\nA handler lookup without repo searches only the home member; pass repo=\"*\" to search every member.\n"
	}
	return mcp.NewToolResultStructured(payload, text), nil
}

// classifyCalls reads the calls that are not linked to e but may concern it
// and sorts them into the cannot-be-ruled-out part and the visible-values-do-
// not-fit part: the storage query pre-filters and httpeval.Classify decides.
// Both are ordered by literal segments shared with the route (most first),
// then repo, file and line. It reads every member's candidates even when the
// request names one member (unresolved_repo): not_fit_total and
// not_fit_by_member count every member, which only classifying each call
// can decide, so the SQL cannot narrow by repo.
func classifyCalls(ctx context.Context, r *storage.HTTPLinkReader, e storage.HTTPLinkEndpointRow) (notRuledOut, notFit []storage.HTTPLinkCallRow, err error) {
	rows, err := r.NotRuledOutCandidates(ctx, e, "")
	if err != nil {
		return nil, nil, err
	}
	ep := httpeval.NotRuledOutEndpoint{Identity: e.Identity, Member: e.Repo, Methods: e.Methods,
		Template: e.Template, Norm: e.Norm, Language: e.Language}
	type scored struct {
		row   storage.HTTPLinkCallRow
		score int
	}
	var kept, fit []scored
	for _, c := range rows {
		call := httpeval.NotRuledOutCall{State: c.PathState, Patterns: c.PathPatterns, Closed: c.PathValues > 0, Method: c.Method, Outcome: c.Outcome,
			Endpoint: c.EndpointIdentity, Listed: c.ListsEndpoint, Placed: c.PlacedRepo}
		switch httpeval.Classify(call, ep) {
		case httpeval.AnswerNotRuledOut:
			kept = append(kept, scored{c, ep.SharedLiterals(call)})
		case httpeval.AnswerNotFit:
			fit = append(fit, scored{c, ep.SharedLiterals(call)})
		}
	}
	order := func(list []scored) []storage.HTTPLinkCallRow {
		sort.SliceStable(list, func(i, j int) bool {
			a, b := list[i], list[j]
			switch {
			case a.score != b.score:
				return a.score > b.score
			case a.row.Repo != b.row.Repo:
				return a.row.Repo < b.row.Repo
			case a.row.FilePath != b.row.FilePath:
				return a.row.FilePath < b.row.FilePath
			}
			return a.row.Line < b.row.Line
		})
		out := make([]storage.HTTPLinkCallRow, len(list))
		for i, k := range list {
			out[i] = k.row
		}
		return out
	}
	return order(kept), order(fit), nil
}

// matchRoute picks the endpoints a route (a template or a concrete path)
// and optional method name: those whose normalised route matches by the
// segment rule calls use (C# endpoints fold case) and whose methods allow
// the method (none listed: any). Endpoints equal to the route outright win
// over wildcard matches.
func matchRoute(eps []storage.HTTPLinkEndpointRow, method, route string) []storage.HTTPLinkEndpointRow {
	path := httpeval.Normalize(route)
	method = strings.ToUpper(method)
	var matches, exact []storage.HTTPLinkEndpointRow
	for _, e := range eps {
		if method != "" && len(e.Methods) > 0 && !containsString(e.Methods, method) {
			continue
		}
		fold := httpeval.FoldsCase(e.Language)
		if e.Norm == path || fold && strings.EqualFold(e.Norm, path) {
			exact = append(exact, e)
		}
		if httpeval.RouteMatches(path, e.Norm, fold) {
			matches = append(matches, e)
		}
	}
	if len(exact) > 0 {
		return exact
	}
	return matches
}

func toHTTPEndpoint(e storage.HTTPLinkEndpointRow) HTTPEndpoint {
	methods := e.Methods
	if methods == nil {
		methods = []string{}
	}
	return HTTPEndpoint{Identity: e.Identity, Repo: e.Repo, Methods: methods, Route: e.ShownTemplate, Handler: e.ShownHandler,
		ScipSymbol: e.HandlerScip, File: e.FilePath, Line: e.Line, FactsCommit: e.FactsCommit}
}

func toHTTPCaller(c storage.HTTPLinkCallRow) HTTPCaller {
	state := c.PathState
	if state == "" {
		state = "unresolved"
	}
	out := HTTPCaller{PathState: state, Repo: c.Repo, File: c.FilePath, Line: c.Line, Symbol: c.SymbolName, ScipSymbol: c.SymbolScip,
		Method: c.Method, URLExpr: c.URLExpr, Label: c.Outcome, Provenance: c.Provenance, ConfidenceClass: c.ConfidenceClass,
		Confidence: c.Confidence, Model: c.Model, ModelDigest: c.ModelDigest, Evidence: c.Evidence, ModelNote: c.ModelNote,
		Rank: c.Rank, ExternalHost: c.ExternalHost, FactsCommit: c.FactsCommit, Endpoint: c.EndpointIdentity}
	if state != "resolved" {
		out.PathSource, out.PathSourceName = c.PathSource, c.PathSourceName
	}
	out.PathValues = c.PathValues
	if len(c.PathPatterns) > 0 && (c.PathValues > 0 || state != "resolved") {
		out.PathPatterns = append([]string(nil), c.PathPatterns...)
		sort.Strings(out.PathPatterns)
	}
	if state == "partial" || state == "unresolved" {
		out.PathOpenReason = c.PathOpenReason
		if out.PathOpenReason == "" {
			out.PathOpenReason = "no_value_sets"
		}
	}
	switch c.Outcome {
	case "matched", "model_linked", "possible":
		out.Measured = measuredFor(c)
	}
	return out
}

// measuredFor is the measured precision of a linked call's label for the
// decider that produced it: http_rule is the rules decider, http_model the
// call's model and digest.
func measuredFor(c storage.HTTPLinkCallRow) *HTTPMeasured {
	e, ok := httplink.Precision(c.Provenance, c.Model, c.ModelDigest, c.Outcome)
	if !ok {
		return &HTTPMeasured{Status: "not_measured"}
	}
	p, lo, hi := e.Precision, e.Low, e.High
	return &HTTPMeasured{Precision: &p, N: e.N, Low: &lo, High: &hi, Source: e.Source}
}

// symbolHTTP reads the http block of get_symbol_context for the symbol with
// the SCIP id in member repo: the endpoints it serves and the calls it makes.
// A catalog read error is logged and leaves the block out; nil when the
// symbol does neither.
func (w *Workspace) symbolHTTP(ctx context.Context, repo, scip string) *SymbolHTTP {
	out := SymbolHTTP{Serves: []HTTPServed{}, Calls: []HTTPCaller{}}
	err := w.catalog.HTTPLinkSnapshot(ctx, func(r *storage.HTTPLinkReader) error {
		eps, err := r.HTTPLinkEndpointsByHandler(ctx, repo, scip)
		if err != nil {
			return err
		}
		for _, e := range eps {
			// Only a handler whose SCIP id is the symbol's serves from it;
			// the lookup also matches handler names.
			if e.HandlerScip != scip {
				continue
			}
			calls, err := r.HTTPLinkCallsToEndpoint(ctx, e.Identity)
			if err != nil {
				return err
			}
			_, unresolved, err := r.HTTPUnresolvedForEndpoint(ctx, e.Identity, "", 1)
			if err != nil {
				return err
			}
			kept, notFit, err := classifyCalls(ctx, r, e)
			if err != nil {
				return err
			}
			s := HTTPServed{Endpoint: toHTTPEndpoint(e), Counts: HTTPServedCounts{Unresolved: unresolved, NotRuledOut: len(kept), NotFit: len(notFit)}, Callers: []HTTPCaller{}}
			for _, c := range calls {
				switch c.Outcome {
				case "matched":
					s.Counts.Matched++
				case "model_linked":
					s.Counts.ModelLinked++
				default:
					s.Counts.Possible++
				}
			}
			sort.SliceStable(calls, func(i, j int) bool { return labelOrder(calls[i].Outcome) < labelOrder(calls[j].Outcome) })
			for _, c := range calls {
				if len(s.Callers) == servedCallerCap {
					break
				}
				s.Callers = append(s.Callers, toHTTPCaller(c))
			}
			out.Serves = append(out.Serves, s)
		}
		calls, err := r.HTTPLinkCallsBySymbol(ctx, repo, scip)
		if err != nil {
			return err
		}
		for _, c := range calls {
			out.Calls = append(out.Calls, toHTTPCaller(c))
		}
		if len(out.Serves) > 0 || len(out.Calls) > 0 {
			out.MembersWithoutFacts, err = r.HTTPLinkRunMembersWithoutFacts(ctx)
		}
		return err
	})
	if err != nil {
		slog.Warn("get_symbol_context: http links lookup failed", "member", repo, "error", err)
		return nil
	}
	if len(out.Serves) == 0 && len(out.Calls) == 0 {
		return nil
	}
	return &out
}

func labelOrder(label string) int {
	switch label {
	case "matched":
		return 0
	case "model_linked":
		return 1
	}
	return 2
}

func methodsText(methods []string) string {
	if len(methods) == 0 {
		return "ANY"
	}
	return strings.Join(methods, ",")
}

func endpointText(e HTTPEndpoint) string {
	return fmt.Sprintf("%s %s -> %s [%s] %s:%d (%s)", methodsText(e.Methods), e.Route, e.Handler, e.Repo, e.File, e.Line, e.Identity)
}

func callerText(c HTTPCaller) string {
	s := fmt.Sprintf("%s/%s:%d %s %s %s", c.Repo, c.File, c.Line, c.Symbol, c.Method, c.URLExpr)
	if c.PathState != "" {
		s += " [" + c.PathState
		if c.PathValues > 0 {
			s += fmt.Sprintf(" %d", c.PathValues)
		}
		if c.PathSource != "" {
			s += "; " + c.PathSource
			if c.PathSourceName != "" {
				s += " " + c.PathSourceName
			}
		}
		if c.PathOpenReason != "" {
			s += "; " + c.PathOpenReason
		}
		s += "]"
		if len(c.PathPatterns) > 0 {
			s += " " + strings.Join(c.PathPatterns, ", ")
		}
	}
	if c.ConfidenceClass != "" {
		s += " [" + c.ConfidenceClass
		if c.Confidence != nil {
			s += fmt.Sprintf(" %.2f", *c.Confidence)
		}
		s += "]"
	}
	if c.Endpoint != "" {
		s += " -> " + c.Endpoint
	}
	if c.Measured != nil {
		if c.Measured.Precision == nil {
			s += " not measured"
		} else {
			s += fmt.Sprintf(" measured %.2f [%.2f-%.2f] n=%d", *c.Measured.Precision, *c.Measured.Low, *c.Measured.High, c.Measured.N)
		}
	}
	if c.Rank > 0 {
		s += fmt.Sprintf(" (candidate rank %d)", c.Rank)
	}
	return s
}

// renderHTTPCallers is the text form of a callers answer.
func renderHTTPCallers(p HTTPCallersPayload) string {
	var b strings.Builder
	switch {
	case p.NotFound:
		b.WriteString("No endpoint found for that handler or route.\n")
	case p.Ambiguous:
		fmt.Fprintf(&b, "%d endpoints match; pass repo + method + route, or the handler's SCIP id:\n", len(p.Candidates))
		for _, e := range p.Candidates {
			fmt.Fprintf(&b, "  - %s\n", endpointText(e))
		}
	default:
		fmt.Fprintf(&b, "Endpoint: %s\n", endpointText(*p.Endpoint))
		for _, g := range []struct {
			label   string
			callers []HTTPCaller
		}{{"matched", p.Callers.Matched}, {"model_linked", p.Callers.ModelLinked}, {"possible", p.Callers.Possible}} {
			fmt.Fprintf(&b, "\nCallers, %s (%d):\n", g.label, len(g.callers))
			for _, c := range g.callers {
				fmt.Fprintf(&b, "  - %s\n", callerText(c))
			}
		}
		if p.UnresolvedTotal > 0 {
			if p.UnresolvedCapped {
				fmt.Fprintf(&b, "\nUnresolved calls that name this endpoint as a candidate (showing %d of %d; pass unresolved_repo for one member's full list):\n",
					len(p.Unresolved), p.UnresolvedTotal)
			} else {
				fmt.Fprintf(&b, "\nUnresolved calls that name this endpoint as a candidate (%d):\n", p.UnresolvedTotal)
			}
			for _, c := range p.Unresolved {
				fmt.Fprintf(&b, "  - %s\n", callerText(c))
			}
		}
	}
	if p.NotRuledOutTotal > 0 {
		b.WriteString(notRuledOutText(p))
	}
	if p.NotFitTotal > 0 {
		b.WriteString(notFitText(p))
	}
	for _, m := range p.MembersWithoutPathState {
		fmt.Fprintf(&b, "\n%s: re-index for path sources\n", m)
	}
	for _, m := range p.MembersWithoutValueSets {
		if !slices.Contains(p.MembersWithoutPathState, m) {
			fmt.Fprintf(&b, "\n%s: re-index for value sets\n", m)
		}
	}
	b.WriteString(linkRunNote(p.LinkRun, p.MembersWithoutFacts))
	return b.String()
}

// notFitText is the "Visible values do not fit" block of a callers answer.
func notFitText(p HTTPCallersPayload) string {
	var b strings.Builder
	fmt.Fprintf(&b, "\nVisible values do not fit (%d: %s):\n", p.NotFitTotal, memberCounts(p.NotFitByMember))
	b.WriteString("  These calls' values in their own member's code cannot reach this endpoint; they could still\n")
	b.WriteString("  reach it through a value set outside that code. Pass not_fit_repo=<member> to list them.\n")
	for _, c := range p.NotFit {
		endpoint := c.Endpoint
		c.Endpoint = ""
		line := callerText(c)
		if endpoint != "" {
			line += " -> " + c.Label + " " + endpoint
		}
		fmt.Fprintf(&b, "  - %s\n", line)
	}
	return b.String()
}

// memberCounts renders per-member counts, largest first, then by name.
func memberCounts(by map[string]int) string {
	members := make([]string, 0, len(by))
	for m := range by {
		members = append(members, m)
	}
	sort.Slice(members, func(i, j int) bool {
		a, c := members[i], members[j]
		if by[a] != by[c] {
			return by[a] > by[c]
		}
		return a < c
	})
	parts := make([]string, len(members))
	for i, m := range members {
		parts[i] = fmt.Sprintf("%s %d", m, by[m])
	}
	return strings.Join(parts, ", ")
}

// notRuledOutText is the "Cannot be ruled out" block of a callers answer.
func notRuledOutText(p HTTPCallersPayload) string {
	var b strings.Builder
	head := fmt.Sprintf("%d: %s", p.NotRuledOutTotal, memberCounts(p.NotRuledOutByMember))
	if p.NotRuledOutCapped {
		head += fmt.Sprintf("; showing %d", len(p.NotRuledOut))
	}
	fmt.Fprintf(&b, "\nCannot be ruled out (%s):\n", head)
	for _, c := range p.NotRuledOut {
		endpoint := c.Endpoint
		c.Endpoint = ""
		line := callerText(c)
		if endpoint != "" {
			line += " -> " + c.Label + " " + endpoint
		}
		fmt.Fprintf(&b, "  - %s\n", line)
	}
	fmt.Fprintf(&b, "This answer is not closed: %d calls may reach this endpoint and are not linked to it.\n", p.NotRuledOutTotal)
	b.WriteString("Follow each path source in the code, or pass unresolved_repo=<member> to list one member in full.\n")
	if !p.HostMapDeclared {
		b.WriteString("No host map is declared; declaring http_links.members narrows this list (docs/operations.md).\n")
	}
	return b.String()
}

// linkRunNote is the text form of the link run state and the members
// without HTTP facts.
func linkRunNote(run *LinkRunView, noFacts []string) string {
	var b strings.Builder
	for _, m := range noFacts {
		fmt.Fprintf(&b, "\n%s: no HTTP facts, re-index\n", m)
	}
	switch {
	case run == nil:
		b.WriteString("\n" + noLinkRunText + "\n")
	case run.Status != "completed":
		fmt.Fprintf(&b, "\nLatest link run %d (%s) %s", run.RunID, run.Trigger, run.Status)
		if run.Error != "" {
			fmt.Fprintf(&b, ": %s", run.Error)
		}
		if run.Counts == nil {
			b.WriteString("; there is no link set yet.\n")
		} else {
			b.WriteString("; showing the links of the last completed run.\n")
		}
	default:
		fmt.Fprintf(&b, "\nLink run %d (%s) completed %s.\n", run.RunID, run.Trigger, run.CompletedAt)
	}
	return b.String()
}

// renderSymbolHTTP is the text form of the http block of get_symbol_context.
func renderSymbolHTTP(h *SymbolHTTP) string {
	var b strings.Builder
	for _, s := range h.Serves {
		fmt.Fprintf(&b, "\nHTTP endpoint served: %s\n", endpointText(s.Endpoint))
		fmt.Fprintf(&b, "  callers: %d matched, %d model_linked, %d possible, %d unresolved candidates\n",
			s.Counts.Matched, s.Counts.ModelLinked, s.Counts.Possible, s.Counts.Unresolved)
		if s.Counts.NotRuledOut > 0 {
			fmt.Fprintf(&b, "  %d cannot be ruled out (get_http_links mode=callers lists them)\n", s.Counts.NotRuledOut)
		}
		if s.Counts.NotFit > 0 {
			fmt.Fprintf(&b, "  %d visible values do not fit (get_http_links mode=callers lists them with not_fit_repo)\n", s.Counts.NotFit)
		}
		for _, c := range s.Callers {
			fmt.Fprintf(&b, "  - %s %s\n", c.Label, callerText(c))
		}
		if total := s.Counts.Matched + s.Counts.ModelLinked + s.Counts.Possible; total > len(s.Callers) {
			fmt.Fprintf(&b, "  (showing %d of %d; get_http_links mode=callers lists all)\n", len(s.Callers), total)
		}
	}
	if len(h.Calls) > 0 {
		b.WriteString("\nHTTP calls made:\n")
		for _, c := range h.Calls {
			fmt.Fprintf(&b, "  - %s %s\n", c.Label, callerText(c))
		}
	}
	for _, m := range h.MembersWithoutFacts {
		fmt.Fprintf(&b, "\n%s: no HTTP facts, re-index\n", m)
	}
	return b.String()
}

// linkRepo validates the repo argument of dependencies and dependents: one
// workspace member, and a catalog to read.
func (w *Workspace) linkRepo(ctx context.Context, req mcp.CallToolRequest, home, mode string) (string, *mcp.CallToolResult) {
	if req.GetString("repo", "") == "" && home == "" {
		return "", mcp.NewToolResultError(fmt.Sprintf("get_http_links: mode %s needs 'repo', the member to look up", mode))
	}
	res, err := w.resolve(ctx, home, req.GetString("repo", ""))
	if err != nil {
		return "", mcp.NewToolResultError(err.Error())
	}
	if !res.single {
		return "", mcp.NewToolResultError(fmt.Sprintf("get_http_links: mode %s needs one member in 'repo', not every member", mode))
	}
	if w.catalog == nil {
		return "", mcp.NewToolResultError("get_http_links: this server has no workspace catalog")
	}
	return res.targets[0].slug, nil
}

// readRunHeader fills the link run and the members without facts of a graph
// answer inside its snapshot.
func readRunHeader(ctx context.Context, r *storage.HTTPLinkReader) (*LinkRunView, []string, error) {
	run, err := workspace.ReadHTTPLinkRunView(ctx, r)
	if err != nil {
		return nil, nil, err
	}
	noFacts, err := r.HTTPLinkRunMembersWithoutFacts(ctx)
	if err != nil {
		return nil, nil, err
	}
	if noFacts == nil {
		noFacts = []string{}
	}
	return run, noFacts, nil
}

func (w *Workspace) httpDependencies(ctx context.Context, req mcp.CallToolRequest, home string) (*mcp.CallToolResult, error) {
	repo, errRes := w.linkRepo(ctx, req, home, "dependencies")
	if errRes != nil {
		return errRes, nil
	}
	payload := HTTPDependenciesPayload{Mode: "dependencies", Repo: repo, Endpoints: []HTTPDependencyEndpoint{},
		External: []HTTPDependencyExternal{}, Unresolved: []HTTPDependencyUnresolved{}}
	err := w.catalog.HTTPLinkSnapshot(ctx, func(r *storage.HTTPLinkReader) error {
		var err error
		if payload.LinkRun, payload.MembersWithoutFacts, err = readRunHeader(ctx, r); err != nil {
			return err
		}
		calls, err := r.HTTPLinkCallsByRepo(ctx, repo)
		if err != nil {
			return err
		}
		var identities []string
		for _, c := range calls {
			if c.EndpointIdentity != "" {
				identities = append(identities, c.EndpointIdentity)
			}
			identities = append(identities, c.Candidates...)
		}
		rows, err := r.HTTPLinkEndpointsByIdentity(ctx, identities)
		if err != nil {
			return err
		}
		eps := make(map[string]HTTPEndpoint, len(rows))
		for _, e := range rows {
			eps[e.Identity] = toHTTPEndpoint(e)
		}
		groupOf, hostOf := map[string]int{}, map[string]int{}
		for _, c := range calls {
			switch c.Outcome {
			case "matched", "model_linked", "possible":
				ep, ok := eps[c.EndpointIdentity]
				if !ok {
					slog.Warn("get_http_links: linked call names an endpoint missing from the link set",
						"repo", c.Repo, "file", c.FilePath, "line", c.Line, "endpoint", c.EndpointIdentity)
					continue
				}
				i, seen := groupOf[c.EndpointIdentity]
				if !seen {
					payload.Endpoints = append(payload.Endpoints, HTTPDependencyEndpoint{Endpoint: ep, Calls: []HTTPCaller{}})
					i = len(payload.Endpoints) - 1
					groupOf[c.EndpointIdentity] = i
				}
				payload.Endpoints[i].Calls = append(payload.Endpoints[i].Calls, toHTTPCaller(c))
			case "external":
				i, seen := hostOf[c.ExternalHost]
				if !seen {
					payload.External = append(payload.External, HTTPDependencyExternal{Host: c.ExternalHost, Calls: []HTTPCaller{}})
					i = len(payload.External) - 1
					hostOf[c.ExternalHost] = i
				}
				payload.External[i].Calls = append(payload.External[i].Calls, toHTTPCaller(c))
			default:
				u := HTTPDependencyUnresolved{Call: toHTTPCaller(c), Candidates: []HTTPEndpoint{}}
				for _, id := range c.Candidates {
					if ep, ok := eps[id]; ok {
						u.Candidates = append(u.Candidates, ep)
					}
				}
				payload.Unresolved = append(payload.Unresolved, u)
			}
		}
		sortDependencyEndpoints(payload.Endpoints)
		sort.SliceStable(payload.External, func(i, j int) bool { return payload.External[i].Host < payload.External[j].Host })
		for i := range payload.Endpoints {
			cs := payload.Endpoints[i].Calls
			sort.SliceStable(cs, func(a, b int) bool { return labelOrder(cs[a].Label) < labelOrder(cs[b].Label) })
		}
		return nil
	})
	if err != nil {
		return w.httpLinksError(err), nil
	}
	return mcp.NewToolResultStructured(payload, renderHTTPDependencies(payload)), nil
}

// sortDependencyEndpoints orders endpoint groups by member, then route, then
// identity: the order the endpoint lookup uses.
func sortDependencyEndpoints(g []HTTPDependencyEndpoint) {
	sort.SliceStable(g, func(i, j int) bool {
		a, b := g[i].Endpoint, g[j].Endpoint
		if a.Repo != b.Repo {
			return a.Repo < b.Repo
		}
		if a.Route != b.Route {
			return a.Route < b.Route
		}
		return a.Identity < b.Identity
	})
}

func (w *Workspace) httpDependents(ctx context.Context, req mcp.CallToolRequest, home string) (*mcp.CallToolResult, error) {
	repo, errRes := w.linkRepo(ctx, req, home, "dependents")
	if errRes != nil {
		return errRes, nil
	}
	payload := HTTPDependentsPayload{Mode: "dependents", Repo: repo, Members: []HTTPDependentMember{}}
	err := w.catalog.HTTPLinkSnapshot(ctx, func(r *storage.HTTPLinkReader) error {
		var err error
		if payload.LinkRun, payload.MembersWithoutFacts, err = readRunHeader(ctx, r); err != nil {
			return err
		}
		members, unresolved, err := r.HTTPDependentCounts(ctx, repo)
		if err != nil {
			return err
		}
		for _, m := range members {
			payload.Members = append(payload.Members, HTTPDependentMember{Repo: m.Repo, Counts: linkedCounts(m.Counts)})
		}
		payload.UnresolvedCandidates = unresolved
		return nil
	})
	if err != nil {
		return w.httpLinksError(err), nil
	}
	return mcp.NewToolResultStructured(payload, renderHTTPDependents(payload)), nil
}

func (w *Workspace) httpMap(ctx context.Context) (*mcp.CallToolResult, error) {
	if w.catalog == nil {
		return mcp.NewToolResultError("get_http_links: this server has no workspace catalog"), nil
	}
	payload := HTTPMapPayload{Mode: "map", Edges: []HTTPMapEdge{}, Self: []HTTPMapSelf{}, External: []HTTPMapExternal{}, Unresolved: []HTTPMapUnresolved{}}
	err := w.catalog.HTTPLinkSnapshot(ctx, func(r *storage.HTTPLinkReader) error {
		var err error
		if payload.LinkRun, payload.MembersWithoutFacts, err = readRunHeader(ctx, r); err != nil {
			return err
		}
		m, err := r.HTTPServiceMap(ctx)
		if err != nil {
			return err
		}
		for _, e := range m.Edges {
			payload.Edges = append(payload.Edges, HTTPMapEdge{From: e.From, To: e.To, Counts: linkedCounts(e.Counts)})
		}
		for _, s := range m.Self {
			payload.Self = append(payload.Self, HTTPMapSelf{Repo: s.Repo, Counts: linkedCounts(s.Counts)})
		}
		for _, x := range m.External {
			payload.External = append(payload.External, HTTPMapExternal{From: x.From, Host: x.Host, Calls: x.Calls})
		}
		for _, u := range m.Unresolved {
			payload.Unresolved = append(payload.Unresolved, HTTPMapUnresolved{Repo: u.Repo, Calls: u.Calls})
		}
		return nil
	})
	if err != nil {
		return w.httpLinksError(err), nil
	}
	return mcp.NewToolResultStructured(payload, renderHTTPMap(payload)), nil
}

func linkedCounts(c storage.HTTPLabelCounts) HTTPLinkedCounts {
	return HTTPLinkedCounts{Matched: c.Matched, ModelLinked: c.ModelLinked, Possible: c.Possible}
}

func countsText(c HTTPLinkedCounts) string {
	return fmt.Sprintf("%d matched, %d model_linked, %d possible", c.Matched, c.ModelLinked, c.Possible)
}

// renderHTTPDependencies is the text form of a dependencies answer.
func renderHTTPDependencies(p HTTPDependenciesPayload) string {
	var b strings.Builder
	fmt.Fprintf(&b, "HTTP dependencies of %s: %d endpoints, %d external hosts, %d unresolved calls\n",
		p.Repo, len(p.Endpoints), len(p.External), len(p.Unresolved))
	for _, g := range p.Endpoints {
		fmt.Fprintf(&b, "\nEndpoint: %s\n", endpointText(g.Endpoint))
		for _, c := range g.Calls {
			fmt.Fprintf(&b, "  - %s %s\n", c.Label, callerText(c))
		}
	}
	for _, g := range p.External {
		fmt.Fprintf(&b, "\nExternal host %s:\n", g.Host)
		for _, c := range g.Calls {
			fmt.Fprintf(&b, "  - %s\n", callerText(c))
		}
	}
	if len(p.Unresolved) > 0 {
		b.WriteString("\nUnresolved calls (candidates in rank order):\n")
		for _, u := range p.Unresolved {
			fmt.Fprintf(&b, "  - %s\n", callerText(u.Call))
			for _, e := range u.Candidates {
				fmt.Fprintf(&b, "      candidate: %s\n", endpointText(e))
			}
		}
	}
	b.WriteString(linkRunNote(p.LinkRun, p.MembersWithoutFacts))
	return b.String()
}

// renderHTTPDependents is the text form of a dependents answer.
func renderHTTPDependents(p HTTPDependentsPayload) string {
	var b strings.Builder
	fmt.Fprintf(&b, "HTTP dependents of %s: %d members with linked or possible calls\n", p.Repo, len(p.Members))
	for _, m := range p.Members {
		fmt.Fprintf(&b, "  - %s: %s\n", m.Repo, countsText(m.Counts))
	}
	if p.UnresolvedCandidates > 0 {
		fmt.Fprintf(&b, "%d unresolved calls from other members name an endpoint of %s as a candidate\n", p.UnresolvedCandidates, p.Repo)
	}
	b.WriteString(linkRunNote(p.LinkRun, p.MembersWithoutFacts))
	return b.String()
}

// renderHTTPMap is the text form of a service map answer.
func renderHTTPMap(p HTTPMapPayload) string {
	var b strings.Builder
	fmt.Fprintf(&b, "HTTP service map: %d member pairs with linked or possible calls\n", len(p.Edges))
	for _, e := range p.Edges {
		fmt.Fprintf(&b, "  %s -> %s: %s\n", e.From, e.To, countsText(e.Counts))
	}
	for _, s := range p.Self {
		fmt.Fprintf(&b, "  %s -> itself: %s\n", s.Repo, countsText(s.Counts))
	}
	for _, x := range p.External {
		fmt.Fprintf(&b, "  %s -> external %s: %d calls\n", x.From, x.Host, x.Calls)
	}
	for _, u := range p.Unresolved {
		fmt.Fprintf(&b, "  %s: %d unresolved calls\n", u.Repo, u.Calls)
	}
	b.WriteString(linkRunNote(p.LinkRun, p.MembersWithoutFacts))
	return b.String()
}

// httpLinksError is the tool error for a failed catalog read; an unmigrated
// catalog gets the command that fixes it.
func (w *Workspace) httpLinksError(err error) *mcp.CallToolResult {
	if errors.Is(err, storage.ErrHTTPLinkTablesMissing) {
		return mcp.NewToolResultError(fmt.Sprintf("get_http_links: the workspace catalog has no HTTP link tables yet; run `lens migrate --workspace %s`", w.slug))
	}
	return mcp.NewToolResultError("get_http_links: " + err.Error())
}
