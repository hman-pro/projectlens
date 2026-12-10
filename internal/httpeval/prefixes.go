package httpeval

import (
	"math"
	"path"
	"regexp"
	"strings"

	"github.com/hman-pro/projectlens/internal/classifier"
)

// maxPrefixDepth bounds a router include chain.
const maxPrefixDepth = 8

// joinPrefix puts a router prefix in front of a route template.
func joinPrefix(prefix, tmpl string) string {
	switch {
	case prefix == "":
		return tmpl
	case tmpl == "" || tmpl == "/":
		return prefix
	}
	return strings.TrimRight(prefix, "/") + "/" + strings.TrimLeft(tmpl, "/")
}

// rnode is one router: a name in a file of a member. Django url modules and
// route registrations without a name use the empty name.
type rnode struct{ member, file, name string }

// redge is one include of child into parent. ok is false when the include's
// prefix is not a plain literal, which leaves the child uncomposed. replace is
// set for a Flask register_blueprint with url_prefix, which takes the place of
// the blueprint's own prefix instead of going in front of it.
type redge struct {
	parent  rnode
	prefix  string
	ok      bool
	replace bool
}

// rdecl is one declaration of a router name. The scope is the innermost
// symbol containing it (the whole file when none), so the same name declared
// in two methods of one file stays two routers.
type rdecl struct {
	start, end int
	prefix     string
	unknown    bool // the prefix is not a plain literal
}

type rgraph struct {
	decls  map[rnode][]rdecl
	in     map[rnode][]redge
	files  map[string][]FileText // member -> files
	routes map[rnode]bool        // nodes with routes registered on them
}

var (
	pyRouterDeclRe = regexp.MustCompile(`(?m)^[ \t]*(?:self\.)?(\w+)\s*(?::[^=\n]+)?=\s*[\w.]*?(Router|Blueprint)\(`)
	pyIncludeRe    = regexp.MustCompile(`\b([\w.]+)\.(include_router|register_blueprint)\(`)
	pyIncludeArgRe = regexp.MustCompile(`^include\(\s*["']([\w.]+)["']\s*\)$`)
	csGroupRe      = regexp.MustCompile(`\b(?:var\s+)?(\w+)\s*=\s*(\w+)\s*\.MapGroup\(`)
	csChainRe      = regexp.MustCompile(`^\s*\.\s*(\w+)\s*(?:<[^<>()]*>)?\s*\(`)
	kwPrefixRe     = regexp.MustCompile(`^(?:url_)?prefix\s*=\s*`)
)

// closeParen returns the index of the ")" matching the "(" at open, or -1.
func closeParen(text string, open int) int {
	depth := 0
	for i := open; i < len(text); i++ {
		switch text[i] {
		case '"', '\'', '`':
			i = skipString(text, i)
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

// kwPrefix reads the prefix=/url_prefix= argument: found says whether it is
// present, lit whether it is a plain string literal.
func kwPrefix(args []arg) (val string, found, lit bool) {
	for _, a := range args {
		if loc := kwPrefixRe.FindStringIndex(a.text); loc != nil {
			val, lit = literal(a.text[loc[1]:])
			return val, true, lit
		}
	}
	return "", false, false
}

func fileBase(p string) string {
	b := path.Base(p)
	return strings.TrimSuffix(b, path.Ext(b))
}

// composePrefixes returns eps with every route template prefixed by the
// routers it is mounted under. Only routes that can be placed without
// guessing change; ids never do.
func composePrefixes(files []FileText, eps []Endpoint) []Endpoint {
	g := &rgraph{
		decls: map[rnode][]rdecl{},
		in:    map[rnode][]redge{}, files: map[string][]FileText{}, routes: map[rnode]bool{},
	}
	for _, e := range eps {
		g.routes[rnode{e.Member, e.File, e.router}] = true
	}
	for _, f := range files {
		g.files[f.Member] = append(g.files[f.Member], f)
	}
	for _, f := range files {
		s := codeText(f)
		switch f.Language {
		case classifier.LangPython:
			g.pyDecls(f, s)
		case classifier.LangCSharp:
			g.csGroups(f, s)
		}
	}
	for _, f := range files {
		if f.Language == classifier.LangPython {
			g.pyIncludes(f, codeText(f))
		}
	}
	fileOf := map[[2]string]FileText{}
	for _, f := range files {
		fileOf[[2]string{f.Member, f.Path}] = f
	}
	out := make([]Endpoint, len(eps))
	copy(out, eps)
	for i, e := range out {
		if e.Language == classifier.LangGo {
			continue
		}
		if p := g.full(rnode{e.Member, e.File, e.router}, e.Line); p != "" {
			out[i].Template = joinPrefix(p, e.Template)
			out[i].Norm = Normalize(out[i].Template)
		}
	}
	return out
}

// codeText is f's text with its comments blanked out (offsets kept), so
// commented-out code never feeds the prefix graph.
func codeText(f FileText) srcText {
	s := newSrcText(f)
	switch f.Language {
	case classifier.LangPython:
		s.text = blankPyComments(s.text)
	case classifier.LangCSharp, classifier.LangGo:
		s.text = blankCComments(s.text)
	}
	return s
}

func (g *rgraph) pyDecls(f FileText, s srcText) {
	for _, m := range pyRouterDeclRe.FindAllStringSubmatchIndex(s.text, -1) {
		n := rnode{f.Member, f.Path, s.text[m[2]:m[3]]}
		args, ok := parseArgs(s.text, m[1]-1, 0)
		if !ok {
			continue
		}
		d := g.newDecl(f, s.line(m[2]))
		if v, found, lit := kwPrefix(args); found && !lit {
			d.unknown = true
		} else if found {
			d.prefix = v
		}
		g.decls[n] = append(g.decls[n], d)
	}
}

func (g *rgraph) csGroups(f FileText, s srcText) {
	for _, m := range csGroupRe.FindAllStringSubmatchIndex(s.text, -1) {
		n := rnode{f.Member, f.Path, s.text[m[2]:m[3]]}
		recv := rnode{f.Member, f.Path, s.text[m[4]:m[5]]}
		declLine := s.line(m[2])
		prefix, ok := "", true
		if len(g.decls[recv]) > 0 {
			prefix, ok = g.ownAt(recv, declLine)
		}
		pos := m[1] - 1 // the "(" of the first MapGroup
		first := true
		for pos >= 0 && pos < len(s.text) {
			end := closeParen(s.text, pos)
			if end < 0 {
				ok = false
				break
			}
			if first {
				first = false
				args, _ := parseArgs(s.text, pos, 1)
				if v, lit := literalArg(args); lit {
					prefix = joinPrefix(prefix, v)
				} else {
					ok = false
				}
			}
			cm := csChainRe.FindStringSubmatchIndex(s.text[end+1:])
			if cm == nil {
				break
			}
			open := end + 1 + cm[1] - 1
			if s.text[end+1+cm[2]:end+1+cm[3]] == "MapGroup" {
				args, _ := parseArgs(s.text, open, 1)
				if v, lit := literalArg(args); lit {
					prefix = joinPrefix(prefix, v)
				} else {
					ok = false
				}
			}
			pos = open
		}
		d := g.newDecl(f, declLine)
		d.prefix, d.unknown = prefix, !ok
		g.decls[n] = append(g.decls[n], d)
	}
}

func (g *rgraph) newDecl(f FileText, line int) rdecl {
	if sp, ok := f.Enclosing(line); ok {
		return rdecl{start: sp.Start, end: sp.End}
	}
	return rdecl{start: 0, end: math.MaxInt}
}

// ownAt is the own prefix of n for a use at line: the declarations whose
// scope holds the line, innermost first; without one, the file's declarations.
// ok is false when the candidates disagree or the prefix is not literal.
func (g *rgraph) ownAt(n rnode, line int) (string, bool) {
	var cand []rdecl
	for _, d := range g.decls[n] {
		if line < d.start || line > d.end {
			continue
		}
		if len(cand) == 0 || d.end-d.start < cand[0].end-cand[0].start {
			cand = []rdecl{d}
		} else if d.start == cand[0].start && d.end == cand[0].end {
			cand = append(cand, d)
		}
	}
	if len(cand) == 0 {
		cand = g.decls[n]
	}
	return agree(cand)
}

// nodeOwn is the own prefix of n when all its declarations agree.
func (g *rgraph) nodeOwn(n rnode) (string, bool) { return agree(g.decls[n]) }

func agree(ds []rdecl) (string, bool) {
	if len(ds) == 0 {
		return "", true
	}
	for _, d := range ds {
		if d.unknown || d.prefix != ds[0].prefix {
			return "", false
		}
	}
	return ds[0].prefix, true
}

func literalArg(args []arg) (string, bool) {
	if len(args) == 0 {
		return "", false
	}
	return literal(args[0].text)
}

// resolveChild finds the node a child expression names, or false when it is
// not exactly one.
func (g *rgraph) resolveChild(f FileText, expr string) (rnode, bool) {
	if !pyDottedRe.MatchString(expr) {
		return rnode{}, false
	}
	known := func(n rnode) bool { return len(g.decls[n]) > 0 || g.routes[n] }
	if i := strings.LastIndexByte(expr, '.'); i >= 0 {
		mod, name := expr[:i], expr[i+1:]
		mod = mod[strings.LastIndexByte(mod, '.')+1:]
		var found []rnode
		for _, c := range g.files[f.Member] {
			if fileBase(c.Path) == mod && known(rnode{f.Member, c.Path, name}) {
				found = append(found, rnode{f.Member, c.Path, name})
			}
		}
		return one(found)
	}
	if n := (rnode{f.Member, f.Path, expr}); known(n) {
		return n, true
	}
	var found []rnode
	for _, c := range g.files[f.Member] {
		if n := (rnode{f.Member, c.Path, expr}); len(g.decls[n]) > 0 {
			found = append(found, n)
		}
	}
	return one(found)
}

func one(ns []rnode) (rnode, bool) {
	if len(ns) != 1 {
		return rnode{}, false
	}
	return ns[0], true
}

func (g *rgraph) pyIncludes(f FileText, s srcText) {
	for _, m := range pyIncludeRe.FindAllStringSubmatchIndex(s.text, -1) {
		args, ok := parseArgs(s.text, m[1]-1, 0)
		if !ok || len(args) == 0 {
			continue
		}
		child, ok := g.resolveChild(f, args[0].text)
		if !ok {
			continue
		}
		v, found, lit := kwPrefix(args[1:])
		parent := rnode{f.Member, f.Path, lastSeg(s.text[m[2]:m[3]])}
		replace := found && s.text[m[4]:m[5]] == "register_blueprint"
		g.in[child] = append(g.in[child], redge{parent: parent, prefix: v, ok: !found || lit, replace: replace})
	}
	for _, m := range pyPathRe.FindAllStringIndex(s.text, -1) {
		args, ok := parseArgs(s.text, m[1]-1, 2)
		if !ok || len(args) < 2 {
			continue
		}
		pre, isLit := literal(args[0].text)
		im := pyIncludeArgRe.FindStringSubmatch(args[1].text)
		if !isLit || im == nil {
			continue
		}
		suffix := "/" + strings.ReplaceAll(im[1], ".", "/") + ".py"
		var found []rnode
		for _, c := range g.files[f.Member] {
			if strings.HasSuffix("/"+c.Path, suffix) {
				found = append(found, rnode{f.Member, c.Path, ""})
			}
		}
		if child, ok := one(found); ok {
			g.in[child] = append(g.in[child], redge{parent: rnode{f.Member, f.Path, ""}, prefix: pre, ok: true})
		}
	}
}

// full is the prefix the routes of n registered at line sit under: the own
// prefix when no include reaches the node, or when the includes disagree or
// cannot be followed.
func (g *rgraph) full(n rnode, line int) string {
	own, ok := g.ownAt(n, line)
	if !ok {
		return ""
	}
	if _, agreed := g.nodeOwn(n); !agreed {
		return own
	}
	p, ok := g.chain(n, 0, map[rnode]bool{})
	if !ok {
		return own
	}
	return p
}

// chain returns the full prefix of n through its include edges. ok is false
// when it is ambiguous, cyclic, too deep or runs through an unknown prefix.
func (g *rgraph) chain(n rnode, depth int, seen map[rnode]bool) (string, bool) {
	own, ok := g.nodeOwn(n)
	if !ok || depth > maxPrefixDepth || seen[n] {
		return "", false
	}
	edges := g.in[n]
	if len(edges) == 0 {
		return own, true
	}
	seen[n] = true
	defer delete(seen, n)
	var result string
	for i, e := range edges {
		if !e.ok {
			return "", false
		}
		pp, ok := g.chain(e.parent, depth+1, seen)
		if !ok {
			return "", false
		}
		p := joinPrefix(pp, e.prefix)
		if !e.replace {
			p = joinPrefix(p, own)
		}
		if i > 0 && p != result {
			return "", false
		}
		result = p
	}
	return result, true
}
