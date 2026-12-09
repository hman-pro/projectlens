package httpeval

import (
	"regexp"
	"strings"

	"github.com/hman-pro/projectlens/internal/classifier"
)

// pathConsts maps the names a member's source gives to path-shaped string
// constants (a plain literal starting with "/") to their values. A name bound
// to two different values is ambiguous and never resolves.
type pathConsts struct {
	vals map[string]string
	amb  map[string]bool
}

func (p *pathConsts) add(key, val string) {
	if !strings.HasPrefix(val, "/") {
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
	csConst      = regexp.MustCompile(`\b(?:const\s+string|static\s+readonly\s+string)\s+([A-Za-z_]\w*)\s*=\s*"(/[^"]*)"\s*;`)
	csProp       = regexp.MustCompile(`\bstring\s+([A-Za-z_]\w*)\s*\{\s*get;(?:\s*(?:init|set);)?\s*\}\s*=\s*"(/[^"]*)"\s*;`)
	kwArg        = regexp.MustCompile(`^([A-Za-z_]\w*)\s*=\s*`)
)

// buildPathConsts builds one table per member from its Python and C# files.
func buildPathConsts(files []FileText) map[string]*pathConsts {
	out := map[string]*pathConsts{}
	for _, f := range files {
		p := out[f.Member]
		if p == nil {
			p = &pathConsts{vals: map[string]string{}, amb: map[string]bool{}}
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
	}
}

type pyScope struct {
	indent int
	class  string // empty for a def
}

func (p *pathConsts) addPython(f FileText) {
	s := newSrcText(f)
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
		}
	}
}

// lookup resolves a constant reference to its path value.
func (p *pathConsts) lookup(expr string) (string, bool) {
	if p == nil {
		return "", false
	}
	e := strings.TrimSpace(expr)
	for _, pre := range []string{"self.", "cls.", "this."} {
		if strings.HasPrefix(e, pre) {
			e = e[len(pre):]
			break
		}
	}
	e = strings.ReplaceAll(e, "'", `"`)
	try := func(k string) (string, bool) {
		if p.amb[k] {
			return "", false
		}
		v, ok := p.vals[k]
		return v, ok
	}
	if v, ok := try(e); ok {
		return v, true
	}
	if p.amb[e] {
		return "", false
	}
	segs := strings.Split(e, ".")
	if len(segs) >= 3 {
		return try(strings.Join(segs[len(segs)-2:], "."))
	}
	return "", false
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
			if v, ok := p.lookup(m); ok {
				out = append(out, v)
			}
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
