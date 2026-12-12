package resolve

import (
	"strings"

	"github.com/hman-pro/projectlens/internal/syntax"
)

// Escapes (spec 011): the names code uses as values rather than calls,
// which may hand a function or class to a caller the member's code does not
// show. The parameter rule opens a function's parameters, or a type's
// constructor parameters, when its name is among them.
//
// Three sources feed the index, all name-based (a name opens every
// function, method or type so named, wherever it is declared):
//   - valueNames: the names in recorded expressions (arguments,
//     assignments, fields, returns, defaults, constructions);
//   - Python: the extractor's Uses, every name read as a value in any
//     syntax context (FileResult.Uses), so nothing here scans Python text;
//   - C#: tokens, a scan of each type's and top-level symbol's source text.
//
// The C# tokenizer reads text, not syntax: it does not skip comments or
// string contents, and it takes any identifier not followed by `(` (after
// a balanced type argument list) as a value. That over-opens (a word in a
// comment, a local variable named like a method, a property read) but
// never under-opens a name the text holds, which is the side a closed set
// needs.

// targetNew records construction c of project proj when it is a C#
// target-typed `new(...)` with arguments: of the type its context declares
// (newTyped), else of any type (newUntyped).
func (v *ValueIndex) targetNew(proj string, c syntax.Call) {
	if e := c.Expr; e.Text != "" || len(e.Args) == 0 {
		return
	}
	if c.Type == "" {
		v.pi.newUntyped[proj] = true
		return
	}
	simple, _ := splitLast(c.Type)
	v.pi.newTyped[langName{"csharp", simple}] = true
}

// useName records Python Use u of file fi: a self attribute as a member
// of the enclosing type, a bare name that is no local of its scope, or an
// attribute, as a value.
func (v *ValueIndex) useName(fi int, u syntax.Use) {
	lang := v.r.files[fi].Language
	if u.Name == "__dict__" {
		v.pi.dynAll = true // a namespace read by name may hand on anything
	}
	switch {
	case u.Self:
		if k, ok := v.b.owner(fi, u.FromSymbol); ok {
			v.pi.members[memberKey{k, u.Name}] = true
			return
		}
	case !u.Attr && u.FromSymbol >= 0 && v.b.isLocal(fi, u.FromSymbol, u.Name):
		return // a local of its function, not the function so named
	}
	v.pi.values[langName{lang, u.Name}] = true
}

// valueNames records the names expression e at scope sym of file fi uses
// as a value: a name that is no local of the scope (in C# a member of the
// enclosing type, or a static one), an attribute (of its type for a
// self/this receiver); a call's callee is not a value, and neither is a
// name as a receiver (recv).
func (v *ValueIndex) valueNames(fi, sym int, e syntax.Expr, recv bool) {
	lang := v.r.files[fi].Language
	switch e.Kind {
	case syntax.ExprName:
		switch {
		case recv || sym >= 0 && v.b.isLocal(fi, sym, e.Text):
		case lang == "csharp":
			v.pi.bare[langName{lang, e.Text}] = true
			if k, ok := v.b.owner(fi, sym); ok {
				v.pi.members[memberKey{k, e.Text}] = true
			}
		default:
			v.pi.values[langName{lang, e.Text}] = true
		}
	case syntax.ExprAttr:
		if r := e.Recv; r != nil && r.Kind == syntax.ExprName && r.Recv == nil && r.Text == selfName(lang) {
			if k, ok := v.b.owner(fi, sym); ok {
				v.pi.members[memberKey{k, e.Text}] = true
				break
			}
		}
		v.pi.values[langName{lang, e.Text}] = true
	}
	if e.Recv != nil {
		v.valueNames(fi, sym, *e.Recv, true)
	}
	for _, a := range e.Args {
		v.valueNames(fi, sym, a, false)
	}
}

// genericCall reports whether the C# text at src[i] is a balanced type
// argument list followed by `(`: `G<int>(` is a call of G, not G as a
// value.
func genericCall(src string, i int) bool {
	depth := 0
	for ; i < len(src); i++ {
		switch c := src[i]; {
		case c == '<':
			depth++
		case c == '>':
			depth--
			if depth == 0 {
				for i++; i < len(src) && (src[i] == ' ' || src[i] == '\t'); i++ {
				}
				return i < len(src) && src[i] == '('
			}
		case c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9',
			c == ' ', c == '\t', c == ',', c == '.', c == '?', c == '[', c == ']', c == ':':
		default:
			return false
		}
	}
	return false
}

// tokens records the identifiers of C# source text src not followed by
// `(` (directly or after a type argument list): after `this.`, or not after
// a dot, as members of type k when src is its body; else after a dot or
// quoted (attrs); not after a dot (bare). Names in a type argument list or
// typeof(...) are generics.
func (v *ValueIndex) tokens(lang, src string, k *classKey) {
	pi := v.pi
	isID := func(c byte) bool {
		return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
	}
	back := func(i int) int { // the index before i skipping blanks
		for i--; i >= 0 && (src[i] == ' ' || src[i] == '\t'); i-- {
		}
		return i
	}
	self := selfName(lang)
	for i := 0; i < len(src); {
		c := src[i]
		if !isID(c) || c >= '0' && c <= '9' {
			i++
			continue
		}
		j := i
		for j < len(src) && isID(src[j]) {
			j++
		}
		name := src[i:j]
		n := j
		for n < len(src) && (src[n] == ' ' || src[n] == '\t') {
			n++
		}
		var next, prev byte
		if n < len(src) {
			next = src[n]
		}
		p := back(i)
		if p >= 0 {
			prev = src[p]
		}
		key := langName{lang, name}
		call := next == '('
		if lang == "csharp" && next == '<' {
			call = genericCall(src, n)
		}
		if !call {
			switch {
			case prev == '.':
				// The receiver: self/this (a member of k), else any object.
				e := p
				for e > 0 && isID(src[e-1]) {
					e--
				}
				if k != nil && src[e:p] == self {
					pi.members[memberKey{*k, name}] = true
				} else {
					pi.attrs[key] = true
				}
			case prev == '"' || prev == '\'':
				pi.attrs[key] = true
			default:
				// C#: a method group of k, or (static) of any type; Python: a
				// class-body name of k.
				if lang == "csharp" {
					pi.bare[key] = true
				}
				if k != nil {
					pi.members[memberKey{*k, name}] = true
				}
			}
		}
		if lang == "csharp" && (prev == '<' || next == '>' || next == ',' && prev == ',' ||
			prev == '(' && strings.HasSuffix(strings.TrimRight(src[:i], " \t("), "typeof")) {
			pi.generics[key] = true
		}
		i = j
	}
}
