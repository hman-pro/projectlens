package httpeval

import (
	"regexp"
	"strings"

	"github.com/hman-pro/projectlens/internal/classifier"
)

var identRe = regexp.MustCompile(`[A-Za-z_]\w*`)

// usedIdentifiers lists the identifiers a URL expression reads, in order. Plain
// string literals contribute nothing; interpolated ones (Python f-strings, C#
// $"...") contribute the identifiers inside their braces. Identifiers after a
// "." are member accesses, not parameters, and are skipped.
func usedIdentifiers(lang, expr string) []string {
	var out []string
	add := func(s string, base int, whole string) {
		for _, m := range identRe.FindAllStringIndex(s, -1) {
			if at := base + m[0]; at > 0 && whole[at-1] == '.' {
				continue
			}
			out = append(out, s[m[0]:m[1]])
		}
	}
	i := 0
	for i < len(expr) {
		c := expr[i]
		if c == '"' || c == '\'' || c == '`' {
			end := skipString(expr, i)
			j := i
			for j > 0 && (isPrefixByte(expr[j-1])) {
				j--
			}
			prefix := expr[j:i]
			interp := (lang == classifier.LangPython && strings.ContainsAny(prefix, "fF")) ||
				(lang == classifier.LangCSharp && strings.Contains(prefix, "$"))
			if interp && end > i {
				inner := expr[i+1 : end]
				for k := 0; k < len(inner); k++ {
					if inner[k] != '{' {
						continue
					}
					if k+1 < len(inner) && inner[k+1] == '{' {
						k++
						continue
					}
					e := strings.IndexByte(inner[k:], '}')
					if e < 0 {
						e = len(inner) - k
					}
					add(inner[k+1:k+e], i+1+k+1, expr)
					k += e
				}
			}
			i = end + 1
			continue
		}
		if isIdentStart(c) {
			j := i
			for j < len(expr) && (isIdentStart(expr[j]) || expr[j] >= '0' && expr[j] <= '9') {
				j++
			}
			isPrefix := j < len(expr) && (expr[j] == '"' || expr[j] == '\'') && strings.Trim(expr[i:j], "fFrRbBuU") == ""
			if !isPrefix && !(i > 0 && expr[i-1] == '.') {
				out = append(out, expr[i:j])
			}
			i = j
			continue
		}
		i++
	}
	return out
}

func isPrefixByte(c byte) bool {
	return c == '$' || c == '@' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

func isIdentStart(c byte) bool {
	return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// splitTop splits s at sep outside strings and brackets (and outside angle
// brackets when angle is set, for C# generics).
func splitTop(s string, sep byte, angle bool) []string {
	var out []string
	depth, start := 0, 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '"', '\'', '`':
			i = skipString(s, i)
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			depth--
		case '<':
			if angle {
				depth++
			}
		case '>':
			if angle && depth > 0 {
				depth--
			}
		default:
			if s[i] == sep && depth == 0 {
				out = append(out, s[start:i])
				start = i + 1
			}
		}
	}
	if rest := s[start:]; strings.TrimSpace(rest) != "" {
		out = append(out, rest)
	}
	return out
}

// paramList returns the text between the parentheses of the parameter list.
func paramList(lang, sig string) (string, bool) {
	from := 0
	if lang == classifier.LangGo {
		sig = stripLeadingComments(sig)
	}
	if lang == classifier.LangGo && strings.HasPrefix(strings.TrimSpace(sig), "func (") {
		from = strings.Index(sig, "(") // receiver
		if _, end := matchParen(sig, from); end > 0 {
			from = end + 1
		}
	}
	open := strings.IndexByte(sig[from:], '(')
	if open < 0 {
		return "", false
	}
	open += from
	inner, end := matchParen(sig, open)
	if end < 0 {
		return inner, true // tolerate a truncated signature
	}
	return inner, true
}

// stripLeadingComments drops the doc comment (// lines and /* */ blocks) that
// Go symbol signatures start with, so parsing begins at the func keyword.
func stripLeadingComments(sig string) string {
	for {
		sig = strings.TrimSpace(sig)
		switch {
		case strings.HasPrefix(sig, "//"):
			i := strings.IndexByte(sig, '\n')
			if i < 0 {
				return ""
			}
			sig = sig[i+1:]
		case strings.HasPrefix(sig, "/*"):
			i := strings.Index(sig, "*/")
			if i < 0 {
				return ""
			}
			sig = sig[i+2:]
		default:
			return sig
		}
	}
}

// matchParen returns the text inside the "(" at s[open] and the index of the
// matching ")" (-1 when unterminated, with the rest of s as text).
func matchParen(s string, open int) (string, int) {
	depth := 0
	for i := open; i < len(s); i++ {
		switch s[i] {
		case '"', '\'', '`':
			i = skipString(s, i)
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return s[open+1 : i], i
			}
		}
	}
	return s[open+1:], -1
}

// paramNames reads parameter names from a symbol signature, in call order.
// Python self/cls and Go receivers are not parameters of a call.
func paramNames(lang, sig string) []string {
	inner, ok := paramList(lang, sig)
	if !ok {
		return nil
	}
	parts := splitTop(inner, ',', lang == classifier.LangCSharp)
	var names []string
	for i, p := range parts {
		p = strings.TrimSpace(p)
		switch lang {
		case classifier.LangPython:
			if p == "*" || p == "/" || p == "" {
				continue
			}
			p = strings.TrimLeft(p, "*")
			if k := strings.IndexAny(p, ":="); k >= 0 {
				p = p[:k]
			}
			p = strings.TrimSpace(p)
			if p == "" || len(names) == 0 && (p == "self" || p == "cls") {
				continue
			}
			names = append(names, p)
		case classifier.LangCSharp:
			if k := strings.Index(p, "="); k >= 0 {
				p = p[:k]
			}
			f := strings.Fields(p)
			if len(f) < 2 {
				continue
			}
			if i == 0 && f[0] == "this" {
				continue // extension receiver is not an argument of the call
			}
			names = append(names, f[len(f)-1])
		case classifier.LangGo:
			f := strings.Fields(p)
			switch {
			case len(f) >= 2:
				names = append(names, f[0])
			case len(f) == 1 && i < len(parts)-1:
				names = append(names, f[0])
			}
		}
	}
	return names
}

// wrapperParam reports the parameter of the call's enclosing symbol that its
// URL expression reads (the first, by position in the expression) and that
// parameter's position among the symbol's parameters.
func wrapperParam(rc RawCall) (param string, idx int, ok bool) {
	if rc.TopLevel || rc.Symbol.Signature == "" {
		return "", 0, false
	}
	names := paramNames(rc.Language, rc.Symbol.Signature)
	for _, id := range usedIdentifiers(rc.Language, rc.URLExpr) {
		for i, n := range names {
			if n == id {
				return n, i, true
			}
		}
	}
	return "", 0, false
}

// WrapperSymbolIDs returns the ids of symbols that wrap one of the calls.
func WrapperSymbolIDs(raw []RawCall) []int64 {
	seen := map[int64]bool{}
	var ids []int64
	for _, rc := range raw {
		if _, _, ok := wrapperParam(rc); ok && rc.Symbol.ID != 0 && !seen[rc.Symbol.ID] {
			seen[rc.Symbol.ID] = true
			ids = append(ids, rc.Symbol.ID)
		}
	}
	return ids
}

// BuildCallers turns raw calls into callers. A raw call whose URL reads a
// parameter of its enclosing symbol becomes one caller per call site of that
// symbol, with the argument bound to the parameter as URL expression; a raw
// call without parameter, without call sites, or whose call sites cannot be
// bound stays one caller of its own. Caller ids (member:file:line) are unique
// in the result: the first caller in raw-call order, then call-site order
// (file, line, symbol id), wins; later ones with the same id are dropped,
// and when one of them computes its values from another raw call the kept
// caller's value set is open (ambiguous_call). A call site reached only
// through an ambiguous edge has an open set too. Snippets and URL
// expressions are source code, so they pass through the corpus Redactor's
// Excerpt.
func BuildCallers(c *Corpus, raw []RawCall) []Caller {
	var out []Caller
	at := map[string]int{}        // caller id -> index in out
	source := map[string]string{} // caller id -> where its values come from
	add := func(cl Caller) {
		id, src := cl.ID(), valueSource(cl)
		i, dup := at[id]
		if !dup {
			at[id], source[id] = len(out), src
			out = append(out, cl)
			return
		}
		// One id, another raw call (another wrapper, or another URL
		// expression): the kept caller's values may be either's, so its
		// set is open rather than the first one's.
		if src != source[id] && out[i].Language != "go" {
			out[i].vals, out[i].vq = &ValueSet{Reason: ReasonAmbiguousCall}, nil
		}
	}
	for _, rc := range raw {
		cs, handled := wrapperCallers(c, rc)
		if handled {
			for _, cl := range cs {
				add(cl)
			}
			continue
		}
		add(rawCaller(c, rc))
	}
	return out
}

// valueSource names what a caller's values are computed from: its wrapper
// (symbol, file and URL expression) or, for a raw call, its URL expression.
// Two callers with one id and one source have the same values.
func valueSource(cl Caller) string {
	if w := cl.Wrapper; w != nil {
		return "w\x00" + w.File + "\x00" + w.SymbolScip + "\x00" + w.Symbol + "\x00" + w.URLExpr
	}
	return "r\x00" + cl.URLExpr
}

func rawCaller(c *Corpus, rc RawCall) Caller {
	cl := rawCallerBase(c, rc)
	cl.vq = &ValueQuery{File: rc.File, Arg: rc.urlPos}
	return cl
}

func rawCallerBase(c *Corpus, rc RawCall) Caller {
	name, scip := TopLevel, ""
	if !rc.TopLevel {
		name, scip = rc.Symbol.Name, rc.Symbol.Scip
	}
	snip, start := "", 0
	if f, ok := c.file(rc.Member, rc.File); ok {
		snip = c.Redactor.Excerpt(Snippet(f, rc.Line))
		start, _ = snippetBounds(f, rc.Line)
	}
	return Caller{Ref: rc.Ref, Language: rc.Language, Method: rc.Method,
		URLExpr: c.Redactor.Excerpt(rc.URLExpr), Symbol: name, SymbolScip: scip, Snippet: snip, SnippetStart: start}
}

// wrapperCallers returns the callers of a wrapper raw call; handled is false
// when the call is no wrapper or it has no call site. A call site whose
// argument cannot be found is still a caller, with an open value set.
func wrapperCallers(c *Corpus, rc RawCall) (out []Caller, handled bool) {
	param, idx, ok := wrapperParam(rc)
	if !ok {
		return nil, false
	}
	wf, ok := c.file(rc.Member, rc.File)
	if !ok {
		return nil, false
	}
	site := &WrapperSite{Ref: rc.Ref, Symbol: rc.Symbol.Name, SymbolScip: rc.Symbol.Scip, Param: param,
		URLExpr: c.Redactor.Excerpt(rc.URLExpr),
		Snippet: c.Redactor.Excerpt(Snippet(wf, rc.Line))}
	site.SnippetStart, _ = snippetBounds(wf, rc.Line)
	seen := map[int64]bool{}
	for _, cs := range c.CallersOf(rc.Member, rc.Symbol.ID) {
		if seen[cs.Caller.ID] {
			continue // several edges (ambiguous candidates) from one caller
		}
		cf, ok := c.file(cs.Member, cs.File)
		if !ok {
			continue
		}
		seen[cs.Caller.ID] = true
		handled = true
		w := *site
		line, expr, pos, bound := boundArgument(cf, cs, rc.Symbol.Name, param, idx)
		cl := Caller{Language: cf.Language, Method: rc.Method, Symbol: cs.Caller.Name, SymbolScip: cs.Caller.Scip, Wrapper: &w}
		switch {
		case bound && cs.Ambiguous && cf.Language != "go":
			// The edge is ambiguous: the call may reach another candidate of
			// the name, whose URL this wrapper's values do not show.
			cl.vals = &ValueSet{Reason: ReasonAmbiguousCall}
		case bound:
			cl.vq = &ValueQuery{File: rc.File, Arg: rc.urlPos,
				Bind: map[string]ArgRef{param: {File: cs.File, Pos: pos}}}
		default:
			// No call to the wrapper was found at the site: keep the caller
			// at the site's line, with the wrapper's own URL expression.
			line, expr = max(cs.Line, 1), rc.URLExpr
			cl.vals = &ValueSet{Reason: ReasonNoCallSite}
		}
		start, _ := snippetBounds(cf, line)
		cl.Ref = Ref{Member: cs.Member, File: cs.File, Line: line}
		cl.URLExpr = c.Redactor.Excerpt(expr)
		cl.Snippet, cl.SnippetStart = c.Redactor.Excerpt(Snippet(cf, line)), start
		out = append(out, cl)
	}
	return out, handled
}

// boundArgument finds the call of name at the call site and returns its line
// and the argument bound to param (by keyword, else by position idx), with the
// position of that argument's value. When the
// edge has no line, or the line holds no call, the first name( inside the
// caller's span is used.
func boundArgument(f FileText, cs CallSite, name, param string, idx int) (int, string, Pos, bool) {
	src := newSrcText(f)
	re := regexp.MustCompile(`\b` + regexp.QuoteMeta(name) + `\s*(?:<[^()]*>)?\s*\(`)
	spanLo, spanHi := cs.Caller.Start, cs.Caller.End
	if spanLo < 1 {
		spanLo = 1
	}
	if spanHi < 1 || spanHi > len(f.Lines) {
		spanHi = len(f.Lines)
	}
	if spanLo > spanHi {
		return 0, "", Pos{}, false
	}
	lo := func(line int) int { return src.starts[line-1] }
	hi := src.lineEnd(src.starts[spanHi-1])
	find := func(fromLine int) (int, int, bool) {
		m := re.FindStringIndex(src.text[lo(fromLine):hi])
		if m == nil {
			return 0, 0, false
		}
		return lo(fromLine) + m[0], lo(fromLine) + m[1] - 1, true
	}
	var start, open int
	var found bool
	if cs.Line >= spanLo && cs.Line <= spanHi {
		start, open, found = find(cs.Line)
	}
	if !found {
		start, open, found = find(spanLo)
	}
	if !found {
		return 0, "", Pos{}, false
	}
	args, _ := parseArgs(src.text, open, 0)
	kw := regexp.MustCompile(`^(\w+)\s*=[^=]`)
	if f.Language == classifier.LangCSharp {
		kw = regexp.MustCompile(`^(\w+)\s*:[^:]`)
	}
	line := src.line(start)
	for _, a := range args {
		if m := kw.FindStringSubmatch(a.text); m != nil && m[1] == param {
			rest := a.text[len(m[0])-1:]
			off := a.start + len(m[0]) - 1 + len(rest) - len(strings.TrimLeft(rest, " \t\r\n"))
			return line, collapse(strings.TrimSpace(rest)), src.pos(off), true
		}
	}
	if idx < len(args) && !kw.MatchString(args[idx].text) && args[idx].text != "" {
		return line, collapse(args[idx].text), src.pos(args[idx].start), true
	}
	return 0, "", Pos{}, false
}
