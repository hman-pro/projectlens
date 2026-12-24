package syntax

import "slices"

// Node is a light copy of one named node of a syntax tree, for a reader that
// needs more than FileResult keeps (spec 014 research R1): scopes, lambdas,
// generic arguments. Comments and syntax errors are left out, and the
// keywords `this` and `base` are nodes of their own. It needs no cgo;
// csharp.TreeParser builds it.
type Node struct {
	Kind  string // the grammar's node kind
	Field string // the field the node fills in its parent, or ""
	// Text is the source of a node without named children, the value of a
	// plain, verbatim or raw string literal, and the operator or keyword of an
	// assignment, a unary or binary expression and an argument (`out`).
	Text          string
	Line, EndLine int // 1-based
	Children      []*Node
}

// Child returns the first child in the field, or nil.
func (n *Node) Child(field string) *Node {
	if n == nil {
		return nil
	}
	for _, c := range n.Children {
		if c.Field == field {
			return c
		}
	}
	return nil
}

// Of returns the first child of one of the kinds, or nil.
func (n *Node) Of(kinds ...string) *Node {
	if n == nil {
		return nil
	}
	for _, c := range n.Children {
		if slices.Contains(kinds, c.Kind) {
			return c
		}
	}
	return nil
}

// Is reports whether n is of one of the kinds.
func (n *Node) Is(kinds ...string) bool { return n != nil && slices.Contains(kinds, n.Kind) }

// Str returns the node's Text, "" for no node.
func (n *Node) Str() string {
	if n == nil {
		return ""
	}
	return n.Text
}

// Kids returns the children, none for no node.
func (n *Node) Kids() []*Node {
	if n == nil {
		return nil
	}
	return n.Children
}

// Last returns the last child, or nil.
func (n *Node) Last() *Node {
	if n == nil || len(n.Children) == 0 {
		return nil
	}
	return n.Children[len(n.Children)-1]
}

// HasModifier reports a declaration modifier, such as "static".
func (n *Node) HasModifier(mod string) bool {
	if n == nil {
		return false
	}
	return slices.ContainsFunc(n.Children, func(c *Node) bool { return c.Kind == "modifier" && c.Text == mod })
}
