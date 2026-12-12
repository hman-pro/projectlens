package python

import (
	"regexp"
	"strings"

	sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/hman-pro/projectlens/internal/syntax"
)

// Uses (spec 011): the names a file reads as values rather than calls, so
// the value-set evaluator can tell a function or class that may reach a
// caller it does not see (a display, a callback, a registry) from one
// whose every call site is written. The walk errs toward recording: a name
// is left out only where it cannot hand the object on (a callee, a
// receiver, a binding target, a parameter or definition name, an import, a
// base class, an annotation without Annotated, `global`, `del`).

// pathString is a string literal that may name a function or class by a
// dotted or `module:name` path.
var pathString = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*([.:][A-Za-z_][A-Za-z0-9_]*)*$`)

type useKey struct {
	sym        int
	name       string
	attr, self bool
}

// addUse records a Use once per scope.
func (w *walker) addUse(sym int, name string, attr, self bool) {
	if name == "" {
		return
	}
	k := useKey{sym, name, attr, self}
	if w.useSeen[k] {
		return
	}
	w.useSeen[k] = true
	w.res.Uses = append(w.res.Uses, syntax.Use{FromSymbol: sym, Name: name, Attr: attr, Self: self})
}

// useWalk records the Uses under n, read in scope sym.
func (w *walker) useWalk(n *sitter.Node, sym int) {
	if n == nil || n.IsMissing() {
		return
	}
	if n.IsError() {
		w.errorUses(n, sym)
		return
	}
	switch n.Kind() {
	case "identifier":
		w.addUse(sym, n.Utf8Text(w.src), false, false)
		return
	case "import_statement", "import_from_statement", "future_import_statement",
		"global_statement", "nonlocal_statement", "delete_statement":
		return
	case "function_definition", "class_definition":
		inner := sym
		if idx, ok := w.symOf[n.Id()]; ok {
			inner = idx
		}
		name, body, bases := n.ChildByFieldName("name"), n.ChildByFieldName("body"), n.ChildByFieldName("superclasses")
		for i := uint(0); i < n.ChildCount(); i++ {
			c := n.Child(i)
			switch {
			case same(c, name):
			case same(c, body):
				w.useWalk(c, inner)
			case same(c, bases):
				w.baseUses(c, sym)
			default:
				w.useWalk(c, sym) // parameters, return type, type parameters
			}
		}
		return
	case "type":
		// An annotation names types; Annotated metadata may be values (its
		// parts are types again).
		if !w.inAnnotated {
			if !strings.Contains(n.Utf8Text(w.src), "Annotated") {
				return
			}
			w.inAnnotated = true
			defer func() { w.inAnnotated = false }()
		}
	case "call":
		fn := n.ChildByFieldName("function")
		for i := uint(0); i < n.ChildCount(); i++ {
			if c := n.Child(i); same(c, fn) {
				w.calleeUses(c, sym)
			} else {
				w.useWalk(c, sym)
			}
		}
		return
	case "attribute":
		w.attrUse(n, sym)
		return
	case "keyword_argument":
		w.useWalk(n.ChildByFieldName("value"), sym)
		return
	case "parameters", "lambda_parameters":
		for i := uint(0); i < n.NamedChildCount(); i++ {
			w.paramUses(n.NamedChild(i), sym)
		}
		return
	case "assignment", "augmented_assignment", "for_statement", "for_in_clause":
		left := n.ChildByFieldName("left")
		for i := uint(0); i < n.ChildCount(); i++ {
			if c := n.Child(i); same(c, left) {
				w.targetUses(c, sym)
			} else {
				w.useWalk(c, sym)
			}
		}
		return
	case "named_expression":
		w.useWalk(n.ChildByFieldName("value"), sym)
		return
	case "as_pattern":
		alias := n.ChildByFieldName("alias")
		for i := uint(0); i < n.ChildCount(); i++ {
			if c := n.Child(i); same(c, alias) {
				w.targetUses(c, sym)
			} else {
				w.useWalk(c, sym)
			}
		}
		return
	case "string":
		w.stringUses(n, sym)
		return
	}
	for i := uint(0); i < n.ChildCount(); i++ {
		w.useWalk(n.Child(i), sym)
	}
}

// calleeUses records the Uses of call function fn: a called name or method
// is no Use; a computed callee is walked.
func (w *walker) calleeUses(fn *sitter.Node, sym int) {
	switch fn.Kind() {
	case "identifier":
	case "attribute":
		w.receiverUses(fn.ChildByFieldName("object"), identText(fn.ChildByFieldName("attribute"), w.src), sym)
	default:
		w.useWalk(fn, sym)
	}
}

// attrUse records attribute read n (`obj.name`) as a Use, and its receiver.
func (w *walker) attrUse(n *sitter.Node, sym int) {
	obj := n.ChildByFieldName("object")
	attr := identText(n.ChildByFieldName("attribute"), w.src)
	w.addUse(sym, attr, true, obj != nil && obj.Kind() == "identifier" && obj.Utf8Text(w.src) == "self")
	w.receiverUses(obj, attr, sym)
}

// receiverUses records receiver obj of attribute attr: an object is no Use
// as a receiver, except of a dunder attribute (`f.__call__`, `C.__new__`),
// which reads the object itself.
func (w *walker) receiverUses(obj *sitter.Node, attr string, sym int) {
	if obj == nil {
		return
	}
	dunder := strings.HasPrefix(attr, "__") && strings.HasSuffix(attr, "__")
	switch obj.Kind() {
	case "identifier":
		if dunder {
			w.addUse(sym, obj.Utf8Text(w.src), false, false)
		}
	case "attribute":
		if dunder {
			w.attrUse(obj, sym)
			return
		}
		w.receiverUses(obj.ChildByFieldName("object"), identText(obj.ChildByFieldName("attribute"), w.src), sym)
	default:
		w.useWalk(obj, sym)
	}
}

// targetUses records the Uses of binding target t: the names it binds are
// none; a subscript or attribute target's receiver and index are walked.
func (w *walker) targetUses(t *sitter.Node, sym int) {
	if t == nil {
		return
	}
	switch t.Kind() {
	case "identifier":
	case "attribute":
		w.receiverUses(t.ChildByFieldName("object"), identText(t.ChildByFieldName("attribute"), w.src), sym)
	case "pattern_list", "tuple_pattern", "list_pattern", "tuple", "list", "parenthesized_expression",
		"list_splat_pattern", "list_splat", "as_pattern_target":
		for i := uint(0); i < t.NamedChildCount(); i++ {
			w.targetUses(t.NamedChild(i), sym)
		}
	default:
		w.useWalk(t, sym)
	}
}

// paramUses records the Uses of parameter p: its default and an Annotated
// annotation; its name is none.
func (w *walker) paramUses(p *sitter.Node, sym int) {
	switch p.Kind() {
	case "identifier", "list_splat_pattern", "dictionary_splat_pattern", "keyword_separator", "positional_separator", "comment":
	case "default_parameter", "typed_default_parameter", "typed_parameter":
		w.useWalk(p.ChildByFieldName("type"), sym)
		w.useWalk(p.ChildByFieldName("value"), sym)
	default:
		w.useWalk(p, sym)
	}
}

// baseUses records the Uses of a class's base list: a base named by a name
// or attribute is no Use (a subtype's construction runs its __init__ through
// a call site or the subtype); keyword values (metaclass=M) and computed
// bases are walked.
func (w *walker) baseUses(bases *sitter.Node, sym int) {
	for i := uint(0); i < bases.NamedChildCount(); i++ {
		switch c := bases.NamedChild(i); c.Kind() {
		case "identifier", "attribute", "comment":
		default:
			w.useWalk(c, sym)
		}
	}
}

// stringUses records string n: an f-string's interpolations are walked; a
// plain string reading as a dotted or `module:name` path makes each segment
// an attribute Use.
func (w *walker) stringUses(n *sitter.Node, sym int) {
	var content strings.Builder
	interpolated := false
	for i := uint(0); i < n.ChildCount(); i++ {
		switch c := n.Child(i); c.Kind() {
		case "interpolation":
			interpolated = true
			w.useWalk(c, sym)
		case "string_content":
			content.WriteString(c.Utf8Text(w.src))
		case "ERROR":
			w.errorUses(c, sym)
		}
	}
	if s := content.String(); !interpolated && pathString.MatchString(s) {
		for _, seg := range strings.FieldsFunc(s, func(r rune) bool { return r == '.' || r == ':' }) {
			w.addUse(sym, seg, true, false)
		}
	}
}

// errorUses records every identifier and path string inside syntax error n
// as a Use: its structure is unknown.
func (w *walker) errorUses(n *sitter.Node, sym int) {
	switch n.Kind() {
	case "identifier":
		w.addUse(sym, n.Utf8Text(w.src), false, false)
		return
	case "string":
		w.stringUses(n, sym)
		return
	}
	for i := uint(0); i < n.ChildCount(); i++ {
		w.errorUses(n.Child(i), sym)
	}
}

// same reports whether a and b are the same node (b may be nil).
func same(a, b *sitter.Node) bool {
	return a != nil && b != nil && a.Id() == b.Id()
}
