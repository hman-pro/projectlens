package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/mark3labs/mcp-go/mcp"

	"github.com/hman-pro/projectlens/internal/httpeval"
	"github.com/hman-pro/projectlens/internal/storage"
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
	case "dependencies", "dependents", "map":
		return mcp.NewToolResultError(fmt.Sprintf("get_http_links: mode %q is not implemented yet; only callers is available", mode)), nil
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
	method, unresolvedRepo := req.GetString("method", ""), req.GetString("unresolved_repo", "")

	payload := HTTPCallersPayload{Mode: "callers", Candidates: nil, Unresolved: []HTTPCaller{}, MembersWithoutFacts: []string{},
		Callers: HTTPCallersByLabel{Matched: []HTTPCaller{}, ModelLinked: []HTTPCaller{}, Possible: []HTTPCaller{}}}
	err = w.catalog.HTTPLinkSnapshot(ctx, func(r *storage.HTTPLinkReader) error {
		var err error
		if payload.LinkRun, err = readLinkRunView(ctx, r); err != nil {
			return err
		}
		if payload.MembersWithoutFacts, err = r.HTTPLinkRunMembersWithoutFacts(ctx); err != nil {
			return err
		}
		if payload.MembersWithoutFacts == nil {
			payload.MembersWithoutFacts = []string{}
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
		limit := unresolvedCap
		if unresolvedRepo != "" {
			limit = 0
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
		return nil
	})
	if err != nil {
		return mcp.NewToolResultError("get_http_links: " + err.Error()), nil
	}
	return mcp.NewToolResultStructured(payload, renderHTTPCallers(payload)), nil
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
		fold := e.Language == "csharp"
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
	return HTTPCaller{Repo: c.Repo, File: c.FilePath, Line: c.Line, Symbol: c.SymbolName, ScipSymbol: c.SymbolScip,
		Method: c.Method, URLExpr: c.URLExpr, Label: c.Outcome, Provenance: c.Provenance, ConfidenceClass: c.ConfidenceClass,
		Confidence: c.Confidence, Model: c.Model, ModelDigest: c.ModelDigest, Evidence: c.Evidence, ModelNote: c.ModelNote,
		Rank: c.Rank, ExternalHost: c.ExternalHost, FactsCommit: c.FactsCommit}
}

// readLinkRunView builds the LinkRunView inside a snapshot: status and error
// from the latest run row, counts, model and members from the latest
// completed one. It is nil before the first run.
func readLinkRunView(ctx context.Context, r *storage.HTTPLinkReader) (*LinkRunView, error) {
	latest, ok, err := r.LatestRun(ctx)
	if err != nil || !ok {
		return nil, err
	}
	done, hasDone := latest, latest.Status == "completed"
	if !hasDone {
		if done, hasDone, err = r.LatestCompletedRun(ctx); err != nil {
			return nil, err
		}
	}
	return linkRunView(latest, done, hasDone), nil
}

// linkRunView combines the latest run row with the latest completed one
// (done; hasDone false when there is none, so counts are absent). A summary
// that does not parse leaves its parts out.
func linkRunView(latest, done storage.HTTPLinkRun, hasDone bool) *LinkRunView {
	v := &LinkRunView{RunID: latest.ID, Trigger: latest.Trigger, Status: latest.Status,
		StartedAt: latest.StartedAt.UTC().Format(time.RFC3339), CompletedAt: latest.CompletedAt.UTC().Format(time.RFC3339)}
	var ls struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(latest.Summary, &ls); err == nil {
		v.Error = ls.Error
	}
	if !hasDone {
		return v
	}
	var ds struct {
		Counts  *LinkCounts           `json:"counts"`
		Model   *LinkModel            `json:"model"`
		Members map[string]LinkMember `json:"members"`
	}
	if err := json.Unmarshal(done.Summary, &ds); err != nil {
		slog.Warn("http link run summary unreadable", "run", done.ID, "error", err)
		return v
	}
	v.Counts, v.Model, v.Members = ds.Counts, ds.Model, ds.Members
	return v
}

// symbolHTTP reads the http block of get_symbol_context for the symbol with
// the SCIP id in member repo: the endpoints it serves and the calls it makes.
// A catalog read error is logged and leaves the block out; nil when the
// symbol does neither.
func (w *Workspace) symbolHTTP(ctx context.Context, repo, scip string) *SymbolHTTP {
	var out SymbolHTTP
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
			s := HTTPServed{Endpoint: toHTTPEndpoint(e), Counts: HTTPServedCounts{Unresolved: unresolved}, Callers: []HTTPCaller{}}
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
		return nil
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
	if c.ConfidenceClass != "" {
		s += " [" + c.ConfidenceClass
		if c.Confidence != nil {
			s += fmt.Sprintf(" %.2f", *c.Confidence)
		}
		s += "]"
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
		fmt.Fprintf(&b, "%d endpoints match; name one by its handler symbol:\n", len(p.Candidates))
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
	b.WriteString(linkRunNote(p.LinkRun, p.MembersWithoutFacts))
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
		b.WriteString("; showing the links of the last completed run.\n")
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
	return b.String()
}
