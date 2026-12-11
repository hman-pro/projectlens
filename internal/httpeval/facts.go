package httpeval

import (
	"regexp"
	"sort"
	"strings"
)

// ExtractorVersion names the extraction, resolution and identity rules the
// stored facts were built with; RedactorVersion the redaction rules. Bump
// either when its rules change, so stored facts are re-extracted.
const (
	ExtractorVersion = "3"
	RedactorVersion  = "1"
)

// FactsVersion is the version stored with a member's facts.
func FactsVersion() string { return ExtractorVersion + "." + RedactorVersion }

// FactEndpoint is one member endpoint after folding by EndpointKey. Template,
// Norm and Handler are raw source text, for matching only; ShownTemplate and
// ShownHandler are their redacted display forms. Methods is sorted,
// upper-case and deduplicated; empty means any method. File and Line are
// display fields (the first folded record by file and line).
type FactEndpoint struct {
	Key                         string
	Methods                     []string
	Language                    string
	Template, Norm, Handler     string
	ShownTemplate, ShownHandler string
	HandlerScip                 string
	File                        string
	Line                        int
}

// FactsMetrics counts what ExtractFacts read, kept, folded and redacted.
type FactsMetrics struct {
	FilesRead, FilesSkippedChanged, FilesSkippedMissing int
	EndpointsExtracted, Endpoints, EndpointsFolded      int
	Calls, ConfigKept, ConfigDropped                    int
	Redaction                                           RedactionCounts
}

// MemberFacts is what the indexer stores for one member and the workspace
// link step reads: folded endpoints, prepared callers (Res set, redacted,
// SymbolScip set) and the config values as ReadConfig kept them (redacted).
type MemberFacts struct {
	Endpoints []FactEndpoint
	Calls     []Caller
	Config    []ConfigValue
	Metrics   FactsMetrics
}

// ExtractFacts extracts the HTTP facts of a corpus, which must hold a single
// member (FactEndpoint carries no member, so endpoints of several members
// could not be told apart). Endpoints fold by EndpointKey; callers are
// prepared at extraction and sorted by id. Nothing depends on the member
// slug, so a corpus loaded with slug "" gives the same facts.
func ExtractFacts(c *Corpus, src ValueSource) MemberFacts {
	eps, _, _, callers := extractAll(c, src)
	fs := MemberFacts{Endpoints: foldEndpoints(c.Files, eps), Calls: callers}
	sort.SliceStable(fs.Calls, func(i, j int) bool { return fs.Calls[i].ID() < fs.Calls[j].ID() })
	fs.Config = append([]ConfigValue(nil), c.Config...)
	fs.Metrics = FactsMetrics{
		FilesRead:           len(c.Files),
		FilesSkippedChanged: c.Stats.FilesSkippedChanged,
		FilesSkippedMissing: c.Stats.FilesSkippedMissing,
		EndpointsExtracted:  len(eps),
		Endpoints:           len(fs.Endpoints),
		EndpointsFolded:     len(eps) - len(fs.Endpoints),
		Calls:               len(fs.Calls),
		ConfigKept:          len(fs.Config),
		ConfigDropped:       c.Stats.ConfigDropped,
		Redaction:           c.Redactor.Counts(),
	}
	return fs
}

// foldEndpoints folds endpoints with one key in one member: methods are
// unioned (a record accepting any method makes the endpoint "any"), and the
// first record by file and line gives the display and matching fields. The
// result is sorted by file, line and key.
func foldEndpoints(files []FileText, eps []Endpoint) []FactEndpoint {
	type group struct {
		first Endpoint
		any   bool
		meths map[string]bool
	}
	groups := map[[2]string]*group{}
	var order [][2]string
	for _, e := range eps {
		k := [2]string{e.Member, EndpointKey(e)}
		g, ok := groups[k]
		if !ok {
			g = &group{first: e, meths: map[string]bool{}}
			groups[k] = g
			order = append(order, k)
		} else if e.File < g.first.File || (e.File == g.first.File && e.Line < g.first.Line) {
			g.first = e
		}
		if e.Method == "" {
			g.any = true
		} else {
			g.meths[strings.ToUpper(e.Method)] = true
		}
	}
	syms := symbolsByName(files)
	fileOf := map[[2]string]FileText{}
	for _, f := range files {
		fileOf[[2]string{f.Member, f.Path}] = f
	}
	out := make([]FactEndpoint, 0, len(order))
	for _, k := range order {
		g := groups[k]
		e := g.first
		fe := FactEndpoint{
			Key: k[1], Language: e.Language,
			Template: e.Template, Norm: e.Norm, Handler: e.Handler,
			ShownTemplate: e.ShownTemplate, ShownHandler: e.ShownHandler,
			HandlerScip: handlerScip(syms[e.Member], fileOf[[2]string{e.Member, e.File}], e),
			File:        e.File, Line: e.Line,
		}
		if !g.any {
			for m := range g.meths {
				fe.Methods = append(fe.Methods, m)
			}
			sort.Strings(fe.Methods)
		}
		out = append(out, fe)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].File != out[j].File {
			return out[i].File < out[j].File
		}
		if out[i].Line != out[j].Line {
			return out[i].Line < out[j].Line
		}
		return out[i].Key < out[j].Key
	})
	return out
}

// fileSymbol is a symbol span with the file it is in.
type fileSymbol struct {
	file string
	span SymbolSpan
}

// symbolsByName indexes the corpus symbols by member and name.
func symbolsByName(files []FileText) map[string]map[string][]fileSymbol {
	out := map[string]map[string][]fileSymbol{}
	for _, f := range files {
		byName := out[f.Member]
		if byName == nil {
			byName = map[string][]fileSymbol{}
			out[f.Member] = byName
		}
		for _, s := range f.Symbols {
			byName[s.Name] = append(byName[s.Name], fileSymbol{f.Path, s})
		}
	}
	return out
}

// handlerScip is the SCIP id of an endpoint's handler symbol (research R3,
// Ruling R-g), "" when none is certain:
//   - an anonymous Go handler: the innermost symbol of the endpoint's file
//     holding the route line (the enclosing function);
//   - otherwise the member symbols named like the handler text's last
//     segment, those in the endpoint's own file preferred. A handler named by
//     an argument (Go, Python add_api_route) needs a unique match: unique in
//     the own file, else unique in the member. A decorated or enclosing
//     handler (C#, Python decorators, Django) takes a unique own-file
//     symbol, else among several in the own file the innermost holding the
//     route line, else the nearest starting at or after it; with none in the
//     own file, a unique member symbol.
//
// Top-level code has no handler symbol.
func handlerScip(byName map[string][]fileSymbol, f FileText, e Endpoint) string {
	if e.anon {
		if s, ok := f.Enclosing(e.Line); ok {
			return s.Scip
		}
		return ""
	}
	if e.Handler == TopLevel {
		return ""
	}
	name := handlerName(e.Handler)
	if name == "" {
		return ""
	}
	all := byName[name]
	var own []SymbolSpan
	for _, s := range all {
		if s.file == e.File {
			own = append(own, s.span)
		}
	}
	switch {
	case len(own) == 1:
		return own[0].Scip
	case len(own) > 1 && !e.byArg:
		return pickOwn(own, e.Line).Scip
	case len(own) == 0 && len(all) == 1:
		return all[0].span.Scip
	}
	return ""
}

// pickOwn picks among same-named symbols of one file: the innermost span
// holding line, else the nearest starting at or after it, else none.
func pickOwn(cands []SymbolSpan, line int) SymbolSpan {
	f := FileText{Symbols: cands}
	if s, ok := f.Enclosing(line); ok {
		return s
	}
	var best SymbolSpan
	found := false
	for _, s := range cands {
		if s.Start >= line && (!found || s.Start < best.Start) {
			best, found = s, true
		}
	}
	return best
}

var handlerSepRe = regexp.MustCompile(`::|[./\s]+`)

// handlerName is the last name segment of a handler text: split on ".",
// "::", "/" and whitespace, with "()" stripped.
func handlerName(h string) string {
	parts := handlerSepRe.Split(strings.TrimSpace(h), -1)
	return strings.ReplaceAll(parts[len(parts)-1], "()", "")
}
