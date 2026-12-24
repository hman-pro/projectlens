package efcore

import (
	"slices"
	"strings"

	"github.com/hman-pro/projectlens/internal/dataaccess"
	"github.com/hman-pro/projectlens/internal/syntax"
)

// mapping is one entity of a context: what the mapping code says about it, and
// the tables it ends up in.
type mapping struct {
	ent *entity
	tableName
	hidden   bool   // the source does not show the name
	foreign  bool   // code the member lacks configures it: a default is not certain
	builtin  string // Identity's default table
	strategy string // "tpt" or "tpc" where the entity asks for it
	ignored  bool
	owned    bool

	tables []string // several when the snapshots in use disagree
	// source is one of dataaccess's Name constants; "" for an entity mapped to
	// no table.
	source string
}

// mapper reads the mapping code of one context (research R4): the walker runs
// its OnModelCreating with the model builder as a value.
type mapper struct {
	r          *reader
	x          *dbContext
	schema     string
	renamed    bool // names are rewritten in a way the source does not show
	convention bool // a convention rewrites the default names
	noSetNames bool
	extras     []*mapping // owned types
	configured map[*typ]bool
}

// passed notes entity builders that go to code the member does not hold.
func (m *mapper) passed(vals []*value) {
	for _, v := range vals {
		if v.is(kEntity) && v.of != nil {
			v.of.hidden = true
		}
	}
}

func (m *mapper) entity(e *entity) *mapping {
	if e == nil {
		return &mapping{} // configured, but nobody knows what
	}
	x := m.x
	if x.maps[e] == nil {
		x.maps[e] = &mapping{ent: e}
		x.order = append(x.order, e)
	}
	return x.maps[e]
}

// readMapping fills x.maps from the context's sets and its mapping code.
func (r *reader) readMapping(x *dbContext) []*mapping {
	m := &mapper{r: r, x: x, configured: map[*typ]bool{}}
	for _, s := range x.sets {
		if s.of.param == "" {
			if v := r.valueOf(s.of); v.is(kObject) && v.ent != nil {
				m.entity(v.ent)
			}
		}
	}
	if x.identity {
		for _, s := range identitySets {
			if set := x.set(s.set); set != nil {
				if v := r.valueOf(set.of); v.is(kObject) && v.ent != nil {
					m.entity(v.ent).builtin = s.table
				}
			}
		}
	}
	if ms, _ := r.c.methods(x.in, "ConfigureConventions"); len(ms) > 0 {
		m.noSetNames = slices.ContainsFunc(find(ms[0].node.Child("body"), "identifier"), func(n *syntax.Node) bool {
			return n.Text == "TableNameFromDbSetConvention"
		})
	}
	m.convention = slices.ContainsFunc(r.names[x.typ.name], func(f *file) bool { return f.convention })
	if ms, in := r.c.methods(x.in, "OnModelCreating"); len(ms) > 0 {
		w := &walker{r: r, s: r.c.memberScope(ms[0], in), self: &x.in, env: newEnv(nil, false), sink: newSink(), mapping: m}
		w.declareParams(ms[0].node.Child("parameters"), []*value{{kind: kModel}})
		w.eval(ms[0].node.Child("body"))
	}
	for _, e := range x.order {
		if c := m.attribute(e.typ, "EntityTypeConfiguration"); c != nil {
			for _, t := range find(c.node, "typeof_expression") {
				if ts := r.c.find(dotted(t.Child("type")), -1, e.typ.scopeIn(c.f)); len(ts) > 0 {
					m.configure(r.c.instance(ts[0]))
				}
			}
		}
	}
	for _, e := range slices.Clone(x.order) {
		p := x.maps[e]
		if m.attribute(e.typ, "NotMapped") != nil || m.attribute(e.typ, "Owned") != nil {
			p.ignored = true
		}
	}
	for _, e := range x.order {
		p := x.maps[e]
		p.tables, p.source = m.table(p, 0)
	}
	return m.extras
}

func (p *mapping) mapped() bool { return !p.ignored && !p.owned }

// table is the entity's table by EF Core's rules for mapping code (FR-005).
func (m *mapper) table(p *mapping, depth int) ([]string, string) {
	unreadable := func() ([]string, string) { return nil, dataaccess.NameUnreadable }
	switch {
	case p.none:
		return nil, ""
	case m.renamed || p.hidden:
		return unreadable()
	case p.stated:
		return []string{p.full(m.schema)}, dataaccess.NameExplicit
	}
	if t, ok := m.tableAttribute(p.ent.typ); ok {
		if t.name == "" {
			return unreadable()
		}
		return []string{t.full(m.schema)}, dataaccess.NameExplicit
	}
	base := m.base(p.ent.typ)
	strategy := p.strategy
	for b := base; b != nil && strategy == ""; b = m.base(b.ent.typ) {
		strategy = b.strategy
	}
	switch {
	case base != nil && strategy == "" && depth < 16:
		return m.table(base, depth+1)
	case strategy == "tpc" && p.ent.typ != nil && p.ent.typ.abstract():
		return nil, ""
	case p.builtin != "":
		return []string{tableName{name: p.builtin}.full(m.schema)}, dataaccess.NameBuiltin
	case p.foreign || m.convention:
		return unreadable()
	}
	name := p.ent.name[strings.LastIndexByte(p.ent.name, '.')+1:]
	if s := m.x.setNames(m.r, p.ent); len(s) == 1 && !m.noSetNames {
		name = s[0]
	}
	return []string{tableName{name: name}.full(m.schema)}, dataaccess.NameDefault
}

// setNames are the names of the context's sets of an entity. EF Core takes the
// set's name only when there is one.
func (x *dbContext) setNames(r *reader, e *entity) []string {
	var out []string
	for _, s := range x.sets {
		if v := r.valueOf(s.of); v.is(kObject) && v.ent == e {
			out = append(out, s.name)
		}
	}
	return out
}

// base is the mapping of the nearest base class that is an entity.
func (m *mapper) base(t *typ) *mapping {
	seen := map[*typ]bool{}
	for t != nil && !seen[t] {
		seen[t] = true
		var up *typ
		for _, b := range m.r.c.flatBases(t) {
			if len(b.typs) > 0 && b.typs[0].kind != "interface" {
				up = b.typs[0]
			}
		}
		if up == nil {
			return nil
		}
		if p := m.x.maps[m.r.entityOf(up)]; p != nil && p.mapped() {
			return p
		}
		t = up
	}
	return nil
}

type attribute struct {
	f    *file
	node *syntax.Node
}

// attribute finds an attribute written on a class itself.
func (m *mapper) attribute(t *typ, name string) *attribute {
	if t == nil {
		return nil
	}
	m.r.c.loadType(t)
	for _, d := range t.decls {
		for _, l := range d.node.Children {
			if l.Kind != "attribute_list" {
				continue
			}
			for _, a := range l.Children {
				n := dotted(a.Child("name"))
				n = strings.TrimSuffix(n[strings.LastIndexAny(n, ".:")+1:], "Attribute")
				if a.Kind == "attribute" && n == name {
					return &attribute{d.f, a}
				}
			}
		}
	}
	return nil
}

// tableAttribute reads [Table], which a class inherits from bases that are no
// entities. The name is "" when the source does not show it.
func (m *mapper) tableAttribute(t *typ) (tableName, bool) {
	seen := map[*typ]bool{}
	for ; t != nil && !seen[t]; t = m.up(t) {
		seen[t] = true
		if len(seen) > 1 {
			if p := m.x.maps[m.r.entityOf(t)]; p != nil && p.mapped() {
				return tableName{}, false
			}
		}
		a := m.attribute(t, "Table")
		if a == nil {
			continue
		}
		in := m.r.c.instance(t)
		s := t.scopeIn(a.f)
		s.binds = in.binds
		w := &walker{r: m.r, s: s, self: &in, env: newEnv(nil, false), sink: newSink()}
		out := tableName{stated: true}
		for _, x := range a.node.Of("attribute_argument_list").Kids() {
			v := w.eval(x.Last())
			if n := x.Child("name"); n != nil && n != x.Last() && n.Text == "Schema" {
				if !v.is(kString) {
					return tableName{}, true
				}
				out.schema, out.schemaStated = v.str, true
			} else if v.is(kString) && out.name == "" {
				out.name = v.str
			}
		}
		return out, true
	}
	return tableName{}, false
}

func (m *mapper) up(t *typ) *typ {
	for _, b := range m.r.c.flatBases(t) {
		if len(b.typs) > 0 && b.typs[0].kind != "interface" {
			return b.typs[0]
		}
	}
	return nil
}

func holdsBuilder(vals []*value) bool {
	return slices.ContainsFunc(vals, func(v *value) bool { return v.is(kModel) || v.is(kEntity) })
}

// builderCall evaluates a method called on the model builder or the builder of
// an entity.
func (w *walker) builderCall(v *value, name string, nameNode, n *syntax.Node) *value {
	if m, in := w.extension(v, name, n); m != nil {
		s := w.withTypeArgs(m, w.r.c.memberScope(m, in), nameNode)
		got := w.enter(m, in, nil, s, append([]*value{v}, w.args(n, nil)...), n)
		if got == nil {
			got = v
		}
		return got
	}
	if v.kind == kModel {
		return w.modelCall(v, name, nameNode, n)
	}
	return w.entityCall(v, name, nameNode, n)
}

// named is the entity that a call names: by a type argument, a typeof or a
// string.
func (w *walker) named(nameNode, n *syntax.Node) *entity {
	var r tref
	if t := typeArgs(nameNode); len(t) == 1 {
		r = w.typeRef(t[0])
	} else if a := argNodes(n); len(a) > 0 {
		switch v := w.eval(a[0]); {
		case a[0].Kind == "typeof_expression":
			r = w.typeRef(a[0].Child("type"))
		case v.is(kString):
			return w.r.lookup(entityName(v.str), w.s.f.project)
		}
	}
	if v := w.r.valueOf(r); v.is(kObject) {
		return v.ent
	}
	return nil
}

func (w *walker) modelCall(v *value, name string, nameNode, n *syntax.Node) *value {
	m := w.mapping
	nodes := argNodes(n)
	switch name {
	case "Entity", "SharedTypeEntity":
		e := w.named(nameNode, n)
		if name == "SharedTypeEntity" && len(nodes) > 0 && nodes[0].Kind == "string_literal" {
			e = w.r.named(entityName(nodes[0].Text))
		}
		b := &value{kind: kEntity, of: m.entity(e)}
		if w.configured(nodes, b) {
			return v
		}
		return b
	case "Owned":
		if e := w.named(nameNode, n); e != nil {
			m.entity(e).owned = true
		}
	case "Ignore":
		if e := w.named(nameNode, n); e != nil {
			m.entity(e).ignored = true
		}
	case "HasDefaultSchema":
		if a := w.args(n, nil); len(a) > 0 && a[0].is(kString) {
			m.schema = a[0].str
		} else if len(nodes) > 0 && !isNull(nodes[0]) {
			m.renamed = true
		}
	case "ApplyConfiguration":
		for _, a := range w.args(n, nil) {
			if a.is(kObject) && a.in.typ != nil {
				m.configure(a.in)
			}
		}
	case "ApplyConfigurationsFromAssembly":
		project := w.s.f.project
		if t := find(n.Child("arguments"), "typeof_expression"); len(t) > 0 {
			if r := w.typeRef(t[0].Child("type")); len(r.typs) > 0 {
				project = r.typs[0].project
			}
		}
		for _, t := range w.r.c.types {
			if t.project == project && t.arity == 0 && t.kind == "class" && w.r.configuration(t) {
				if in := w.r.c.instance(t); !t.abstract() {
					m.configure(in)
				}
			}
		}
	default:
		w.args(n, nil)
	}
	return v
}

// configured runs the lambda or method that an argument gives for a builder.
func (w *walker) configured(nodes []*syntax.Node, b *value) bool {
	for _, a := range nodes {
		switch {
		case a.Is("lambda_expression", "anonymous_method_expression"):
			w.lambda(a, []*value{b})
			return true
		case a.Is("identifier", "member_access_expression") && w.self != nil:
			ms, in := w.r.c.methods(*w.self, dotted(a)[strings.LastIndexByte(dotted(a), '.')+1:])
			if len(ms) == 0 {
				if v := w.eval(a); v == nil {
					w.mapping.passed([]*value{b})
				}
				continue
			}
			w.enter(ms[0], in, nil, w.r.c.memberScope(ms[0], in), []*value{b}, &syntax.Node{})
			return true
		}
	}
	return false
}

// configuration reports a class that implements IEntityTypeConfiguration.
func (r *reader) configuration(t *typ) bool {
	seen := map[*typ]bool{}
	var up func(*typ) bool
	up = func(t *typ) bool {
		if seen[t] {
			return false
		}
		seen[t] = true
		for _, b := range r.c.flatBases(t) {
			if len(b.typs) == 0 && strings.HasSuffix(b.name, "IEntityTypeConfiguration") || slices.ContainsFunc(b.typs, up) {
				return true
			}
		}
		return false
	}
	return up(t)
}

// configure runs a configuration class once.
func (m *mapper) configure(in instance) {
	if m.configured[in.typ] {
		return
	}
	m.configured[in.typ] = true
	c := m.r.c
	ms, owner := c.methods(in, "Configure")
	for _, x := range ms {
		ps := params(x.node.Child("parameters"))
		if len(ps) == 0 {
			continue
		}
		s := c.memberScope(x, owner)
		r := c.ref(ps[0].typeNode, s)
		if r.name != "EntityTypeBuilder" || len(r.args) != 1 {
			continue
		}
		if v := m.r.valueOf(r.args[0]); v.is(kObject) && v.ent != nil {
			w := &walker{r: m.r, s: s, self: &in, env: newEnv(nil, false), sink: newSink(), mapping: m}
			w.declareParams(x.node.Child("parameters"), []*value{{kind: kEntity, of: m.entity(v.ent)}})
			w.eval(x.node.Child("body"))
		}
	}
}

// ownMethods are the prefixes of the methods that EF Core and its providers
// define on an entity's builder. Any other may give it a name.
var ownMethods = []string{"Has", "Is", "Use", "With", "To", "For", "Insert", "Update", "Delete", "Property", "Primitive", "Complex",
	"Navigation", "Indexer", "Ignore", "Split", "AutoInclude"}

func (w *walker) entityCall(v *value, name string, nameNode, n *syntax.Node) *value {
	p := v.of
	if p == nil { // a relation: only its join entity matters
		if name == "UsingEntity" {
			w.usingEntity(nameNode, n)
		}
		w.args(n, nil)
		return v
	}
	switch name {
	case "ToTable", "SetTableName":
		w.toTable(p, n)
		return v
	case "ToView", "ToSqlQuery", "ToFunction", "SetViewName":
		w.args(n, nil)
		if !p.stated {
			p.tableName, p.hidden = tableName{stated: true, none: true}, false
		}
		return v
	case "SetSchema":
		if a := w.args(n, nil); len(a) > 0 && a[0].is(kString) {
			p.schema, p.schemaStated = a[0].str, true
		} else {
			p.hidden = true
		}
		return v
	case "UseTptMappingStrategy", "UseTpcMappingStrategy":
		p.strategy = strings.ToLower(name[3:6])
		return v
	case "OwnsOne", "OwnsMany":
		return w.owns(p, nameNode, n)
	case "HasMany", "HasOne":
		w.args(n, nil)
		return &value{kind: kEntity}
	}
	w.args(n, nil)
	if !slices.ContainsFunc(ownMethods, func(s string) bool { return strings.HasPrefix(name, s) }) {
		p.foreign = true
		return v
	}
	switch name {
	case "Ignore", "HasNoKey", "HasQueryFilter", "HasAnnotation", "HasBaseType", "HasComment", "HasTrigger", "UsePropertyAccessMode",
		"HasChangeTrackingStrategy", "UseTphMappingStrategy", "HasCheckConstraint", "InsertUsingStoredProcedure", "UpdateUsingStoredProcedure", "DeleteUsingStoredProcedure":
		return v
	}
	return nil
}

// toTable reads ToTable: a name and schema the source shows, or not.
func (w *walker) toTable(p *mapping, n *syntax.Node) {
	list := args(n.Child("arguments"))
	if len(list) == 0 || list[0].node.Is("lambda_expression") {
		w.args(n, nil)
		return
	}
	vals := w.args(n, nil)
	t := tableName{stated: true}
	hidden := false
	for i, a := range list {
		switch schema := a.name == "schema" || a.name == "" && i == 1; {
		case a.node.Is("lambda_expression"):
		case schema && isNull(a.node):
			t.schemaStated = true
		case schema && vals[i].is(kString):
			t.schema, t.schemaStated = vals[i].str, true
		case i > 1:
		case !schema && isNull(a.node):
			t.none = true
		case !schema && vals[i].is(kString):
			t.name = vals[i].str
		default:
			hidden = true
		}
	}
	p.tableName, p.hidden = t, hidden
}

// owns reads an owned type: part of its owner, unless it states a table.
func (w *walker) owns(p *mapping, nameNode, n *syntax.Node) *value {
	owned := &mapping{owned: true}
	nodes := argNodes(n)
	name := ""
	for _, a := range nodes {
		if !a.Is("lambda_expression") {
			if v := w.eval(a); v.is(kString) {
				name = v.str
			}
			continue
		}
		if body := a.Child("body"); body.Is("member_access_expression") && owned.ent == nil && name == "" {
			var v *value
			w.block(true, func() {
				var row *value
				if p.ent != nil && p.ent.typ != nil {
					row = w.r.object(w.r.c.instance(p.ent.typ))
				}
				w.env.declare(a.Child("parameters").Str(), row)
				v = w.eval(body)
			})
			if v.is(kQuery) {
				v = v.elem
			}
			if v.is(kObject) {
				owned.ent = v.ent
			}
			name = dotted(body.Child("name"))
			continue
		}
		w.lambda(a, []*value{{kind: kEntity, of: owned}})
	}
	if t := typeArgs(nameNode); len(t) == 1 {
		if v := w.typed(t[0]); v.is(kObject) {
			owned.ent = v.ent
		}
	}
	if owned.ent == nil {
		owned.ent = &entity{name: name}
	}
	w.mapping.extras = append(w.mapping.extras, owned)
	return &value{kind: kEntity, of: owned}
}

// usingEntity reads the join entity of a many-to-many relation.
func (w *walker) usingEntity(nameNode, n *syntax.Node) {
	var e *entity
	if a := argNodes(n); len(a) > 0 && a[0].Kind == "string_literal" {
		e = w.r.named(a[0].Text)
	} else if t := typeArgs(nameNode); len(t) > 0 {
		if v := w.typed(t[len(t)-1]); v.is(kObject) {
			e = v.ent
		}
	}
	if e == nil {
		return
	}
	if a := argNodes(n); len(a) > 0 && a[len(a)-1].Is("lambda_expression") {
		w.lambda(a[len(a)-1], []*value{{kind: kEntity, of: w.mapping.entity(e)}})
	} else {
		w.mapping.entity(e)
	}
}
