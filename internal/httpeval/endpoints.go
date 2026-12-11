package httpeval

import (
	"regexp"
	"sort"
	"strings"

	"github.com/hman-pro/projectlens/internal/classifier"
)

// srcText is a file's text with a line index, so regex offsets map to lines.
type srcText struct {
	text   string
	starts []int // byte offset of each line start
}

func newSrcText(f FileText) srcText {
	s := srcText{text: strings.Join(f.Lines, "\n")}
	off := 0
	for _, l := range f.Lines {
		s.starts = append(s.starts, off)
		off += len(l) + 1
	}
	return s
}

// line returns the 1-based line containing byte offset off.
func (s srcText) line(off int) int {
	i := sort.Search(len(s.starts), func(i int) bool { return s.starts[i] > off })
	if i == 0 {
		return 1
	}
	return i
}

// pos returns the position of byte offset off: 1-based line, 0-based byte
// column.
func (s srcText) pos(off int) Pos {
	line := s.line(off)
	return Pos{Line: line, Col: off - s.starts[line-1]}
}

// lineEnd returns the offset of the end of the line containing off.
func (s srcText) lineEnd(off int) int {
	if i := strings.IndexByte(s.text[off:], '\n'); i >= 0 {
		return off + i
	}
	return len(s.text)
}

// arg is one top-level call argument: trimmed text and its start offset.
type arg struct {
	text  string
	start int
}

// parseArgs reads the arguments of the call whose "(" is at text[open]. It
// stops at the matching ")" or after limit arguments (0 = all). Strings, brackets
// and nesting are respected. ok is false when the call is unterminated.
func parseArgs(text string, open, limit int) (args []arg, ok bool) {
	depth := 0
	start := open + 1
	flush := func(end int) {
		raw := text[start:end]
		t := strings.TrimLeft(raw, " \t\r\n")
		args = append(args, arg{text: strings.TrimSpace(raw), start: start + len(raw) - len(t)})
	}
	for i := open + 1; i < len(text); i++ {
		c := text[i]
		switch c {
		case '"', '\'', '`':
			i = skipString(text, i)
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			if depth == 0 {
				if strings.TrimSpace(text[start:i]) != "" || len(args) > 0 {
					flush(i)
				}
				return args, true
			}
			depth--
		case ',':
			if depth == 0 {
				flush(i)
				start = i + 1
				if limit > 0 && len(args) >= limit {
					return args, true
				}
			}
		}
	}
	return args, false
}

// skipString returns the index of the closing quote of the string opening at i.
func skipString(text string, i int) int {
	q := text[i]
	verbatim := q == '"' && i > 0 && text[i-1] == '@' || q == '"' && i > 1 && text[i-1] == '$' && text[i-2] == '@'
	if q == '"' && strings.HasPrefix(text[i:], `"""`) {
		if j := strings.Index(text[i+3:], `"""`); j >= 0 {
			return i + 3 + j + 2
		}
		return len(text) - 1
	}
	for j := i + 1; j < len(text); j++ {
		switch {
		case text[j] == '\\' && q != '`' && !verbatim:
			j++
		case text[j] == q:
			if verbatim && j+1 < len(text) && text[j+1] == '"' {
				j++
				continue
			}
			return j
		case text[j] == '\n' && q != '`' && !verbatim:
			return j // unterminated; resync at the line end
		}
	}
	return len(text) - 1
}

// literal unquotes a plain string literal argument; ok is false otherwise.
func literal(a string) (string, bool) {
	if len(a) < 2 {
		return "", false
	}
	q := a[0]
	if (q != '"' && q != '\'' && q != '`') || a[len(a)-1] != q {
		return "", false
	}
	return a[1 : len(a)-1], true
}

func collapse(s string) string { return strings.Join(strings.Fields(s), " ") }

// handlerAt returns the enclosing symbol name at line, or TopLevel.
func handlerAt(f FileText, line int) string {
	if s, ok := f.Enclosing(line); ok {
		return s.Name
	}
	return TopLevel
}

// ExtractEndpoints finds HTTP route registrations in one file by pattern.
// Line is the line of the route's path literal (of the attribute when it has
// none). Method is empty when the route accepts any method.
func ExtractEndpoints(f FileText) []Endpoint {
	s := codeText(f)
	var raw []Endpoint
	switch f.Language {
	case classifier.LangGo:
		raw = goEndpoints(f, s)
	case classifier.LangCSharp:
		raw = csharpEndpoints(f, s)
	case classifier.LangPython:
		raw = pythonEndpoints(f, s)
	}
	for i := range raw {
		raw[i].Member, raw[i].File, raw[i].Language = f.Member, f.Path, f.Language
		raw[i].Norm = Normalize(raw[i].Template)
	}
	sort.SliceStable(raw, func(i, j int) bool { return raw[i].Line < raw[j].Line })
	return raw
}

var (
	goHandleRe  = regexp.MustCompile(`\b\w+\.(?:HandleFunc|Handle)\(\s*["` + "`" + `]([^"` + "`" + `]*)["` + "`" + `]`)
	goVerbPath  = regexp.MustCompile(`^(GET|POST|PUT|PATCH|DELETE|HEAD|OPTIONS|CONNECT|TRACE)\s+(\S.*)$`)
	goChiRe     = regexp.MustCompile(`\b(\w+)\.(Get|Post|Put|Patch|Delete|Head|Options|GET|POST|PUT|PATCH|DELETE|HEAD|OPTIONS)\(\s*"(/[^"]*)"`)
	goMethodsRe = regexp.MustCompile(`\.\s*Methods\(([^)]*)\)`)
	quotedRe    = regexp.MustCompile(`"([A-Za-z]+)"`)
)

func goEndpoints(f FileText, s srcText) []Endpoint {
	var out []Endpoint
	for _, m := range goHandleRe.FindAllStringSubmatchIndex(s.text, -1) {
		path := s.text[m[2]:m[3]]
		method := ""
		if vm := goVerbPath.FindStringSubmatch(path); vm != nil {
			method, path = vm[1], vm[2]
		} else if mm := goMethodsRe.FindStringSubmatch(chainTail(s, m[1])); mm != nil {
			if vs := quotedRe.FindAllStringSubmatch(mm[1], -1); len(vs) == 1 {
				method = strings.ToUpper(vs[0][1])
			}
		}
		out = append(out, goEndpoint(f, s, m[0], s.line(m[2]), method, path))
	}
	for _, m := range goChiRe.FindAllStringSubmatchIndex(s.text, -1) {
		if s.text[m[2]:m[3]] == "http" {
			continue
		}
		out = append(out, goEndpoint(f, s, m[0], s.line(m[6]), strings.ToUpper(s.text[m[4]:m[5]]), s.text[m[6]:m[7]]))
	}
	return out
}

var (
	goSelectorRe = regexp.MustCompile(`^[A-Za-z_]\w*(?:\s*\.\s*[A-Za-z_]\w*)*$`)
	goNameRe     = regexp.MustCompile(`[A-Za-z_]\w*(?:\s*\.\s*[A-Za-z_]\w*)*`)
	goFuncLitRe  = regexp.MustCompile(`^func\s*\(`)
)

// goEndpoint is a Go route with its handler (see goHandlerName).
func goEndpoint(f FileText, s srcText, off, line int, method, path string) Endpoint {
	e := Endpoint{Ref: Ref{Line: line}, Method: method, Template: path}
	open := off + strings.IndexByte(s.text[off:], '(')
	if args, _ := parseArgs(s.text, open, 2); len(args) == 2 {
		if h, ok := goHandlerName(args[1].text); ok {
			e.Handler, e.byArg = h, true
			return e
		}
	}
	// Anonymous: the enclosing function and the method (Ruling R-f), so two
	// inline handlers on one route in one function stay apart.
	m := method
	if m == "" {
		m = "*"
	}
	e.Handler, e.anon = handlerAt(f, line)+":"+m, true
	return e
}

// goHandlerName names the function a Go handler argument passes, when it
// clearly passes one:
//   - a name or selector: itself (whitespace removed);
//   - an http.* adapter call: the one name or selector among its arguments
//     (http.HandlerFunc(h), http.TimeoutHandler(h, 5*time.Second, "msg"));
//   - any other call with a single argument: that argument, read again
//     (mw(h.list), auth(logging(h)));
//   - a func literal whose body is one call forwarding the literal's own
//     parameters, on no receiver among them: that call's target
//     (func(w, r) { h(w, r) }).
//
// ok is false for anything else.
func goHandlerName(a string) (string, bool) {
	a = strings.TrimSpace(a)
	if goSelectorRe.MatchString(a) {
		return strings.Join(strings.Fields(a), ""), true
	}
	if target, args, ok := goCall(a); ok {
		if strings.HasPrefix(target, "http.") {
			var names []string
			for _, x := range args {
				if goSelectorRe.MatchString(x.text) {
					names = append(names, strings.Join(strings.Fields(x.text), ""))
				}
			}
			if len(names) == 1 {
				return names[0], true
			}
			return "", false
		}
		if len(args) == 1 {
			return goHandlerName(args[0].text)
		}
		return "", false
	}
	return goForwarder(a)
}

// goCall splits a, when it is exactly one call of a name or selector, into
// the call target (whitespace removed) and its arguments.
func goCall(a string) (string, []arg, bool) {
	loc := goNameRe.FindStringIndex(a)
	if loc == nil || loc[0] != 0 {
		return "", nil, false
	}
	target := strings.Join(strings.Fields(a[:loc[1]]), "")
	rest := strings.TrimLeft(a[loc[1]:], " \t\r\n")
	if target == "func" || !strings.HasPrefix(rest, "(") {
		return "", nil, false
	}
	open := len(a) - len(rest)
	if closeOf(a, open) != len(a)-1 {
		return "", nil, false
	}
	args, ok := parseArgs(a, open, 0)
	return target, args, ok
}

// goForwarder reads a func literal whose body is a single call passing only
// the literal's own parameters, on a target that is no parameter's method.
func goForwarder(a string) (string, bool) {
	if !goFuncLitRe.MatchString(a) {
		return "", false
	}
	open := strings.IndexByte(a, '(')
	pc := closeOf(a, open)
	if pc < 0 {
		return "", false
	}
	bi := strings.IndexByte(a[pc+1:], '{')
	if bi < 0 || strings.TrimSpace(a[pc+1:pc+1+bi]) != "" {
		return "", false // results declared, or no body
	}
	bo := pc + 1 + bi
	if closeOf(a, bo) != len(a)-1 {
		return "", false
	}
	params := map[string]bool{}
	if ps, ok := parseArgs(a, open, 0); ok {
		for _, p := range ps {
			if fs := strings.Fields(p.text); len(fs) > 0 && fs[0] != "_" {
				params[fs[0]] = true
			}
		}
	}
	body := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(a[bo+1:len(a)-1]), ";"))
	target, args, ok := goCall(body)
	if !ok || len(args) == 0 {
		return "", false
	}
	if recv, _, found := strings.Cut(target, "."); found && params[recv] {
		return "", false
	}
	for _, x := range args {
		if !params[x.text] {
			return "", false
		}
	}
	return target, true
}

// closeOf returns the index of the bracket closing the one at text[open], or
// -1. Strings are skipped.
func closeOf(text string, open int) int {
	depth := 0
	for i := open; i < len(text); i++ {
		switch text[i] {
		case '"', '\'', '`':
			i = skipString(text, i)
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

// chainTail returns the rest of the statement at off: the remainder of its
// line plus following lines that continue the chain with a leading or trailing ".".
func chainTail(s srcText, off int) string {
	end := s.lineEnd(off)
	for end < len(s.text) {
		next := s.lineEnd(end + 1)
		if !strings.HasPrefix(strings.TrimSpace(s.text[end+1:next]), ".") && !strings.HasSuffix(strings.TrimSpace(s.text[off:end]), ".") {
			break
		}
		end = next
	}
	return s.text[off:end]
}

var (
	pyDecoRe   = regexp.MustCompile(`@([\w.]+)\.(route|get|post|put|patch|delete)\(`)
	pyDefRe    = regexp.MustCompile(`(?:async\s+)?def\s+(\w+)`)
	pyMethodRe = regexp.MustCompile(`methods\s*=\s*[\[(]([^\])]*)[\])]`)
	pyPathRe   = regexp.MustCompile(`(?:^|[^.\w])path\(`)
	// pyAddRouteRe captures the receiver (group 1), kept for router-prefix work.
	pyAddRouteRe = regexp.MustCompile(`\b([\w.]+)\.add_api_route\(`)
	pyPathKwRe   = regexp.MustCompile(`^path\s*=\s*`)
	pyEndpointKw = regexp.MustCompile(`^endpoint\s*=\s*`)
	pyFStringRe  = regexp.MustCompile(`^[fF]["']`)
	pyDottedRe   = regexp.MustCompile(`^[A-Za-z_]\w*(?:\.[A-Za-z_]\w*)*$`)
)

// pyPathArg finds the route path of a decorator or add_api_route call: the
// keyword path= when present, else the first positional argument. fstr allows
// an f-string (holes kept as written). start is the offset of the path value.
func pyPathArg(args []arg, fstr bool) (path string, start int, ok bool) {
	val, start := args[0].text, args[0].start
	for _, c := range args {
		if loc := pyPathKwRe.FindStringIndex(c.text); loc != nil {
			val, start = c.text[loc[1]:], c.start+loc[1]
			break
		}
	}
	if fstr && pyFStringRe.MatchString(val) {
		val = val[1:]
		start++
	}
	path, ok = literal(val)
	return path, start, ok
}

// pyMethods lists the methods named by a methods=[...] argument.
func pyMethods(args []arg) []string {
	var ms []string
	for _, a := range args {
		if mm := pyMethodRe.FindStringSubmatch(a.text); mm != nil {
			for _, p := range strings.Split(mm[1], ",") {
				if v := strings.ToUpper(strings.Trim(strings.TrimSpace(p), `"'`)); v != "" {
					ms = append(ms, v)
				}
			}
		}
	}
	return ms
}

// pyHandlerArg returns the handler name of an add_api_route call: the second
// positional argument or endpoint=, when a plain (dotted) name.
func pyHandlerArg(args []arg) string {
	for i, a := range args[1:] {
		v := a.text
		if loc := pyEndpointKw.FindStringIndex(v); loc != nil {
			v = v[loc[1]:]
		} else if i != 0 {
			continue
		}
		if pyDottedRe.MatchString(v) {
			return v[strings.LastIndexByte(v, '.')+1:]
		}
	}
	return ""
}

func pythonEndpoints(f FileText, s srcText) []Endpoint {
	var out []Endpoint
	for _, m := range pyDecoRe.FindAllStringSubmatchIndex(s.text, -1) {
		args, ok := parseArgs(s.text, m[1]-1, 0)
		if !ok || len(args) == 0 {
			continue
		}
		path, pathStart, isLit := pyPathArg(args, false)
		if !isLit {
			continue
		}
		verb := s.text[m[4]:m[5]]
		method := strings.ToUpper(verb)
		if verb == "route" {
			method = "GET" // Flask and Quart default
			switch ms := pyMethods(args[1:]); {
			case len(ms) == 1:
				method = ms[0]
			case len(ms) > 1:
				method = ""
			}
		}
		handler := TopLevel
		if dm := pyDefRe.FindStringSubmatch(s.text[m[0]:]); dm != nil {
			handler = dm[1]
		}
		out = append(out, Endpoint{Ref: Ref{Line: s.line(pathStart)}, Method: method, Template: path, Handler: handler, router: lastSeg(s.text[m[2]:m[3]])})
	}
	for _, m := range pyAddRouteRe.FindAllStringSubmatchIndex(s.text, -1) {
		args, ok := parseArgs(s.text, m[1]-1, 0)
		if !ok || len(args) == 0 {
			continue
		}
		path, pathStart, isLit := pyPathArg(args, true)
		if !isLit {
			continue
		}
		line := s.line(pathStart)
		handler := pyHandlerArg(args)
		byArg := handler != ""
		if !byArg {
			handler = handlerAt(f, line)
		}
		method := ""
		if ms := pyMethods(args[1:]); len(ms) == 1 {
			method = ms[0]
		}
		out = append(out, Endpoint{Ref: Ref{Line: line}, Method: method, Template: path, Handler: handler, router: lastSeg(s.text[m[2]:m[3]]), byArg: byArg})
	}
	for _, m := range pyPathRe.FindAllStringIndex(s.text, -1) {
		args, ok := parseArgs(s.text, m[1]-1, 2)
		if !ok || len(args) < 2 {
			continue
		}
		path, isLit := literal(args[0].text)
		if !isLit || strings.HasPrefix(args[1].text, "include(") {
			continue
		}
		line := s.line(args[0].start)
		out = append(out, Endpoint{Ref: Ref{Line: line}, Template: path, Handler: handlerAt(f, line)})
	}
	return out
}

var (
	csClassRe    = regexp.MustCompile(`\bclass\s+(\w+)`)
	csRouteRe    = regexp.MustCompile(`\[\s*Route\(\s*"([^"]*)"`)
	csHTTPAttrRe = regexp.MustCompile(`\[\s*Http(Get|Post|Put|Patch|Delete|Head|Options)\b(\(\s*"([^"]*)")?`)
	csMapRe      = regexp.MustCompile(`\b(\w+)\.Map(Get|Post|Put|Patch|Delete)\(\s*"([^"]*)"`)
	// Group 1 is the receiver (kept for router-prefix work).
	csHealthRe      = regexp.MustCompile(`\b(\w+)\.MapHealthChecks\(\s*"([^"]*)"`)
	csMapMethRe     = regexp.MustCompile(`\b(\w+)\.MapMethods\(\s*"([^"]*)"`)
	csHTTPMethodsRe = regexp.MustCompile(`"([A-Za-z]+)"|\bHttpMethods\.(\w+)`)
	csMethodRe      = regexp.MustCompile(`^[^()=;{]*?\b(\w+)\s*(?:<[^()]*>)?\s*\(`)
)

type csClass struct {
	pos         int
	name, route string
}

func csharpEndpoints(f FileText, s srcText) []Endpoint {
	var classes []csClass
	for _, m := range csClassRe.FindAllStringSubmatchIndex(s.text, -1) {
		c := csClass{pos: m[0], name: s.text[m[2]:m[3]]}
		// The class's attribute block: lines directly above it that start with "[".
		blockStart := s.starts[s.line(m[0])-1]
		for ln := s.line(m[0]) - 1; ln >= 1; ln-- {
			t := strings.TrimSpace(f.Lines[ln-1])
			if !strings.HasPrefix(t, "[") {
				break
			}
			blockStart = s.starts[ln-1]
		}
		if rm := csRouteRe.FindStringSubmatch(s.text[blockStart:m[0]]); rm != nil {
			c.route = rm[1]
		}
		classes = append(classes, c)
	}
	var out []Endpoint
	for _, m := range csHTTPAttrRe.FindAllStringSubmatchIndex(s.text, -1) {
		attrEnd := m[1]
		if end := strings.IndexByte(s.text[attrEnd:], ']'); end >= 0 {
			attrEnd += end + 1
		}
		path, line := "", s.line(m[0])
		if m[6] >= 0 {
			path, line = s.text[m[6]:m[7]], s.line(m[6])
		}
		// Skip any further attributes; the next signature names the action.
		rest := attrEnd
		for {
			for rest < len(s.text) && strings.ContainsRune(" \t\r\n", rune(s.text[rest])) {
				rest++
			}
			if rest < len(s.text) && s.text[rest] == '[' {
				if rm := csRouteRe.FindStringSubmatch(s.text[rest:min(len(s.text), rest+200)]); rm != nil && m[6] < 0 && path == "" {
					path = rm[1]
				}
				if end := strings.IndexByte(s.text[rest:], ']'); end >= 0 {
					rest += end + 1
					continue
				}
			}
			break
		}
		action := ""
		if mm := csMethodRe.FindStringSubmatch(s.text[rest:min(len(s.text), rest+300)]); mm != nil {
			action = mm[1]
		}
		var cls csClass
		for _, c := range classes {
			if c.pos < m[0] {
				cls = c
			}
		}
		tmpl := csJoin(cls, path, action)
		handler := action
		if handler == "" {
			handler = handlerAt(f, line)
		}
		out = append(out, Endpoint{Ref: Ref{Line: line}, Method: strings.ToUpper(s.text[m[2]:m[3]]), Template: tmpl, Handler: handler})
	}
	for _, m := range csMapRe.FindAllStringSubmatchIndex(s.text, -1) {
		line := s.line(m[6])
		out = append(out, Endpoint{Ref: Ref{Line: line}, Method: strings.ToUpper(s.text[m[4]:m[5]]),
			Template: s.text[m[6]:m[7]], Handler: handlerAt(f, line), router: lastSeg(s.text[m[2]:m[3]])})
	}
	for _, m := range csHealthRe.FindAllStringSubmatchIndex(s.text, -1) {
		line := s.line(m[4])
		out = append(out, Endpoint{Ref: Ref{Line: line}, Method: "GET", Template: s.text[m[4]:m[5]], Handler: handlerAt(f, line), router: s.text[m[2]:m[3]]})
	}
	for _, m := range csMapMethRe.FindAllStringSubmatchIndex(s.text, -1) {
		line := s.line(m[4])
		method := ""
		open := m[0] + strings.IndexByte(s.text[m[0]:], '(')
		if args, ok := parseArgs(s.text, open, 2); ok && len(args) == 2 {
			if vs := csHTTPMethodsRe.FindAllStringSubmatch(args[1].text, -1); len(vs) == 1 {
				method = strings.ToUpper(vs[0][1] + vs[0][2])
			}
		}
		out = append(out, Endpoint{Ref: Ref{Line: line}, Method: method, Template: s.text[m[4]:m[5]], Handler: handlerAt(f, line), router: s.text[m[2]:m[3]]})
	}
	return out
}

// csJoin combines a controller route with an action route and expands the
// [controller] and [action] tokens.
func csJoin(c csClass, action, method string) string {
	var t string
	switch {
	case strings.HasPrefix(action, "/") || strings.HasPrefix(action, "~/"):
		t = strings.TrimPrefix(action, "~")
	case c.route == "":
		t = action
	case action == "":
		t = c.route
	default:
		t = strings.TrimRight(c.route, "/") + "/" + action
	}
	t = strings.ReplaceAll(t, "[controller]", strings.TrimSuffix(c.name, "Controller"))
	return strings.ReplaceAll(t, "[action]", method)
}

// lastSeg is the last dotted segment of a receiver: self.router -> router.
func lastSeg(recv string) string { return recv[strings.LastIndexByte(recv, '.')+1:] }
