package resolve

import (
	"maps"
	"strings"
)

// ctorAssigned reports whether every instance of C# class k has its
// instance field n assigned before any code can read it (spec 011): the
// default null of an uninitialized field is then no value of it. It holds
// when k declares at least one instance constructor and no primary
// constructor, has no base (a base constructor may run an override
// reading the field first), and each constructor that chains no
// `this(...)` assigns n in a top-level statement of its body that nothing
// before it may skip or read n through: no return, goto or yield, no
// `this`, `base`, lambda or interpolated string, no mention of n or of a
// method, property or event of k's hierarchy (called or not: a method
// group may run now), and no call of a bare name. A chaining constructor
// runs one of the others first. Anything else keeps the null, a static
// field's too.
func (v *ValueIndex) ctorAssigned(k classKey, n string) bool {
	if k.lang != "csharp" || v.typeKinds[k] != "class" || len(v.r.bases[k]) > 0 || len(v.unresolvedBases[k]) > 0 ||
		len(v.b.ctor[k]) > 0 {
		return false
	}
	forbidden := set("return", "goto", "yield", "this", "base", "delegate", n)
	instance := false
	for _, ck := range v.b.hierarchy(k) {
		for _, e := range v.r.members[ck] {
			switch s := e.sym; {
			case ck == k && s.Name == n && (s.Kind == "field" || s.Kind == "property"):
				sig := " " + s.Signature + " "
				instance = !strings.Contains(sig, " static ") && !strings.Contains(sig, " const ")
			case s.Kind == "field", s.Kind == "constructor", typeKinds[s.Kind]:
			default:
				forbidden[s.Name] = true // a method, property or event
			}
		}
	}
	if !instance {
		return false
	}
	ctors := 0
	for _, e := range v.r.members[k] {
		s := e.sym
		if s.Kind != "constructor" || strings.Contains(" "+s.Signature+" ", " static ") {
			continue
		}
		ctors++
		f := &v.r.files[e.file]
		ci := v.symIndex[s]
		if v.chainsThis(e.file, ci) {
			continue
		}
		var lines []int // `this.n = v` (a Field) or `n = v` with n no local
		for _, fd := range f.Fields {
			if fd.FromSymbol == ci && fd.Name == n && fd.Value != nil && !fd.Outside {
				lines = append(lines, fd.Line)
			}
		}
		if !v.b.isLocal(e.file, ci, n) {
			for _, a := range f.Assigns {
				if a.FromSymbol == ci && a.Target == n && !a.Aug {
					lines = append(lines, a.Line)
				}
			}
		}
		// A local function (or another binder of the body) named before
		// the assignment may run code reading the field.
		fb := forbidden
		for _, l := range f.Locals {
			if l.FromSymbol == ci && l.Param < 0 && !l.Declared {
				if len(fb) == len(forbidden) {
					fb = maps.Clone(forbidden)
				}
				fb[l.Name] = true
			}
		}
		ok := false
		for _, l := range lines {
			if firstAssigns(s.Body, l-s.LineStart, n, fb) {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	return ctors > 0
}

// chainsThis reports whether constructor sym of file fi has a `this(...)`
// initializer.
func (v *ValueIndex) chainsThis(fi, sym int) bool {
	for _, c := range v.r.files[fi].Calls {
		if c.FromSymbol == sym && c.Expr.Text == "this" && c.Expr.Recv == nil {
			return true
		}
	}
	return false
}

// firstAssigns reports whether line line (0-based) of constructor text body
// holds a top-level statement of its body assigning n (`n =` or
// `this.n =`) and the body text before it passes ctorAssigned's checks.
func firstAssigns(body string, line int, n string, forbidden map[string]bool) bool {
	start := 0
	for i := 0; i < line; i++ {
		j := strings.IndexByte(body[start:], '\n')
		if j < 0 {
			return false
		}
		start += j + 1
	}
	end := len(body)
	if j := strings.IndexByte(body[start:], '\n'); j >= 0 {
		end = start + j
	}
	// The body: after the first `{` or `=>` outside the parameter list and
	// initializer parentheses.
	depth, open := 0, -1
	for i := 0; i < end && open < 0; i++ {
		switch body[i] {
		case '(':
			depth++
		case ')':
			depth--
		case '{':
			if depth == 0 {
				open = i + 1
			}
		case '=':
			if depth == 0 && i+1 < len(body) && body[i+1] == '>' {
				open = i + 2
			}
		}
	}
	if open < 0 {
		return false
	}
	// The first mention of n as a name on the line at or after the body's
	// start.
	isID := func(c byte) bool {
		return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
	}
	from := max(start, open)
	at := -1
	for i := from; i+len(n) <= end; i++ {
		if strings.HasPrefix(body[i:], n) && (i == 0 || !isID(body[i-1])) && (i+len(n) == len(body) || !isID(body[i+len(n)])) {
			at = i
			break
		}
	}
	if at < 0 {
		return false
	}
	pos := at
	if strings.HasSuffix(body[from:at], "this.") {
		pos = at - len("this.")
	}
	rest := strings.TrimLeft(body[at+len(n):end], " \t")
	if !strings.HasPrefix(rest, "=") || strings.HasPrefix(rest, "==") {
		return false
	}
	return safePrefix(body[open:pos], forbidden)
}

// safePrefix reports whether constructor body text src, which precedes the
// assignment, leaves it a top-level statement that runs before anything
// may read the field: braces balanced, ending a statement, and free of the
// forbidden names and of what else ctorAssigned rules out.
func safePrefix(src string, forbidden map[string]bool) bool {
	isID := func(c byte) bool {
		return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
	}
	keywords := set("if", "while", "for", "foreach", "switch", "using", "lock", "catch", "nameof", "typeof",
		"sizeof", "default", "checked", "unchecked", "fixed", "when")
	depth := 0
	var last byte // the last significant character
	prevWord := ""
	for i := 0; i < len(src); {
		c := src[i]
		switch {
		case c == '/' && i+1 < len(src) && src[i+1] == '/':
			for i < len(src) && src[i] != '\n' {
				i++
			}
			continue
		case c == '/' && i+1 < len(src) && src[i+1] == '*':
			end := strings.Index(src[i+2:], "*/")
			if end < 0 {
				return false
			}
			i += end + 4
			continue
		case c == '$':
			return false // an interpolated string may read n
		case c == '"' || c == '\'':
			verbatim := i > 0 && src[i-1] == '@'
			j := i + 1
			for ; j < len(src) && src[j] != c; j++ {
				if src[j] == '\\' && !verbatim {
					j++
				}
			}
			if j >= len(src) {
				return false
			}
			i, last, prevWord = j+1, c, ""
			continue
		case c == '=' && i+1 < len(src) && src[i+1] == '>':
			return false // a lambda may run later or now
		case isID(c) && (c < '0' || c > '9'):
			j := i
			for j < len(src) && isID(src[j]) {
				j++
			}
			w := src[i:j]
			if forbidden[w] {
				return false
			}
			k := j
			for k < len(src) && (src[k] == ' ' || src[k] == '\t' || src[k] == '\n' || src[k] == '\r') {
				k++
			}
			if k < len(src) && (src[k] == '(' || src[k] == '<') && last != '.' && !keywords[w] && prevWord != "new" {
				return false // a call of a bare name: a method of the type
			}
			i, last, prevWord = j, 'a', w
			continue
		case c == '{':
			depth++
		case c == '}':
			depth--
		}
		if c != ' ' && c != '\t' && c != '\n' && c != '\r' {
			last, prevWord = c, ""
		}
		i++
	}
	return depth == 0 && (last == 0 || last == ';' || last == '}')
}
