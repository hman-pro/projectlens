package csharp

import (
	"slices"
	"testing"

	"github.com/hman-pro/projectlens/internal/syntax"
)

func parseTree(t *testing.T, src string) *syntax.Node {
	t.Helper()
	p, err := NewTreeParser()
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	n, err := p.Parse([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// find returns the first node of the kind, in source order.
func find(n *syntax.Node, kind string) *syntax.Node {
	if n == nil || n.Kind == kind {
		return n
	}
	for _, c := range n.Children {
		if f := find(c, kind); f != nil {
			return f
		}
	}
	return nil
}

func TestTreeFieldsTextAndLines(t *testing.T) {
	root := parseTree(t, "class C\n{\n    void M(params int[] xs)\n    {\n        a.B(out var x, key: \"v\");\n        n.P += 1;\n        n.Q++;\n    }\n}\n")
	call := find(root, "invocation_expression")
	if call == nil || call.Line != 5 || call.EndLine != 5 {
		t.Fatalf("invocation = %+v", call)
	}
	fn := call.Child("function")
	if fn == nil || fn.Kind != "member_access_expression" || fn.Child("name").Text != "B" || fn.Child("expression").Text != "a" {
		t.Fatalf("function = %+v", fn)
	}
	args := call.Child("arguments").Children
	if len(args) != 2 || args[0].Text != "out" || args[1].Child("name").Text != "key" {
		t.Fatalf("arguments = %+v", args)
	}
	if v := args[1].Children[len(args[1].Children)-1]; v.Kind != "string_literal" || v.Text != "v" || len(v.Children) != 0 {
		t.Errorf("string literal = %+v", v)
	}
	if as := find(root, "assignment_expression"); as.Text != "+=" {
		t.Errorf("assignment operator = %q", as.Text)
	}
	if u := find(root, "postfix_unary_expression"); u.Text != "++" {
		t.Errorf("unary operator = %q", u.Text)
	}
	m := find(root, "method_declaration")
	if m.Line != 3 || m.EndLine != 8 || m.Child("name").Text != "M" {
		t.Errorf("method = %+v", m)
	}
}

func TestTreeStrings(t *testing.T) {
	for src, want := range map[string]string{
		`"a\"b"`:        `a\"b`,
		`@"a""b"`:       `a"b`,
		`"""a "b" c"""`: `a "b" c`,
		`""`:            ``,
	} {
		root := parseTree(t, "class C { string s = "+src+"; }")
		for _, k := range []string{"string_literal", "verbatim_string_literal", "raw_string_literal"} {
			if n := find(root, k); n != nil && (n.Text != want || len(n.Children) != 0) {
				t.Errorf("%s: %s %q, want %q", src, k, n.Text, want)
			}
		}
	}
}

func TestTreeSkipsErrorsAndComments(t *testing.T) {
	root := parseTree(t, "class C { void A() { x.Y(; } /* c */ void B() { z.W(); } }")
	names := map[string]bool{}
	var walk func(*syntax.Node)
	walk = func(n *syntax.Node) {
		if n.Kind == "comment" || n.Kind == "ERROR" {
			t.Errorf("tree holds a %s node", n.Kind)
		}
		if n.Kind == "method_declaration" {
			names[n.Child("name").Text] = true
		}
		for _, c := range n.Children {
			walk(c)
		}
	}
	walk(root)
	if !names["B"] {
		t.Errorf("method B after the error is missing: %v", names)
	}
}

func TestNodeHelpersAreNilSafe(t *testing.T) {
	var n *syntax.Node
	if n.Child("x") != nil || n.Of("y") != nil || n.Is("z") || n.Last() != nil {
		t.Error("nil node helpers must return zero values")
	}
}

func TestTreeKeepsThisAndBase(t *testing.T) {
	root := parseTree(t, "class C { C() : base(1) { this.X = base.Y; } }")
	if init := find(root, "constructor_initializer"); init.Of("base") == nil {
		t.Errorf("initializer = %+v", init.Children)
	}
	as := find(root, "assignment_expression")
	if l, r := as.Child("left").Child("expression"), as.Child("right").Child("expression"); l == nil || r == nil || l.Kind != "this" || r.Kind != "base" {
		t.Errorf("left = %+v, right = %+v", as.Child("left").Children, as.Child("right").Children)
	}
}

func TestTreeNamesAnonymousMembers(t *testing.T) {
	root := parseTree(t, "class C { void M() { x = new { a, N = b.C }; } }")
	var fields []string
	for _, c := range find(root, "anonymous_object_creation_expression").Children {
		fields = append(fields, c.Field)
	}
	if want := []string{"", "name", ""}; !slices.Equal(fields, want) {
		t.Errorf("fields = %q, want %q", fields, want)
	}
}
