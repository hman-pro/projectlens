package dataaccess

import (
	"path"
	"slices"
	"strings"

	"github.com/hman-pro/projectlens/internal/classifier"
	"github.com/hman-pro/projectlens/internal/syntax"
)

// frameworkDjango is MappedModel.Framework for Django models.
const frameworkDjango = "django"

// djangoRoots are the names of Django's own abstract model classes: a class
// that reaches one through its bases is a model (research R2).
var djangoRoots = map[string]bool{
	"django.db.models.Model":                                   true,
	"django.db.models.base.Model":                              true,
	"django.contrib.gis.db.models.Model":                       true,
	"django.contrib.auth.models.AbstractUser":                  true,
	"django.contrib.auth.models.AbstractBaseUser":              true,
	"django.contrib.auth.base_user.AbstractBaseUser":           true,
	"django.contrib.auth.models.PermissionsMixin":              true,
	"django.contrib.sessions.base_session.AbstractBaseSession": true,
}

const djangoUser = "django.contrib.auth.models.User"

// djangoBuiltins are Django's own concrete models: qualified name to app
// label and fixed table.
var djangoBuiltins = map[string]struct{ label, table string }{
	djangoUser:                                       {"auth", "auth_user"},
	"django.contrib.auth.models.Group":               {"auth", "auth_group"},
	"django.contrib.auth.models.Permission":          {"auth", "auth_permission"},
	"django.contrib.contenttypes.models.ContentType": {"contenttypes", "django_content_type"},
	"django.contrib.sessions.models.Session":         {"sessions", "django_session"},
	"django.contrib.admin.models.LogEntry":           {"admin", "django_admin_log"},
	"django.contrib.sites.models.Site":               {"sites", "django_site"},
}

var djangoAppConfigs = map[string]bool{
	"django.apps.AppConfig": true, "django.apps.config.AppConfig": true,
}

// maxProjectHops bounds how many projects one name is followed through.
const maxProjectHops = 3

// maxMetaDepth bounds a chain of Meta classes that extend each other.
const maxMetaDepth = 8

// qname is a qualified name inside one project of the member.
type qname struct{ project, name string }

// pyClass is one Python class of the member, model or not (a manager and a
// nested Meta are classes too).
type pyClass struct {
	fc     *fileCtx
	sym    int                       // index into fc.f.Symbols
	qual   string                    // <module>.<Class>[.<Nested>]
	fields map[string][]syntax.Field // class-body bindings by name, in source order

	written [][]string // the dotted names in the base list, in order
	bases   []*pyClass // resolved bases, in written order
	// external holds the names a base the member does not declare may denote.
	external []string
	mro      []*pyClass // the class, then its ancestors in the member
	model    *djangoModel
	abstract *bool // memo of isAbstract
}

// djangoModel is a model class: one of the member (cls set) or one of
// Django's own (cls nil).
type djangoModel struct {
	cls      *pyClass
	qual     string
	label    string // app label, "" when the source does not show it
	abstract bool   // maps no table: table and nameSource are ""
	table    string // "" when abstract or NameUnreadable
	// nameSource is one of the Name* constants; a proxy has its concrete
	// parent's.
	nameSource string
}

// mapped is the model as a result lists it; not for an abstract one.
func (m *djangoModel) mapped() MappedModel {
	out := MappedModel{Framework: frameworkDjango, Model: m.qual, Table: m.table, NameSource: m.nameSource}
	if m.cls != nil {
		out.File = m.cls.fc.f.Path
		out.Line = m.cls.fc.f.Symbols[m.cls.sym].LineStart
	}
	return out
}

// boundValue is an expression bound to a module-level or class-body name.
type boundValue struct {
	fc   *fileCtx
	in   *pyClass // the class whose body binds it, nil at module level
	expr *syntax.Expr
	aug  bool
}

// appConfig is what an AppConfig subclass says of its app; ok is false when
// the label is computed or two configurations disagree.
type appConfig struct {
	label string
	ok    bool
}

// djangoIndex answers what one member's classes and models are. Its files
// leave out everything that is not Python, test files and migrations: they
// hold no model and no access (FR-014).
//
//   - files, file: the files to look for accesses in.
//   - classesAt, modelsAt: what a dotted name denotes in a file. The file's
//     own project is asked first, then the whole member (FR-012); more than
//     one answer means the code allows each.
//   - enclosingModel: the model whose body or method holds a symbol.
//   - userModels: the configured user model.
//
// It reads files only while it is built; queries fill memo tables, so it is
// not safe for concurrent use.
type djangoIndex struct {
	files    []*fileCtx
	models   []*djangoModel // the member's own, abstract ones included, in file order
	rec      *recogniser    // names: the shared name resolver
	byPath   map[string]*fileCtx
	classes  map[qname][]*pyClass
	bySym    map[*fileCtx]map[int]*pyClass
	values   map[qname][]boundValue
	projects map[string][]string // top-level package -> projects holding it
	plain    map[qname]bool      // modules that are no package
	configs  map[qname]appConfig // by app package
	builtins map[string]*djangoModel
	users    map[string][]string // project -> AUTH_USER_MODEL literals
	userProj []string            // the keys of users, in file order
}

func newDjangoIndex(files []syntax.FileResult) *djangoIndex {
	ix := &djangoIndex{
		rec:    &recogniser{rx: newPyReexports(files)},
		byPath: map[string]*fileCtx{}, classes: map[qname][]*pyClass{},
		bySym: map[*fileCtx]map[int]*pyClass{}, values: map[qname][]boundValue{},
		projects: map[string][]string{}, plain: map[qname]bool{},
		configs: map[qname]appConfig{}, builtins: map[string]*djangoModel{},
		users: map[string][]string{},
	}
	for q, b := range djangoBuiltins {
		ix.builtins[q] = &djangoModel{qual: q, label: b.label, table: b.table, nameSource: NameBuiltin}
	}
	var all []*pyClass
	for i := range files {
		if f := &files[i]; f.Language == "python" && !noModelFile(f) {
			all = append(all, ix.addFile(f)...)
		}
	}
	for _, c := range all {
		ix.resolveBases(c)
	}
	for _, c := range all {
		c.mro = linearise(c)
	}
	for _, c := range all {
		ix.addAppConfig(c)
	}
	for _, c := range all {
		if m := ix.modelOf(c); m != nil {
			ix.models = append(ix.models, m)
		}
	}
	return ix
}

// noModelFile reports a test file or a module of a `migrations` package. The
// indexer hands over no test files; the check keeps the rule here too.
func noModelFile(f *syntax.FileResult) bool {
	if classifier.ClassifyPath(f.Path, classifier.Config{}).IsTest {
		return true
	}
	return slices.Contains(strings.Split(packageOf(f), "."), "migrations")
}

func isInit(f *syntax.FileResult) bool { return path.Base(f.Path) == "__init__.py" }

// packageOf is the package that holds the file's module: the module itself
// for an __init__.py.
func packageOf(f *syntax.FileResult) string {
	if isInit(f) {
		return f.Package
	}
	return parentOf(f.Package)
}

func lastSegment(q string) string { return q[strings.LastIndexByte(q, '.')+1:] }

// addFile records the file's classes, their fields and its module-level
// values, and returns the classes in source order.
func (ix *djangoIndex) addFile(f *syntax.FileResult) []*pyClass {
	fc := newFileCtx(f)
	ix.files = append(ix.files, fc)
	ix.byPath[f.Path] = fc
	if top, _, _ := strings.Cut(f.Package, "."); !slices.Contains(ix.projects[top], f.Project) {
		ix.projects[top] = append(ix.projects[top], f.Project)
	}
	if !isInit(f) {
		ix.plain[qname{f.Project, f.Package}] = true
	}

	var out []*pyClass
	syms := map[int]*pyClass{}
	ix.bySym[fc] = syms
	for i, s := range f.Symbols {
		if !typeKinds[s.Kind] {
			continue
		}
		c := &pyClass{fc: fc, sym: i, qual: fc.enclosingClass(i), fields: map[string][]syntax.Field{}}
		syms[i] = c
		k := qname{f.Project, c.qual}
		ix.classes[k] = append(ix.classes[k], c)
		out = append(out, c)
	}
	for _, r := range f.Refs {
		if c := syms[r.FromSymbol]; c != nil && r.Kind == syntax.RefBase {
			c.written = append(c.written, strings.Split(joinDot(r.Qualifier, r.Name), "."))
		}
	}
	bind := func(name string, v boundValue) {
		k := qname{f.Project, name}
		ix.values[k] = append(ix.values[k], v)
		if lastSegment(name) == "AUTH_USER_MODEL" && v.expr.Kind == syntax.ExprString {
			if ix.users[f.Project] == nil {
				ix.userProj = append(ix.userProj, f.Project)
			}
			if !slices.Contains(ix.users[f.Project], v.expr.Text) {
				ix.users[f.Project] = append(ix.users[f.Project], v.expr.Text)
			}
		}
	}
	for _, fd := range f.Fields {
		c := syms[fd.FromSymbol]
		if c == nil || fd.Outside || fd.Value == nil {
			continue
		}
		c.fields[fd.Name] = append(c.fields[fd.Name], fd)
		bind(joinDot(c.qual, fd.Name), boundValue{fc: fc, in: c, expr: fd.Value, aug: fd.Aug})
	}
	for i := range f.Assigns {
		if a := &f.Assigns[i]; a.FromSymbol < 0 {
			bind(joinDot(f.Package, a.Target), boundValue{fc: fc, expr: &a.Value, aug: a.Aug})
		}
	}
	return out
}

// --- names ---

// search returns the qualified names parts may denote in fc for which has
// holds: those of fc's project, else those of the other projects of the
// member, each followed through its own project's re-exports. A name that a
// found one merely re-exports is left out: the definition hides it.
func (ix *djangoIndex) search(fc *fileCtx, parts []string, has func(qname) bool) []qname {
	project := fc.f.Project
	var found, frontier []qname
	seen := map[qname]bool{}
	add := func(k qname) {
		if seen[k] {
			return
		}
		seen[k] = true
		if has(k) {
			found = append(found, k)
		} else if !ix.owns(k) {
			frontier = append(frontier, k)
		}
	}
	for _, q := range ix.rec.names(fc, -1, parts) {
		add(qname{project, q})
	}
	for hop := 0; hop < maxProjectHops && len(found) == 0 && len(frontier) > 0; hop++ {
		from := frontier
		frontier = nil
		for _, k := range from {
			top, _, _ := strings.Cut(k.name, ".")
			for _, p := range ix.projects[top] {
				if p == k.project {
					continue
				}
				for _, q := range ix.rec.rx.expand(p, k.name) {
					add(qname{p, q})
				}
			}
		}
	}
	if len(found) < 2 {
		return found
	}
	var out []qname
	for _, k := range found {
		hidden := slices.ContainsFunc(found, func(o qname) bool {
			return o != k && o.project == k.project &&
				slices.Contains(ix.rec.rx.expand(o.project, o.name), k.name) &&
				!slices.Contains(ix.rec.rx.expand(k.project, k.name), o.name)
		})
		if !hidden {
			out = append(out, k)
		}
	}
	return out
}

// owns reports whether a module of k's project holds (or would hold) the
// name, so that no other project's module of the same name is asked.
func (ix *djangoIndex) owns(k qname) bool {
	parent := parentOf(k.name)
	if ix.rec.rx.modules[[2]string{k.project, parent}] {
		return true
	}
	for p := parent; p != ""; p = parentOf(p) {
		if ix.plain[qname{k.project, p}] {
			return true
		}
	}
	return false
}

// resolveClass returns the classes a dotted name denotes in fc, module-level
// aliases (`Base = models.Model`) followed, and, when the member declares
// none, the names it may denote outside the member. not is left out: the
// class whose base is being resolved (`class Order(Order)`).
func (ix *djangoIndex) resolveClass(fc *fileCtx, parts []string, not *pyClass, depth int) ([]*pyClass, []string) {
	declared := func(k qname) []*pyClass {
		cs := ix.classes[k]
		if not != nil && slices.Contains(cs, not) {
			cs = slices.DeleteFunc(slices.Clone(cs), func(c *pyClass) bool { return c == not })
		}
		return cs
	}
	aliases := func(k qname) (out []boundValue) {
		for _, v := range ix.values[k] {
			if _, ok := dotted(v.expr); ok && v.in == nil && !v.aug {
				out = append(out, v)
			}
		}
		return out
	}
	keys := ix.search(fc, parts, func(k qname) bool {
		return len(declared(k)) > 0 || depth < maxAliasDepth && len(aliases(k)) > 0
	})
	var classes []*pyClass
	var external []string
	for _, k := range keys {
		cs := declared(k)
		if len(cs) == 0 {
			for _, v := range aliases(k) {
				ps, _ := dotted(v.expr)
				more, ext := ix.resolveClass(v.fc, ps, not, depth+1)
				cs, external = append(cs, more...), append(external, ext...)
			}
		}
		for _, c := range cs {
			if !slices.Contains(classes, c) {
				classes = append(classes, c)
			}
		}
	}
	if len(classes) > 0 {
		return classes, nil
	}
	return nil, append(external, ix.rec.names(fc, -1, parts)...)
}

// text evaluates a string expression in the body of class in (nil: module
// level): a literal, or a name or class constant bound to one. None is "".
// ok is false for anything computed, or bound to different values.
func (ix *djangoIndex) text(fc *fileCtx, in *pyClass, e *syntax.Expr, depth int) (string, bool) {
	switch e.Kind {
	case syntax.ExprString:
		// The literal is as written between its quotes.
		s := strings.NewReplacer(`\"`, `"`, `\'`, `'`).Replace(e.Text)
		return s, !strings.Contains(s, `\`)
	case syntax.ExprNull:
		return "", true
	}
	parts, ok := dotted(e)
	if !ok || depth >= maxAliasDepth {
		return "", false
	}
	var vals []boundValue
	if in != nil && len(parts) == 1 {
		vals = ix.values[qname{fc.f.Project, joinDot(in.qual, parts[0])}]
	}
	if len(vals) == 0 {
		for _, k := range ix.search(fc, parts, func(k qname) bool { return len(ix.values[k]) > 0 }) {
			vals = append(vals, ix.values[k]...)
		}
	}
	return ix.agree(vals, depth+1)
}

// agree is the one string all bindings of a name hold.
func (ix *djangoIndex) agree(vals []boundValue, depth int) (string, bool) {
	var out string
	for i, v := range vals {
		s, ok := ix.text(v.fc, v.in, v.expr, depth)
		if !ok || v.aug || i > 0 && s != out {
			return "", false
		}
		out = s
	}
	return out, len(vals) > 0
}

// field is the string the class body c binds to name.
func (ix *djangoIndex) field(c *pyClass, name string) (string, bool) {
	var vals []boundValue
	for _, fd := range c.fields[name] {
		vals = append(vals, boundValue{fc: c.fc, in: c, expr: fd.Value, aug: fd.Aug})
	}
	return ix.agree(vals, 0)
}

// flag is the boolean the class body c binds to name.
func (c *pyClass) flag(name string) (value, ok bool) {
	for i, fd := range c.fields[name] {
		v := fd.Value.Text == "True"
		if fd.Aug || fd.Value.Kind != syntax.ExprLiteral || !v && fd.Value.Text != "False" || i > 0 && v != value {
			return false, false
		}
		value = v
	}
	return value, true
}

// --- classes ---

func (ix *djangoIndex) resolveBases(c *pyClass) {
	for _, parts := range c.written {
		cs, ext := ix.resolveClass(c.fc, parts, c, 0)
		c.bases = append(c.bases, cs...)
		c.external = append(c.external, ext...)
	}
}

// linearise orders c and its ancestors as Python's method resolution does:
// every class before its bases, bases in written order.
func linearise(c *pyClass) []*pyClass {
	var out []*pyClass
	seen := map[*pyClass]bool{}
	var visit func(*pyClass)
	visit = func(c *pyClass) {
		if seen[c] {
			return
		}
		seen[c] = true
		for _, b := range slices.Backward(c.bases) {
			visit(b)
		}
		out = append(out, c)
	}
	visit(c)
	slices.Reverse(out)
	return out
}

// reaches reports whether c derives from a class outside the member whose
// name satisfies is (or from a member's own copy of it).
func (c *pyClass) reaches(is func(string) bool) bool {
	for i, a := range c.mro {
		if i > 0 && is(a.qual) || slices.ContainsFunc(a.external, is) {
			return true
		}
	}
	return false
}

func isDjangoModelName(q string) bool {
	_, builtin := djangoBuiltins[q]
	return builtin || djangoRoots[q]
}

func (c *pyClass) isModel() bool { return !djangoRoots[c.qual] && c.reaches(isDjangoModelName) }

// --- Meta ---

// metaRef is a Meta class reached from another one. ofModel marks the Meta
// of an abstract model, whose `abstract` Django resets before a subclass
// can see it.
type metaRef struct {
	meta    *pyClass
	ofModel bool
}

// ownMeta is the Meta class written in c's body, or nil.
func (ix *djangoIndex) ownMeta(c *pyClass) *pyClass {
	s := c.fc.f.Symbols[c.sym]
	var out *pyClass
	for _, m := range ix.classes[qname{c.fc.f.Project, c.qual + ".Meta"}] {
		// The line range tells apart two classes of one name in a file.
		if ms := m.fc.f.Symbols[m.sym]; m.fc == c.fc && ms.LineStart >= s.LineStart && ms.LineEnd <= s.LineEnd {
			out = m
		}
	}
	return out
}

// metaIn is the attribute Meta as Python finds it along classes: Django
// removes it from a concrete model and keeps it on an abstract one.
func (ix *djangoIndex) metaIn(classes []*pyClass) *metaRef {
	for _, c := range classes {
		model := c.isModel()
		if m := ix.ownMeta(c); m != nil && (!model || ix.isAbstract(c)) {
			return &metaRef{m, model}
		}
	}
	return nil
}

// effectiveMeta is the Meta that gives c its options: its own, else the one
// it inherits. Nil when there is none.
func (ix *djangoIndex) effectiveMeta(c *pyClass) *pyClass {
	if m := ix.ownMeta(c); m != nil {
		return m
	}
	if r := ix.metaIn(c.mro[1:]); r != nil {
		return r.meta
	}
	return nil
}

// metaBases are the Meta classes meta extends. known is false when one lies
// outside the member and is not Django's: it may set any option.
func (ix *djangoIndex) metaBases(meta *pyClass) (refs []metaRef, known bool) {
	known = true
	for _, parts := range meta.written {
		n := len(parts) - 1
		if n > 0 && parts[n] == "Meta" { // class Meta(Parent.Meta)
			owners, ext := ix.resolveClass(meta.fc, parts[:n], nil, 0)
			for _, o := range owners {
				if r := ix.metaIn(o.mro); r != nil {
					refs = append(refs, *r)
				}
			}
			known = known && (len(owners) > 0 || slices.ContainsFunc(ext, optionless))
			continue
		}
		cs, ext := ix.resolveClass(meta.fc, parts, meta, 0)
		for _, c := range cs {
			refs = append(refs, metaRef{meta: c})
		}
		known = known && (len(cs) > 0 || n == 0 && parts[0] == "object" || slices.ContainsFunc(ext, optionless))
	}
	return refs, known
}

// optionless reports a class of Django or its type stubs: no Meta there sets
// a table name or an app label.
func optionless(q string) bool {
	return hasDottedPrefix(q, "django") || hasDottedPrefix(q, "django_stubs_ext")
}

// option finds the Meta class that binds an option, meta itself first, then
// the classes it extends. at is nil when none does; known is then false if a
// class nobody can see may.
func (ix *djangoIndex) option(meta *pyClass, name string, depth int) (at *pyClass, known bool) {
	if meta == nil {
		return nil, true
	}
	if len(meta.fields[name]) > 0 {
		return meta, true
	}
	if depth >= maxMetaDepth {
		return nil, false
	}
	refs, known := ix.metaBases(meta)
	for _, r := range refs {
		if name == "abstract" && r.ofModel {
			continue
		}
		at, k := ix.option(r.meta, name, depth+1)
		if at != nil {
			return at, true
		}
		known = known && k
	}
	return nil, known
}

// textOption is a string option of meta: "" when it is not set, ok false
// when the source does not show it.
func (ix *djangoIndex) textOption(meta *pyClass, name string) (string, bool) {
	at, known := ix.option(meta, name, 0)
	if at == nil {
		return "", known
	}
	return ix.field(at, name)
}

// flagOption is a boolean option of meta, false when it is not set; ok is
// false when it is computed.
func (ix *djangoIndex) flagOption(meta *pyClass, name string) (value, ok bool) {
	at, _ := ix.option(meta, name, 0)
	if at == nil {
		return false, true
	}
	return at.flag(name)
}

// isAbstract reports whether c's own Meta makes it abstract. A computed
// value counts as concrete.
func (ix *djangoIndex) isAbstract(c *pyClass) bool {
	if c.abstract == nil {
		c.abstract = new(bool) // stops a Meta that extends itself
		*c.abstract, _ = ix.flagOption(ix.ownMeta(c), "abstract")
	}
	return *c.abstract
}

// --- app labels ---

// addAppConfig records c when it is an AppConfig subclass with a name.
func (ix *djangoIndex) addAppConfig(c *pyClass) {
	if !c.reaches(func(q string) bool { return djangoAppConfigs[q] }) {
		return
	}
	attr := func(name string) (value string, set, ok bool) {
		for _, a := range c.mro {
			if len(a.fields[name]) > 0 {
				value, ok = ix.field(a, name)
				return value, true, ok
			}
		}
		return "", false, true
	}
	name, set, ok := attr("name")
	if !set {
		return // a shared base class, not an app
	}
	// The name is the app's package as imported at run time. The module path
	// may start higher (backend.shop for shop), and a computed name is the
	// package that holds the configuration.
	pkg := packageOf(c.fc.f)
	if !ok || name == "" {
		name = pkg
	}
	cfg := appConfig{label: lastSegment(name), ok: true}
	if label, set, ok := attr("label"); set {
		cfg = appConfig{label: label, ok: ok && label != ""}
	}
	if strings.HasSuffix(pkg, "."+name) {
		name = pkg
	}
	k := qname{c.fc.f.Project, name}
	if prev, dup := ix.configs[k]; dup && prev != cfg {
		cfg = appConfig{}
	}
	ix.configs[k] = cfg
}

// appLabel is the label of the app that holds file f, "" when the source
// does not show it: the configuration with the longest matching name, else
// the package holding the `models` module or package f lies in, else the
// nearest package above f that has one.
func (ix *djangoIndex) appLabel(f *syntax.FileResult) string {
	for p := f.Package; p != ""; p = parentOf(p) {
		if cfg, ok := ix.configs[qname{f.Project, p}]; ok {
			return cfg.label // "" when not ok
		}
	}
	segs := strings.Split(f.Package, ".")
	for i := len(segs) - 1; i > 0; i-- {
		if segs[i] == "models" {
			return segs[i-1]
		}
	}
	for p := packageOf(f); p != ""; p = parentOf(p) {
		if ix.rec.rx.modules[[2]string{f.Project, p + ".models"}] {
			return lastSegment(p)
		}
	}
	return ""
}

// --- models ---

// modelOf is the model class c is, or nil.
func (ix *djangoIndex) modelOf(c *pyClass) *djangoModel {
	if c.model != nil || !c.isModel() {
		return c.model
	}
	m := &djangoModel{cls: c, qual: c.qual, abstract: ix.isAbstract(c)}
	c.model = m // before the table: a proxy asks for its parent
	meta := ix.effectiveMeta(c)
	label, ok := ix.textOption(meta, "app_label")
	if ok && label == "" {
		label = ix.appLabel(c.fc.f)
	}
	m.label = label
	if !m.abstract {
		m.table, m.nameSource = ix.tableOf(m, meta)
	}
	return m
}

func (ix *djangoIndex) tableOf(m *djangoModel, meta *pyClass) (table, source string) {
	_, abstractOK := ix.flagOption(ix.ownMeta(m.cls), "abstract")
	proxy, proxyOK := ix.flagOption(meta, "proxy")
	// `Meta = Other` is not followed: its options are unknown, here and in
	// the classes that may inherit it.
	assigned := slices.ContainsFunc(m.cls.mro, func(c *pyClass) bool { return len(c.fields["Meta"]) > 0 })
	if !abstractOK || !proxyOK || assigned {
		return "", NameUnreadable
	}
	if proxy {
		if p := ix.concreteParent(m.cls); p != nil && p.table != "" {
			return p.table, p.nameSource
		}
		return "", NameUnreadable
	}
	name, ok := ix.textOption(meta, "db_table")
	// Quotes let a name carry its schema: '"sales"."orders"'.
	name = strings.ReplaceAll(name, `"`, "")
	switch {
	case !ok:
		return "", NameUnreadable
	case name != "":
		return name, NameExplicit
	case m.label == "":
		return "", NameUnreadable
	}
	return m.label + "_" + strings.ToLower(lastSegment(m.qual)), NameDefault
}

// concreteParent is the nearest concrete model c derives from, or nil.
func (ix *djangoIndex) concreteParent(c *pyClass) *djangoModel {
	for i, a := range c.mro {
		if i > 0 {
			if m := ix.modelOf(a); m != nil && !m.abstract {
				return m
			}
		}
		for _, q := range a.external {
			if m := ix.builtins[q]; m != nil {
				return m
			}
		}
	}
	return nil
}

// --- queries ---

// file returns the file at a repo-relative path, nil when it is not one of
// ix.files.
func (ix *djangoIndex) file(path string) *fileCtx { return ix.byPath[path] }

// classAt is the class symbol sym of fc declares, or nil.
func (ix *djangoIndex) classAt(fc *fileCtx, sym int) *pyClass { return ix.bySym[fc][sym] }

// classesAt returns the member's classes a dotted name denotes in fc (a
// manager or query-set class, say); when there is none, external holds the
// qualified names it may denote outside the member. It knows no function
// scope: a caller rules out locals that shadow the name.
func (ix *djangoIndex) classesAt(fc *fileCtx, parts []string) (classes []*pyClass, external []string) {
	return ix.resolveClass(fc, parts, nil, 0)
}

// modelsAt returns the models a dotted name denotes in fc, abstract ones
// (they map no table) and Django's own included. It has classesAt's limit.
func (ix *djangoIndex) modelsAt(fc *fileCtx, parts []string) []*djangoModel {
	classes, external := ix.classesAt(fc, parts)
	var out []*djangoModel
	for _, c := range classes {
		if c.model != nil {
			out = append(out, c.model)
		}
	}
	for _, q := range external {
		if m := ix.builtins[q]; m != nil && !slices.Contains(out, m) {
			out = append(out, m)
		}
	}
	return out
}

// enclosingModel is the model in whose body or method symbol sym of fc lies
// (what self and cls stand for there), or nil. A nested class is not its
// outer class.
func (ix *djangoIndex) enclosingModel(fc *fileCtx, sym int) *djangoModel {
	if sym < 0 || sym >= len(fc.f.Symbols) {
		return nil
	}
	if c := ix.classAt(fc, sym); c != nil {
		return c.model
	}
	s := fc.f.Symbols[sym]
	for _, c := range ix.classes[qname{fc.f.Project, fc.enclosingClass(sym)}] {
		if cs := c.fc.f.Symbols[c.sym]; c.fc == fc && s.LineStart >= cs.LineStart && s.LineEnd <= cs.LineEnd {
			return c.model
		}
	}
	return nil
}

// labelled returns the concrete models an "app_label.Model" reference names:
// those of project, else those of the whole member, else Django's own.
func (ix *djangoIndex) labelled(project, ref string) []*djangoModel {
	var own, all []*djangoModel
	for _, m := range ix.models {
		if m.abstract || m.label == "" || !strings.EqualFold(m.label+"."+lastSegment(m.qual), ref) {
			continue
		}
		all = append(all, m)
		if m.cls.fc.f.Project == project {
			own = append(own, m)
		}
	}
	switch {
	case len(own) > 0:
		return own
	case len(all) > 0:
		return all
	}
	for _, m := range ix.builtins {
		if strings.EqualFold(m.label+"."+lastSegment(m.qual), ref) {
			return []*djangoModel{m}
		}
	}
	return nil
}

// userModels returns what get_user_model() and settings.AUTH_USER_MODEL name
// for code of project: the models of the literal AUTH_USER_MODEL settings of
// that project, else of the whole member, else Django's User. Two different
// literals give both models; a literal that names no known model gives none.
func (ix *djangoIndex) userModels(project string) []*djangoModel {
	if len(ix.userProj) == 0 {
		return []*djangoModel{ix.builtins[djangoUser]}
	}
	from := ix.userProj
	if len(ix.users[project]) > 0 {
		from = []string{project}
	}
	var out []*djangoModel
	for _, p := range from {
		for _, ref := range ix.users[p] {
			for _, m := range ix.labelled(p, ref) {
				if !slices.Contains(out, m) {
					out = append(out, m)
				}
			}
		}
	}
	return out
}
