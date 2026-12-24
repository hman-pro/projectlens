package efcore

import (
	"slices"
	"strings"

	"github.com/hman-pro/projectlens/internal/syntax"
)

// snapshot is one generated ModelSnapshot class: what each entity maps to
// after EF Core applied all of its rules.
type snapshot struct {
	context  []*typ                 // the class it names; empty when the member lacks it
	schema   string                 // the model's default
	entities map[string]*snapEntity // by the name written, with type arguments
	order    []string
	extras   []extraTable
}

type snapEntity struct {
	tableName
	base string
}

// tableName is what a mapping states about a table.
type tableName struct {
	name, schema string
	stated       bool // a table name, or that there is none
	schemaStated bool
	none         bool // mapped to a view, a query or nothing
}

func (t tableName) full(schema string) string {
	if t.schemaStated {
		schema = t.schema
	}
	if schema == "" {
		return t.name
	}
	return schema + "." + t.name
}

// extraTable is an owned type and where it is stored.
type extraTable struct {
	model string
	owner *snapEntity
	tableName
}

// readSnapshots reads every snapshot class of the member (research R3).
func (c *code) readSnapshots() []*snapshot {
	var out []*snapshot
	for _, path := range c.in.Snapshots {
		src, err := c.in.Source(path)
		if err != nil {
			continue
		}
		tree, err := c.in.Parse(src)
		if err != nil {
			continue
		}
		f := &file{path: path}
		for _, u := range find(tree, "using_directive") {
			f.usings = append(f.usings, using{target: dotted(u.Last())})
		}
		if p := c.nearestProject(path); p != "" {
			f.project = p
		}
		eachClass(tree, "", func(n *syntax.Node, ns string) {
			if !namesBase(n, "ModelSnapshot") {
				return
			}
			s := &snapshot{entities: map[string]*snapEntity{}}
			for _, a := range find(n, "attribute") {
				if name := dotted(a.Child("name")); name != "DbContext" && !strings.HasSuffix(name, ".DbContext") {
					continue
				}
				if t := find(a, "typeof_expression"); len(t) > 0 {
					s.context = c.find(dotted(t[0].Child("type")), -1, scope{f: f, ns: ns})
				}
			}
			for _, m := range find(n, "method_declaration") {
				if m.Child("name").Str() == "BuildModel" {
					s.read(m.Child("body"))
				}
			}
			out = append(out, s)
		})
	}
	return out
}

// nearestProject is the project of the C# files closest to path.
func (c *code) nearestProject(path string) string {
	for dir := path; ; {
		i := strings.LastIndexByte(dir, '/')
		if i < 0 {
			return ""
		}
		dir = dir[:i]
		for _, p := range c.paths {
			if strings.HasPrefix(p, dir+"/") {
				return c.files[p].project
			}
		}
	}
}

// read collects the calls on the model builder. The generated code is a flat
// list of statements, so every invocation is looked at in source order.
func (s *snapshot) read(body *syntax.Node) {
	for _, call := range find(body, "invocation_expression") {
		args := argNodes(call)
		switch callName(call) {
		case "HasDefaultSchema":
			if len(args) > 0 && args[0].Kind == "string_literal" {
				s.schema = args[0].Text
			}
		case "Entity":
			if len(args) < 2 || args[0].Kind != "string_literal" {
				continue
			}
			name := args[0].Text
			e := s.entities[name]
			if e == nil {
				e = &snapEntity{}
				s.entities[name] = e
				s.order = append(s.order, name)
			}
			s.block(args[1].Child("body"), e, name)
		}
	}
}

// block reads one entity's lambda. An owned type nests its own.
func (s *snapshot) block(body *syntax.Node, e *snapEntity, name string) {
	if body == nil {
		return
	}
	for _, st := range body.Children {
		for _, call := range chain(st.Of("invocation_expression")) {
			args := argNodes(call)
			switch callName(call) {
			case "ToTable":
				e.tableName.set(args)
			case "ToView", "ToSqlQuery", "ToFunction":
				if !e.stated {
					e.tableName = tableName{stated: true, none: true}
				}
			case "HasBaseType":
				if len(args) > 0 && args[0].Kind == "string_literal" {
					e.base = args[0].Text
				}
			case "OwnsOne", "OwnsMany":
				if len(args) < 2 || args[0].Kind != "string_literal" {
					continue
				}
				owned := &snapEntity{}
				model := entityName(args[0].Text)
				s.block(args[len(args)-1].Child("body"), owned, model)
				s.extras = append(s.extras, extraTable{model, e, owned.tableName})
			}
		}
	}
}

// set reads the arguments of a ToTable whose names are literals.
func (t *tableName) set(args []*syntax.Node) {
	if len(args) == 0 {
		return
	}
	switch a := args[0]; {
	case a.Kind == "string_literal":
		*t = tableName{name: a.Text, stated: true}
	case isNull(a):
		*t = tableName{stated: true, none: true}
		return
	default: // only a table builder
		return
	}
	if len(args) > 1 {
		switch a := args[1]; {
		case a.Kind == "string_literal":
			t.schema, t.schemaStated = a.Text, true
		case isNull(a):
			t.schemaStated = true
		}
	}
}

// table is the entity's table through its bases: ok is false when the
// snapshot does not say, and name "" when there is none.
func (s *snapshot) table(name string) (table string, ok bool) {
	for range 16 {
		e := s.entities[name]
		if e == nil {
			return "", false
		}
		if e.none {
			return "", true
		}
		if e.stated {
			return e.full(s.schema), true
		}
		name = e.base
	}
	return "", false
}

// holds reports an entity of the class called name.
func (s *snapshot) holds(name string) bool {
	return s.entities[name] != nil || slices.ContainsFunc(s.order, func(n string) bool { return entityName(n) == name })
}

// entityName is an entity's name in a snapshot without type arguments, a
// nested class written with a dot.
func entityName(s string) string {
	s, _, _ = strings.Cut(s, "<")
	return strings.ReplaceAll(s, "+", ".")
}

// find returns the nodes of the kind under n, in source order.
func find(n *syntax.Node, kind string) []*syntax.Node {
	if n == nil {
		return nil
	}
	var out []*syntax.Node
	if n.Kind == kind {
		out = append(out, n)
	}
	for _, c := range n.Children {
		out = append(out, find(c, kind)...)
	}
	return out
}

func eachClass(n *syntax.Node, ns string, f func(*syntax.Node, string)) {
	for _, ch := range n.Children {
		switch ch.Kind {
		case "file_scoped_namespace_declaration":
			ns = join(ns, dotted(ch.Child("name")))
		case "namespace_declaration":
			eachClass(ch.Child("body"), join(ns, dotted(ch.Child("name"))), f)
		case "class_declaration":
			f(ch, ns)
		}
	}
}

// namesBase reports a base list that names the class by its simple name.
func namesBase(n *syntax.Node, name string) bool {
	list := n.Of("base_list")
	if list == nil {
		return false
	}
	for _, b := range list.Children {
		if d := dotted(b); d == name || strings.HasSuffix(d, "."+name) {
			return true
		}
	}
	return false
}

// callName is the simple name of the method an invocation calls.
func callName(call *syntax.Node) string {
	return dotted(calleeName(call))
}

func calleeName(call *syntax.Node) *syntax.Node {
	fn := call.Child("function")
	if fn.Is("conditional_access_expression") {
		fn = fn.Last()
	}
	if fn.Is("member_access_expression", "member_binding_expression") {
		return fn.Child("name")
	}
	return fn
}

// chain is the calls of `a.F().G()`, first to last.
func chain(call *syntax.Node) []*syntax.Node {
	var out []*syntax.Node
	for call.Is("invocation_expression") {
		out = append([]*syntax.Node{call}, out...)
		call = call.Child("function").Child("expression")
	}
	return out
}

// argNodes are the argument values of an invocation or construction.
func argNodes(call *syntax.Node) []*syntax.Node {
	var out []*syntax.Node
	for _, a := range args(call.Child("arguments")) {
		out = append(out, a.node)
	}
	return out
}

// arg is one argument: its name, when written, and value.
type arg struct {
	name string
	mode string // "out", "ref" or "in"
	node *syntax.Node
	at   int // of a named one: the parameter it is for, from 1, when known (uses.go)
}

func args(list *syntax.Node) []arg {
	if list == nil {
		return nil
	}
	var out []arg
	for _, a := range list.Children {
		if a.Kind == "argument" && a.Last() != nil {
			g := arg{mode: a.Text, node: a.Last()}
			if n := a.Child("name"); n != nil && n != g.node {
				g.name = n.Text
			}
			out = append(out, g)
		}
	}
	return out
}

// isNull reports `null`, cast or not.
func isNull(n *syntax.Node) bool {
	for n.Is("cast_expression", "parenthesized_expression") {
		n = n.Last()
	}
	return n.Is("null_literal")
}
