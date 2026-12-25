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
//   - classesAt: what a dotted name denotes in a file. The file's
//     own project is asked first, then the whole member (FR-012); more than
//     one answer means the code allows each, and it says when the name may
//     also be something the member does not show.
//   - derives: the classes that derive from a class.
//   - userModels: the configured user model.
//
// It reads files only while it is built; queries fill memo tables, so it is
// not safe for concurrent use.
type djangoIndex struct {
	files    []*fileCtx
	models   []*djangoModel // the member's own, abstract ones included, in file order
	rx       *pyReexports   // the shared re-export resolver
	classes  map[qname][]*pyClass
	bySym    map[*fileCtx]map[int]*pyClass
	values   map[qname][]boundValue
	funcs    map[qname][]symRef        // module-level functions
	made     map[*syntax.Expr]*pyClass // by the call of from_queryset in a class-body value
	limits   limits
	projects map[string][]string // top-level package -> projects holding it
	plain    map[qname]bool      // modules that are no package
	all      []*pyClass          // every class, in file order
	outside  map[string]*pyClass // stand-ins for bases outside the member (outsideClass)
	isModel  map[*pyClass]bool   // the classes that reach one of Django's models
	work     int                 // units charged to all questions (maxWork), for tests
	visits   int                 // steps taken to follow names (maxVisits)
	reads    int                 // string expressions evaluated (text), for tests
	consts   map[constKey]textValue
	configs  map[qname]appConfig // by app package
	builtins map[string]*djangoModel
	users    map[string][]string // project -> AUTH_USER_MODEL literals
	userProj []string            // the keys of users, in file order
}

func newDjangoIndex(files []syntax.FileResult) *djangoIndex {
	return newLimitedIndex(files, defaultLimits)
}

func newLimitedIndex(files []syntax.FileResult, l limits) *djangoIndex {
	ix := &djangoIndex{
		limits: l, funcs: map[qname][]symRef{}, made: map[*syntax.Expr]*pyClass{},
		rx: newPyReexports(files), outside: map[string]*pyClass{},
		classes: map[qname][]*pyClass{}, bySym: map[*fileCtx]map[int]*pyClass{}, values: map[qname][]boundValue{},
		projects: map[string][]string{}, plain: map[qname]bool{},
		configs: map[qname]appConfig{}, builtins: map[string]*djangoModel{},
		users: map[string][]string{}, consts: map[constKey]textValue{},
	}
	for q, b := range djangoBuiltins {
		ix.builtins[q] = &djangoModel{qual: q, label: b.label, table: b.table, nameSource: NameBuiltin}
	}
	for i := range files {
		if f := &files[i]; f.Language == "python" && !noModelFile(f) {
			ix.addFile(f)
		}
	}
	ix.rx.exports = map[[2]string]map[string]bool{}
	modules := map[[2]string]int{}
	for _, fc := range ix.files {
		k := [2]string{fc.f.Project, fc.f.Package}
		all, ok := literalAll(fc)
		if n := modules[k]; ok && n == 0 {
			ix.rx.exports[k] = all
		} else if n > 0 { // shop.py beside shop/__init__.py: either may be it
			delete(ix.rx.exports, k)
		}
		modules[k]++
	}
	for _, c := range ix.all {
		ix.resolveBases(c)
	}
	ix.classify()
	ix.isModel = ix.derives(isDjangoModelName)
	for c := range ix.isModel {
		if djangoRoots[c.qual] { // a member's own copy of Django
			delete(ix.isModel, c)
		}
	}
	configs := ix.derives(func(q string) bool { return djangoAppConfigs[q] })
	for _, c := range ix.all {
		if configs[c] {
			ix.addAppConfig(c)
		}
	}
	for _, c := range ix.all {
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
// values.
func (ix *djangoIndex) addFile(f *syntax.FileResult) {
	fc := newFileCtx(f)
	ix.files = append(ix.files, fc)
	if top, _, _ := strings.Cut(f.Package, "."); !slices.Contains(ix.projects[top], f.Project) {
		ix.projects[top] = append(ix.projects[top], f.Project)
	}
	if !isInit(f) {
		ix.plain[qname{f.Project, f.Package}] = true
	}

	first := len(ix.all)
	parents := symbolParents(f)
	syms := map[int]*pyClass{}
	ix.bySym[fc] = syms
	for i, s := range f.Symbols {
		if !typeKinds[s.Kind] {
			switch p := parents[i]; {
			case s.Kind != "func" && s.Kind != "method":
			case p < 0:
				k := qname{f.Project, joinDot(f.Package, s.Name)}
				ix.funcs[k] = append(ix.funcs[k], symRef{fc: fc, sym: i})
			case syms[p] != nil:
				syms[p].methods[s.Name] = append(syms[p].methods[s.Name], i)
			}
			continue
		}
		c := &pyClass{fc: fc, sym: i, qual: fc.enclosingClass(i), fields: map[string][]syntax.Field{}, methods: map[string][]int{}}
		if p := parents[i]; p >= 0 {
			outer := syms[p] // nil for a function
			c.local = outer == nil || outer.local
		}
		syms[i] = c
		k := qname{f.Project, c.qual}
		ix.classes[k] = append(ix.classes[k], c)
		ix.all = append(ix.all, c)
	}
	for _, m := range ix.all[first:] {
		outer, ok := strings.CutSuffix(m.qual, ".Meta")
		if !ok {
			continue
		}
		ms := f.Symbols[m.sym]
		for _, c := range ix.classes[qname{f.Project, outer}] {
			// The line range tells apart two classes of one name in a file.
			if cs := f.Symbols[c.sym]; c.fc == fc && ms.LineStart >= cs.LineStart && ms.LineEnd <= cs.LineEnd {
				m.owner, c.metas = c, append(c.metas, m)
			}
		}
	}
	for _, r := range f.Refs {
		if c := syms[r.FromSymbol]; c != nil && r.Kind == syntax.RefBase {
			c.written = append(c.written, strings.Split(joinDot(r.Qualifier, r.Name), "."))
		}
	}
	for _, c := range ix.all[first:len(ix.all):len(ix.all)] {
		ix.addMadeBases(c)
	}
	ix.addMadeNames(fc)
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
}

// isDjangoModelName reports one of Django's model classes, abstract or not.
func isDjangoModelName(q string) bool {
	_, builtin := djangoBuiltins[q]
	return builtin || djangoRoots[q]
}

// --- Meta ---

// ownMeta is the Meta class written in c's body, or nil. Several (if/else)
// are alternatives.
func (w *world) ownMeta(c *pyClass) *pyClass {
	if len(c.metas) == 0 {
		return nil
	}
	return c.metas[w.pick(c, len(c.metas))]
}

// metaAlong is the attribute Meta as Python finds it along classes: Django
// removes it from a concrete model and keeps it on an abstract one. known is
// false when a class nobody can read, or a model that may or may not be
// abstract, comes first: either may carry any options (FR-003).
func (w *world) metaAlong(classes []*pyClass) (meta *pyClass, known bool) {
	if classes == nil {
		return nil, false
	}
	for _, c := range classes {
		if !w.charge(1) {
			return nil, false
		}
		switch {
		case c.isOutside():
			if c.opaque {
				return nil, false
			}
			continue
		case len(c.fields["Meta"]) > 0:
			return nil, false // `Meta = Other` is not followed
		case len(c.metas) == 0:
			continue
		case w.ix.isModel[c]:
			abstract, ok := w.abstract(c)
			if !ok {
				return nil, false
			}
			if !abstract {
				continue
			}
		}
		return w.ownMeta(c), true
	}
	return nil, true
}

// effectiveMeta is the Meta that gives c its options: its own, else the one
// it inherits; nil when there is none.
func (w *world) effectiveMeta(c *pyClass) (meta *pyClass, known bool) {
	line := w.linear(c)
	if line == nil || len(c.fields["Meta"]) > 0 {
		return nil, false
	}
	if len(c.metas) > 0 {
		return w.ownMeta(c), true
	}
	return w.metaAlong(line[1:])
}

// textOption is a string option of meta: "" when it is not set, ok false
// when the source does not show it.
func (w *world) textOption(meta *pyClass, name string) (value string, ok bool) {
	if meta == nil {
		return "", true
	}
	line := w.linear(meta)
	if !w.charge(len(line)) {
		return "", false
	}
	for _, m := range line {
		if m.opaque {
			return "", false
		}
		if len(m.fields[name]) > 0 {
			return w.ix.field(m, name)
		}
	}
	return "", line != nil
}

// flagOption is a boolean option of meta, false when it is not set; ok is
// false when it is computed. A Meta outside the member is taken to set none:
// the name it may set is what matters, and textOption reports that.
func (w *world) flagOption(meta *pyClass, name string) (value, ok bool) {
	if meta == nil {
		return false, true
	}
	line := w.linear(meta)
	if !w.charge(len(line)) {
		return false, false
	}
	for i, m := range line {
		// Django sets abstract = False on an abstract model's own Meta
		// before a subclass can see it.
		if name == "abstract" && i > 0 && m.owner != nil && w.ix.isModel[m.owner] {
			return false, true
		}
		if len(m.fields[name]) > 0 {
			return m.flag(name)
		}
	}
	return false, line != nil
}

// abstract reports whether c's own Meta makes it abstract; ok is false when
// that is computed or not shown.
func (w *world) abstract(c *pyClass) (value, ok bool) {
	if c.abstract != nil {
		return c.abstract.value, c.abstract.ok
	}
	if len(c.fields["Meta"]) > 0 {
		return false, false
	}
	varies := len(c.metas) > 1 || len(c.metas) == 1 && c.metas[0].lineVaries
	if !varies {
		w.shared++
	}
	value, ok = w.flagOption(w.ownMeta(c), "abstract")
	if !varies {
		w.shared--
		c.abstract = &abstractFlag{value, ok}
	}
	return value, ok
}

// --- app labels ---

// attr is a string attribute of class c, inherited ones included; ok is false
// when the source does not show it.
func (w *world) attr(c *pyClass, name string) (value string, set, ok bool) {
	line := w.linear(c)
	if !w.charge(len(line)) {
		return "", true, false
	}
	for _, a := range line {
		if a.opaque {
			return "", true, false
		}
		if len(a.fields[name]) > 0 {
			value, ok = w.ix.field(a, name)
			return value, true, ok
		}
	}
	return "", line == nil, line != nil
}

// addAppConfig records the AppConfig subclass c when it has a name. When the
// readings of the source differ, every name one of them gives is an app whose
// label is not shown, whatever order the readings come in.
func (ix *djangoIndex) addAppConfig(c *pyClass) {
	type attrs struct {
		name, label          string
		nameSet, nameOK      bool
		labelSet, labelShown bool
	}
	var seen []attrs
	_, all := agreed(ix, func(w *world) (same struct{}) {
		var a attrs
		a.name, a.nameSet, a.nameOK = w.attr(c, "name")
		a.label, a.labelSet, a.labelShown = w.attr(c, "label")
		seen = addNew(seen, a)
		return same
	})
	sure := all && len(seen) == 1
	pkg := packageOf(c.fc.f)
	if !all { // an unread one may take the package's name
		ix.addConfig(c, pkg, appConfig{})
	}
	for _, a := range seen {
		if !a.nameSet {
			continue // a shared base class, not an app
		}
		// A computed name is taken to be the package that holds the
		// configuration.
		name := a.name
		if !a.nameOK || name == "" {
			name = pkg
		}
		cfg := appConfig{label: lastSegment(name), ok: true}
		if a.labelSet {
			cfg = appConfig{label: a.label, ok: a.labelShown && a.label != ""}
		}
		if !sure || !cfg.ok {
			cfg = appConfig{}
		}
		ix.addConfig(c, name, cfg)
	}
}

// addConfig records what c says of the app called name.
func (ix *djangoIndex) addConfig(c *pyClass, name string, cfg appConfig) {
	// The name is the app's package as imported at run time; the module path
	// may start higher (backend.shop for shop), and the configuration may lie
	// in a package below the app's.
	for p := packageOf(c.fc.f); p != ""; p = parentOf(p) {
		if p == name || strings.HasSuffix(p, "."+name) {
			name = p
			break
		}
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
		// shop/models/models.py lies in the app shop.
		if segs[i] == "models" && segs[i-1] != "models" {
			return importedLabel(segs[i-1])
		}
	}
	for p := packageOf(f); p != ""; p = parentOf(p) {
		if lastSegment(p) != "models" && ix.rx.modules[[2]string{f.Project, p + ".models"}] {
			return importedLabel(lastSegment(p))
		}
	}
	return ""
}

// importedLabel is segment as an app label, "" for one that names no package:
// the start of a module no import reaches, or a folder a module file hides.
func importedLabel(segment string) string {
	if strings.HasPrefix(segment, syntax.Unreached) {
		return ""
	}
	return segment
}

// --- models ---

// tableName is the outcome of reading a model's table: both "" when the
// model is abstract.
type tableName struct{ table, source string }

// maxTableName is the longest db_table, in bytes, that is stored: a longer
// one is no database's table name, and can exceed what an index entry holds.
const maxTableName = 255

var unreadableName = tableName{source: NameUnreadable}

// modelOf is the model class c is, or nil. What the readings of the source
// (agreed) do not agree on is not shown.
func (ix *djangoIndex) modelOf(c *pyClass) *djangoModel {
	if c.model != nil || !ix.isModel[c] {
		return c.model
	}
	m := &djangoModel{cls: c, qual: c.qual, nameSource: NameUnreadable}
	c.model = m // before the table: a proxy asks for its parent
	if label, ok := agreed(ix, func(w *world) string { return w.label(c) }); ok {
		m.label = label
	}
	if name, ok := agreed(ix, func(w *world) tableName { return w.tableOf(c) }); ok {
		m.table, m.nameSource, m.abstract = name.table, name.source, name == tableName{}
	}
	return m
}

// label is the app label of model c, "" when the source does not show it.
func (w *world) label(c *pyClass) string {
	meta, known := w.effectiveMeta(c)
	if !known {
		return ""
	}
	label, ok := w.textOption(meta, "app_label")
	if ok && label == "" {
		return w.ix.appLabel(c.fc.f)
	}
	return label
}

func (w *world) tableOf(c *pyClass) tableName {
	abstract, ok := w.abstract(c)
	if !ok || w.linear(c) == nil {
		return unreadableName
	}
	if abstract {
		return tableName{}
	}
	meta, known := w.effectiveMeta(c)
	if !known {
		return unreadableName
	}
	proxy, ok := w.flagOption(meta, "proxy")
	if !ok {
		return unreadableName
	}
	if proxy {
		if p := w.concreteParent(c); p != nil && p.table != "" {
			return tableName{p.table, p.nameSource}
		}
		return unreadableName
	}
	name, ok := w.textOption(meta, "db_table")
	// Quotes let a name carry its schema: '"sales"."orders"'.
	name = strings.ReplaceAll(name, `"`, "")
	if !ok || len(name) > maxTableName {
		return unreadableName
	}
	if name != "" {
		return tableName{name, NameExplicit}
	}
	label := w.label(c)
	if label == "" {
		return unreadableName
	}
	return tableName{label + "_" + strings.ToLower(lastSegment(c.qual)), NameDefault}
}

// concreteParent is the nearest concrete model c derives from, or nil.
func (w *world) concreteParent(c *pyClass) *djangoModel {
	line := w.linear(c) // not nil: tableOf has asked
	if !w.charge(len(line)) {
		return nil
	}
	for _, a := range line[1:] {
		if a.isOutside() {
			for _, q := range a.names {
				if m := w.ix.builtins[q]; m != nil && !a.opaque {
					return m
				}
			}
			continue
		}
		if !w.ix.isModel[a] {
			continue
		}
		if abstract, ok := w.abstract(a); !abstract || !ok {
			return w.ix.modelOf(a)
		}
	}
	return nil
}

// --- queries ---

// classAt is the class symbol sym of fc declares, or nil.
func (ix *djangoIndex) classAt(fc *fileCtx, sym int) *pyClass { return ix.bySym[fc][sym] }

// classesAt returns what a dotted name denotes in fc: the member's classes (a
// manager or query-set class, say), and the names it may denote outside the
// member. Both may be set: an import the member does not hold, with a
// fallback it does. The classes are then only some of the answers.
//
// It knows no function scope: a caller rules out locals that shadow the
// name. An import inside a function counts only when nothing at module level
// binds the name.
func (ix *djangoIndex) classesAt(fc *fileCtx, parts []string) denoted {
	return ix.resolveClass(fc, parts, nil)
}

// unbound reports whether nothing in fc's module binds name: it is a builtin.
func (ix *djangoIndex) unbound(fc *fileCtx, name string) bool {
	for range fc.importsOf(name) {
		return false
	}
	return !ix.rx.defined[[3]string{fc.f.Project, fc.f.Package, name}]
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

// holds reports a module of one of the member's own top-level packages.
func (ix *djangoIndex) holds(module string) bool {
	top, _, _ := strings.Cut(module, ".")
	return len(ix.projects[top]) > 0
}
