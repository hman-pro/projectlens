package httpeval

import (
	"fmt"
	"strings"
)

// DeciderPromptVersion versions what a model decider is sent beyond the
// facts: PromptMaterial and CallerMaterial's layout, and the autotrust
// question, instructions and criteria. It is part of the link step's
// decision cache key, so bump it whenever any of them changes and cached
// answers to the old prompt are asked again.
const DeciderPromptVersion = "1"

// noneOption describes the "none" option to a model decider.
const noneOption = "no listed endpoint matches"

// PromptMaterial is the material both model deciders get for a question
// (FR-013): the call-site excerpt, the wrapper excerpt when there is one, the
// caller member's config values and the numbered candidates in shortlist
// order, with none last as its own option.
//
// Every text it holds was redacted upstream (Caller and WrapperSite snippets
// and URL expressions by the corpus Redactor's Excerpt, config values by
// ReadConfig, endpoint display forms ShownTemplate/ShownHandler in
// Assemble); it redacts nothing again and reads no source. Files are shown
// by their member-relative path, with the member slug apart; candidate ids
// (member:file:line) are the option names a decider answers with.
func PromptMaterial(q Question) string {
	var b strings.Builder
	b.WriteString(CallerMaterial(q))

	b.WriteString("\nCandidates (answer with one id, or none)\n")
	for i, e := range q.Candidates {
		fmt.Fprintf(&b, "  %d. %s\n", i+1, e.ID())
		fmt.Fprintf(&b, "     %s %s\n", methodText(e.Method, "any method"), e.ShownTemplate)
		fmt.Fprintf(&b, "     member %s, file %s:%d, handler %s\n", e.Member, e.File, e.Line, shownHandler(e))
	}
	fmt.Fprintf(&b, "  %d. %s\n     %s\n", len(q.Candidates)+1, NoneChoice, noneOption)
	return b.String()
}

// CallerMaterial is the part of PromptMaterial before the candidate list:
// the caller, its resolved path, the call-site excerpt, the wrapper when
// there is one and the caller member's config values. It names no
// candidate, so it depends on the caller alone (with its config and
// resolved path), not on the shortlist.
func CallerMaterial(q Question) string {
	var b strings.Builder
	c := q.Caller

	b.WriteString("Caller\n")
	site(&b, c.Member, c.File, c.Line, c.Symbol)
	fmt.Fprintf(&b, "  language: %s\n", orDash(c.Language))
	fmt.Fprintf(&b, "  method: %s\n", methodText(c.Method, "(not read)"))
	fmt.Fprintf(&b, "  url expression: %s\n", c.URLExpr)
	if q.resolved != "" {
		// {} is the matcher's hole; {param} reads as a route template to a model
		// (qwen answered none on exact matches shown with {}).
		path := strings.ReplaceAll(q.resolved, "{}", "{param}")
		switch q.resolvedMode {
		case resolvedUnchecked:
			fmt.Fprintf(&b, "  resolved path: %s (host not found in config)\n", path)
		case resolvedTail:
			fmt.Fprintf(&b, "  path after an unresolved base: %s\n", path)
		default:
			fmt.Fprintf(&b, "  resolved path: %s\n", path)
		}
	}
	excerpt(&b, c.Snippet, c.SnippetStart)

	if w := c.Wrapper; w != nil {
		b.WriteString("\nWrapper (the caller passes its URL through this function's parameter)\n")
		site(&b, w.Member, w.File, w.Line, w.Symbol)
		fmt.Fprintf(&b, "  parameter: %s\n", w.Param)
		fmt.Fprintf(&b, "  url expression: %s\n", w.URLExpr)
		excerpt(&b, w.Snippet, w.SnippetStart)
	}

	fmt.Fprintf(&b, "\nConfig values (member %s)\n", c.Member)
	if len(q.Config) == 0 {
		b.WriteString("  (no config values)\n")
	}
	for _, v := range q.Config {
		fmt.Fprintf(&b, "  %s:%d %s = %s\n", v.File, v.Line, v.Key, v.Value)
	}
	return b.String()
}

// options are the answer ids of a question: the candidate ids in shortlist
// order, then none.
func options(q Question) []string {
	out := make([]string, 0, len(q.Candidates)+1)
	for _, e := range q.Candidates {
		out = append(out, e.ID())
	}
	return append(out, NoneChoice)
}

// shownHandler is the endpoint's display handler, or "(unknown)".
func shownHandler(e Endpoint) string {
	if e.ShownHandler == "" {
		return "(unknown)"
	}
	return e.ShownHandler
}

func site(b *strings.Builder, member, file string, line int, symbol string) {
	fmt.Fprintf(b, "  member: %s\n  file: %s\n  line: %d\n  symbol: %s\n", member, file, line, orDash(symbol))
}

// excerpt writes s with its lines numbered from start.
func excerpt(b *strings.Builder, s string, start int) {
	if s == "" {
		b.WriteString("  excerpt: (none)\n")
		return
	}
	b.WriteString("  excerpt:\n")
	for i, l := range strings.Split(s, "\n") {
		fmt.Fprintf(b, "    %4d | %s\n", start+i, l)
	}
}

func methodText(m, empty string) string {
	if m == "" {
		return empty
	}
	return m
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
