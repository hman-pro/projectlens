package httpeval

import (
	"regexp"
	"strings"
	"unicode"

	"github.com/hman-pro/projectlens/internal/classifier"
)

// pathConsts maps the names a member's source gives to path-shaped string
// constants (a plain literal starting with "/") to their values. A name bound
// to two different values is ambiguous and never resolves.
//
// Partial entries (a constant built from an interpolation or a concatenation
// whose literal parts hold a "/") live apart: only refsIn, which feeds
// shortlist scoring, reads them; lookup never does.
type pathConsts struct {
	vals    map[string]string
	amb     map[string]bool
	part    map[string][]string
	partAmb map[string]bool
}

func newPathConsts() *pathConsts {
	return &pathConsts{vals: map[string]string{}, amb: map[string]bool{}, part: map[string][]string{}, partAmb: map[string]bool{}}
}

// mediaFamilies are the first segments of media types ("application/json"),
// which a relative path constant is never.
var mediaFamilies = map[string]bool{"application": true, "text": true, "image": true, "audio": true, "video": true,
	"multipart": true, "font": true, "model": true, "message": true}

// isPathValue reports whether a plain literal is path-shaped: it starts with
// "/", or is a relative path (a "/" inside, no whitespace, no "://", and not a
// media type).
func isPathValue(val string) bool {
	if strings.HasPrefix(val, "/") {
		return true
	}
	if !strings.Contains(val, "/") || strings.Contains(val, "://") || strings.IndexFunc(val, unicode.IsSpace) >= 0 {
		return false
	}
	return !mediaFamilies[strings.ToLower(val[:strings.Index(val, "/")])]
}

// addPartial records the literal parts of an interpolated or concatenated
// value when one holds a "/" and another part is opaque.
func (p *pathConsts) addPartial(key, expr string) {
	parts := parseExpr(strings.TrimSpace(expr))
	var lits []string
	opaque, slash := false, false
	for _, pt := range parts {
		switch {
		case pt.isExpr:
			opaque = true
		case pt.lit != "":
			lits = append(lits, pt.lit)
			slash = slash || strings.Contains(pt.lit, "/")
		}
	}
	if !opaque || !slash {
		return
	}
	if old, ok := p.part[key]; ok && strings.Join(old, "\x00") != strings.Join(lits, "\x00") {
		p.partAmb[key] = true
		return
	}
	p.part[key] = lits
}

func (p *pathConsts) add(key, val string) {
	if !isPathValue(val) {
		return
	}
	if old, ok := p.vals[key]; ok && old != val {
		p.amb[key] = true
		return
	}
	p.vals[key] = val
}

var (
	pyAssign     = regexp.MustCompile(`^([A-Za-z_]\w*)\s*(?::\s*[^=]+?)?\s*=\s*`)
	pyClass      = regexp.MustCompile(`^class\s+([A-Za-z_]\w*)`)
	pyDef        = regexp.MustCompile(`^(?:async\s+)?def\s`)
	pyCall       = regexp.MustCompile(`^[A-Za-z_][\w.]*\(`)
	constClassRe = regexp.MustCompile(`\bclass\s+([A-Za-z_]\w*)`)
	csConst      = regexp.MustCompile(`\b(?:const\s+string|static\s+readonly\s+string)\s+([A-Za-z_]\w*)\s*=\s*"([^"]*)"\s*;`)
	csProp       = regexp.MustCompile(`\bstring\s+([A-Za-z_]\w*)\s*\{\s*get;(?:\s*(?:init|set);)?\s*\}\s*=\s*"([^"]*)"\s*;`)
	// csPartial: a class-level string built from an interpolation or a
	// concatenation, or an expression-bodied property (never a plain local).
	csPartial = regexp.MustCompile(`(?:\b(?:const|static|readonly)\s+(?:\w+\s+)*string\s+([A-Za-z_]\w*)\s*=\s*|\bstring\s+([A-Za-z_]\w*)\s*(?:=>|\{\s*get\s*=>)\s*)(.+?)\s*;`)
	kwArg     = regexp.MustCompile(`^([A-Za-z_]\w*)\s*=\s*`)
)

// buildPathConsts builds one table per member from its Python and C# files.
func buildPathConsts(files []FileText) map[string]*pathConsts {
	out := map[string]*pathConsts{}
	for _, f := range files {
		p := out[f.Member]
		if p == nil {
			p = newPathConsts()
			out[f.Member] = p
		}
		switch f.Language {
		case classifier.LangPython:
			p.addPython(f)
		case classifier.LangCSharp:
			p.addCSharp(f)
		}
	}
	return out
}

func (p *pathConsts) addCSharp(f FileText) {
	class := ""
	for _, l := range f.Lines {
		if m := constClassRe.FindStringSubmatch(l); m != nil {
			class = m[1]
		}
		for _, re := range []*regexp.Regexp{csConst, csProp} {
			for _, m := range re.FindAllStringSubmatch(l, -1) {
				if class != "" {
					p.add(class+"."+m[1], m[2])
				}
				p.add(m[1], m[2])
			}
		}
		for _, m := range csPartial.FindAllStringSubmatch(l, -1) {
			name := m[1] + m[2]
			if class != "" {
				p.addPartial(class+"."+name, m[3])
			}
			p.addPartial(name, m[3])
		}
	}
}

type pyScope struct {
	indent int
	class  string // empty for a def
}

func (p *pathConsts) addPython(f FileText) {
	s := newSrcText(f)
	s.text = blankPyComments(s.text)
	var stack []pyScope
	inside := linesInsideBrackets(s)
	for i, l := range f.Lines {
		if inside[i] {
			continue // a continuation line of a multi-line bracket, never a statement
		}
		body := strings.TrimLeft(l, " \t")
		if body == "" || strings.HasPrefix(body, "#") {
			continue
		}
		indent := len(l) - len(body)
		for len(stack) > 0 && stack[len(stack)-1].indent >= indent {
			stack = stack[:len(stack)-1]
		}
		if m := pyClass.FindStringSubmatch(body); m != nil {
			stack = append(stack, pyScope{indent, m[1]})
			continue
		}
		if pyDef.MatchString(body) {
			stack = append(stack, pyScope{indent, ""})
			continue
		}
		class := ""
		if len(stack) > 0 {
			if stack[len(stack)-1].class == "" {
				continue // inside a function body
			}
			class = stack[len(stack)-1].class
		}
		m := pyAssign.FindStringSubmatch(body)
		if m == nil {
			continue
		}
		name := m[1]
		off := s.starts[i] + indent + len(m[0])
		rest := s.text[off:]
		add := func(key, val string) {
			if class != "" {
				p.add(class+"."+key, val)
			}
			p.add(key, val)
		}
		// partial keeps a single-line interpolated or concatenated value.
		partial := func() {
			if i+1 < len(inside) && inside[i+1] {
				return // continues on the next line
			}
			expr := stripPyComment(l[indent+len(m[0]):])
			if class != "" {
				p.addPartial(class+"."+name, expr)
			}
			p.addPartial(name, expr)
		}
		switch {
		case rest != "" && (rest[0] == '"' || rest[0] == '\''):
			end := skipString(rest, 0)
			lineRest := l[indent+len(m[0]):]
			tail := ""
			if end+1 <= len(lineRest) {
				tail = strings.TrimSpace(lineRest[end+1:])
			}
			if end < len(lineRest) && rest[end] == rest[0] && (tail == "" || strings.HasPrefix(tail, "#")) {
				add(name, rest[1:end])
			} else {
				partial()
			}
		case pyCall.MatchString(rest):
			open := off + strings.IndexByte(rest, '(')
			args, ok := parseArgs(s.text, open, 0)
			if !ok {
				continue
			}
			for _, a := range args {
				if k := kwArg.FindStringSubmatch(a.text); k != nil {
					if v, ok := literal(strings.TrimSpace(a.text[len(k[0]):])); ok {
						add(name+"."+k[1], v)
					}
				}
			}
		case rest != "" && rest[0] == '{':
			args, ok := parseArgs(s.text, off, 0)
			if !ok {
				continue
			}
			for _, a := range args {
				if a.text == "" || (a.text[0] != '"' && a.text[0] != '\'') {
					continue
				}
				end := skipString(a.text, 0)
				k, ok := literal(a.text[:end+1])
				if !ok {
					continue
				}
				after := strings.TrimSpace(a.text[end+1:])
				if !strings.HasPrefix(after, ":") {
					continue
				}
				if v, ok := literal(strings.TrimSpace(after[1:])); ok {
					add(name+`["`+k+`"]`, v)
				}
			}
		default:
			partial()
		}
	}
}

// stripPyComment drops a trailing "# comment" outside strings.
func stripPyComment(s string) string {
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '"', '\'':
			i = skipString(s, i)
		case '#':
			return strings.TrimSpace(s[:i])
		}
	}
	return strings.TrimSpace(s)
}

// candidates are the table keys an expression may name, most specific first.
func constCandidates(expr string) []string {
	e := strings.TrimSpace(expr)
	for _, pre := range []string{"self.", "cls.", "this."} {
		if strings.HasPrefix(e, pre) {
			e = e[len(pre):]
			break
		}
	}
	e = strings.ReplaceAll(e, "'", `"`)
	out := []string{e}
	if segs := strings.Split(e, "."); len(segs) >= 3 {
		out = append(out, strings.Join(segs[len(segs)-2:], "."))
	}
	return out
}

// lookup resolves a constant reference to its path value. Partial entries are
// never consulted.
func (p *pathConsts) lookup(expr string) (string, bool) {
	if p == nil {
		return "", false
	}
	for _, k := range constCandidates(expr) {
		if p.amb[k] {
			return "", false
		}
		if v, ok := p.vals[k]; ok {
			return v, true
		}
	}
	return "", false
}

// refValues is lookup extended with partial entries: the literal parts of a
// partial constant. A key with both a full and a partial value is ambiguous.
func (p *pathConsts) refValues(expr string) []string {
	for _, k := range constCandidates(expr) {
		v, full := p.vals[k]
		lits, part := p.part[k]
		if p.amb[k] || p.partAmb[k] || full && part {
			return nil
		}
		if full {
			return []string{v}
		}
		if part {
			return lits
		}
	}
	return nil
}

var refChain = regexp.MustCompile(`^[A-Za-z_]\w*(?:\.[A-Za-z_]\w*)*(?:\[\s*(?:"[^"]*"|'[^']*')\s*\])*`)

// refsIn returns the values of every constant named anywhere inside expr, in
// order of appearance. String literals are skipped.
func (p *pathConsts) refsIn(expr string) []string {
	if p == nil {
		return nil
	}
	var out []string
	for i := 0; i < len(expr); {
		c := expr[i]
		switch {
		case c == '"' || c == '\'' || c == '`':
			i = skipString(expr, i) + 1
		case c == '_' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z':
			m := refChain.FindString(expr[i:])
			out = append(out, p.refValues(m)...)
			i += len(m)
		default:
			i++
		}
	}
	return out
}

// linesInsideBrackets reports, per line, whether the line starts inside an
// open (, [ or { opened on an earlier line. Strings and comments are skipped.
func linesInsideBrackets(s srcText) []bool {
	out := make([]bool, len(s.starts))
	depth, line := 0, 0
	for i := 0; i < len(s.text); i++ {
		for line+1 < len(s.starts) && s.starts[line+1] <= i {
			line++
			out[line] = depth > 0
		}
		switch c := s.text[i]; c {
		case '"', '\'':
			i = skipString(s.text, i)
		case '#':
			i = s.lineEnd(i) - 1
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			if depth > 0 {
				depth--
			}
		}
	}
	for line+1 < len(s.starts) {
		line++
		out[line] = depth > 0
	}
	return out
}

// assignLine matches `[var|Type] name [: T] [op]= expr`; group 2 is a compound operator.
var assignLine = regexp.MustCompile(`^\s*(?:(?:var|[A-Za-z_][\w<>\[\],.?]*)\s+)?([A-Za-z_]\w*)\s*(?::\s*[\w\[\], .]+?)?\s*([+\-*/|&?]*)=\s*([^=>].*)$`)

var bareName = regexp.MustCompile(`^[A-Za-z_]\w*$`)

// localPathTexts finds, for every bare name in the caller's URL expression,
// the one assignment to it (`name = expr`, `var name = expr`, `T name = expr`)
// on a line before the call inside the caller's enclosing symbol, and keeps
// the literal text of that expression's string literals plus the values of the
// constants it names. A name assigned zero times or twice has no entry. The
// result only feeds shortlist scoring.
func localPathTexts(f FileText, c Caller) map[string][]string {
	sym, ok := f.Enclosing(c.Line)
	if !ok {
		return nil
	}
	names := map[string]bool{}
	for _, pt := range parseExpr(strings.TrimSpace(c.URLExpr)) {
		if name := strings.TrimSpace(pt.expr); pt.isExpr && bareName.MatchString(name) {
			names[name] = true
		}
	}
	if len(names) == 0 {
		return nil
	}
	assigned := map[string][]string{} // a compound assignment counts as an extra one
	for ln := sym.Start; ln < c.Line && ln <= len(f.Lines); ln++ {
		if ln < 1 {
			continue
		}
		l := f.Lines[ln-1]
		if t := strings.TrimSpace(l); strings.HasPrefix(t, "//") || strings.HasPrefix(t, "#") {
			continue
		}
		m := assignLine.FindStringSubmatch(l)
		if m == nil || !names[m[1]] {
			continue
		}
		e := strings.TrimRight(strings.TrimSpace(m[3]), "; \t")
		assigned[m[1]] = append(assigned[m[1]], e)
		if m[2] != "" {
			assigned[m[1]] = append(assigned[m[1]], e)
		}
	}
	var out map[string][]string
	for name, exprs := range assigned {
		if len(exprs) != 1 {
			continue
		}
		var texts []string
		for _, ep := range parseExpr(exprs[0]) {
			if ep.isExpr {
				texts = append(texts, c.consts.refsIn(ep.expr)...)
			} else if ep.lit != "" {
				texts = append(texts, ep.lit)
			}
		}
		if out == nil {
			out = map[string][]string{}
		}
		out[name] = texts
	}
	return out
}

// blankPyComments replaces `#` comments outside string literals with spaces,
// keeping every byte offset.
func blankPyComments(t string) string {
	b := []byte(t)
	for i := 0; i < len(b); i++ {
		switch b[i] {
		case '"', '\'':
			i = skipString(t, i)
		case '#':
			for ; i < len(b) && b[i] != '\n'; i++ {
				b[i] = ' '
			}
		}
	}
	return string(b)
}
