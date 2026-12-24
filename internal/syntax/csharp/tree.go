package csharp

import (
	"errors"
	"fmt"
	"strings"

	sitter "github.com/tree-sitter/go-tree-sitter"
	tscsharp "github.com/tree-sitter/tree-sitter-c-sharp/bindings/go"

	"github.com/hman-pro/projectlens/internal/syntax"
)

// TreeParser turns C# source into syntax.Node trees. Like Extractor it owns a
// tree-sitter parser: one per goroutine, and Close it.
type TreeParser struct {
	parser *sitter.Parser
	// The names of the grammar by id. Asking the parser copies the name each
	// time, for every token.
	kinds, fields map[uint16]string
}

// NewTreeParser returns a TreeParser with its own tree-sitter parser.
func NewTreeParser() (*TreeParser, error) {
	p := sitter.NewParser()
	if err := p.SetLanguage(sitter.NewLanguage(tscsharp.Language())); err != nil {
		p.Close()
		return nil, fmt.Errorf("csharp: set language: %w", err)
	}
	return &TreeParser{parser: p, kinds: map[uint16]string{}, fields: map[uint16]string{}}, nil
}

// Close frees the parser; calling it again is a no-op.
func (p *TreeParser) Close() {
	if p.parser != nil {
		p.parser.Close()
		p.parser = nil
	}
}

// Parse returns the tree of src. ERROR and MISSING nodes are left out with
// all they hold, their siblings kept.
func (p *TreeParser) Parse(src []byte) (*syntax.Node, error) {
	if p.parser == nil {
		return nil, errors.New("csharp: tree parser is closed")
	}
	tree := p.parser.Parse(src, nil)
	if tree == nil {
		return nil, errors.New("csharp: parse: no tree")
	}
	defer tree.Close()
	cur := tree.Walk()
	defer cur.Close()
	return p.copyNode(cur, src), nil
}

// operatorKinds are the nodes whose Text is an anonymous child: an operator,
// the `out`, `ref` or `in` of an argument, or the `get` or `set` of an accessor.
var operatorKinds = map[string]bool{
	"assignment_expression": true, "binary_expression": true,
	"prefix_unary_expression": true, "postfix_unary_expression": true, "argument": true,
	"accessor_declaration": true,
}

func (p *TreeParser) kind(n *sitter.Node) string {
	id := n.KindId()
	k, ok := p.kinds[id]
	if !ok {
		k = n.Kind()
		p.kinds[id] = k
	}
	return k
}

func (p *TreeParser) field(cur *sitter.TreeCursor) string {
	id := cur.FieldId()
	f, ok := p.fields[id]
	if !ok {
		f = cur.FieldName()
		p.fields[id] = f
	}
	return f
}

func (p *TreeParser) copyNode(cur *sitter.TreeCursor, src []byte) *syntax.Node {
	n := cur.Node()
	out := &syntax.Node{Kind: p.kind(n), Field: p.field(cur),
		Line: int(n.StartPosition().Row) + 1, EndLine: int(n.EndPosition().Row) + 1}
	switch out.Kind {
	case "string_literal", "verbatim_string_literal", "raw_string_literal":
		out.Text = stringValue(out.Kind, n.Utf8Text(src))
		return out
	}
	if cur.GotoFirstChild() {
		for {
			c := cur.Node()
			kind := p.kind(c)
			switch {
			case c.IsError() || c.IsMissing() || c.IsExtra() && kind == "comment":
			case c.IsNamed():
				out.Children = append(out.Children, p.copyNode(cur, src))
			case kind == "this" || kind == "base":
				out.Children = append(out.Children, &syntax.Node{Kind: kind, Field: p.field(cur), Text: kind, Line: out.Line, EndLine: out.EndLine})
			case kind == "=" && out.Kind == "anonymous_object_creation_expression" && len(out.Children) > 0:
				// `new { N = x }` writes the name and the value as siblings.
				out.Children[len(out.Children)-1].Field = "name"
			case operatorKinds[out.Kind] && out.Text == "" && kind != ":":
				out.Text = kind
			}
			if !cur.GotoNextSibling() {
				break
			}
		}
		cur.GotoParent()
	}
	if len(out.Children) == 0 && out.Text == "" {
		out.Text = n.Utf8Text(src)
	}
	return out
}

// stringValue is the value between the quotes of a literal; escapes of a
// regular one are kept as written.
func stringValue(kind, text string) string {
	switch kind {
	case "verbatim_string_literal":
		text = strings.TrimPrefix(text, "@")
		return strings.ReplaceAll(strings.TrimSuffix(strings.TrimPrefix(text, `"`), `"`), `""`, `"`)
	case "raw_string_literal":
		return strings.TrimSpace(strings.Trim(text, `"`))
	}
	return strings.TrimSuffix(strings.TrimPrefix(text, `"`), `"`)
}
