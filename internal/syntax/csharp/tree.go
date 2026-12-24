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
	// What the grammar says of a kind or a field, by id. Each question to the
	// parser is a call into C, and there are several for every token.
	kinds  map[uint16]nodeKind
	fields map[uint16]string
}

type nodeKind struct {
	name         string
	named, error bool
}

// NewTreeParser returns a TreeParser with its own tree-sitter parser.
func NewTreeParser() (*TreeParser, error) {
	p := sitter.NewParser()
	if err := p.SetLanguage(sitter.NewLanguage(tscsharp.Language())); err != nil {
		p.Close()
		return nil, fmt.Errorf("csharp: set language: %w", err)
	}
	return &TreeParser{parser: p, kinds: map[uint16]nodeKind{}, fields: map[uint16]string{}}, nil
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
	n := cur.Node()
	return p.copyNode(cur, n, p.kind(n).name, src), nil
}

// operatorKinds are the nodes whose Text is an anonymous child: an operator,
// the `out`, `ref` or `in` of an argument, or the `get` or `set` of an accessor.
var operatorKinds = map[string]bool{
	"assignment_expression": true, "binary_expression": true,
	"prefix_unary_expression": true, "postfix_unary_expression": true, "argument": true,
	"accessor_declaration": true,
}

func (p *TreeParser) kind(n *sitter.Node) nodeKind {
	id := n.KindId()
	k, ok := p.kinds[id]
	if !ok {
		k = nodeKind{name: n.Kind(), named: n.IsNamed(), error: n.IsError()}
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

// copyNode copies n, the node of this kind that the cursor is at.
func (p *TreeParser) copyNode(cur *sitter.TreeCursor, n *sitter.Node, kind string, src []byte) *syntax.Node {
	out := &syntax.Node{Kind: kind, Field: p.field(cur),
		Line: int(n.StartPosition().Row) + 1, EndLine: int(n.EndPosition().Row) + 1}
	switch out.Kind {
	case "string_literal", "verbatim_string_literal", "raw_string_literal":
		out.Text = stringValue(out.Kind, n.Utf8Text(src))
		return out
	}
	if cur.GotoFirstChild() {
		for {
			c := cur.Node()
			k := p.kind(c)
			kind := k.name
			operator := operatorKinds[out.Kind] && out.Text == "" && kind != ":"
			switch {
			case k.error || kind == "comment" && c.IsExtra():
			case !k.named && !operator && kind != "this" && kind != "base" && kind != "=": // punctuation
			case c.IsMissing():
			case k.named:
				out.Children = append(out.Children, p.copyNode(cur, c, kind, src))
			case kind == "this" || kind == "base":
				out.Children = append(out.Children, &syntax.Node{Kind: kind, Field: p.field(cur), Text: kind, Line: out.Line, EndLine: out.EndLine})
			case kind == "=" && out.Kind == "anonymous_object_creation_expression" && len(out.Children) > 0:
				// `new { N = x }` writes the name and the value as siblings.
				out.Children[len(out.Children)-1].Field = "name"
			case operator:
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
