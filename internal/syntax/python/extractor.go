package python

import (
	"errors"
	"fmt"
	"path"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	sitter "github.com/tree-sitter/go-tree-sitter"
	tspython "github.com/tree-sitter/tree-sitter-python/bindings/go"

	"github.com/hman-pro/projectlens/internal/parser"
	"github.com/hman-pro/projectlens/internal/syntax"
)

// Language is the language name this extractor reports.
const Language = "python"

// Symbol kinds (data-model.md § Symbol).
const (
	KindClass     = "class"
	KindFunc      = "func"
	KindMethod    = "method"
	KindModuleVar = "module_var"
)

// maxValueLen bounds the right-hand side shown in a module variable's
// Signature; Body always keeps the full statement.
const maxValueLen = 120

// Extractor parses Python files with tree-sitter. It owns one parser and is
// not safe for concurrent use (research R12); create one per goroutine and
// Close it.
type Extractor struct {
	parser *sitter.Parser
}

var _ syntax.Extractor = (*Extractor)(nil)

// New returns an Extractor with its own tree-sitter parser.
func New() (*Extractor, error) {
	p := sitter.NewParser()
	if err := p.SetLanguage(sitter.NewLanguage(tspython.Language())); err != nil {
		p.Close()
		return nil, fmt.Errorf("python extractor: set language: %w", err)
	}
	return &Extractor{parser: p}, nil
}

// Language returns "python".
func (e *Extractor) Language() string { return Language }

// Close frees the parser. It is safe to call more than once; Extract fails
// after Close.
func (e *Extractor) Close() {
	if e.parser != nil {
		e.parser.Close()
		e.parser = nil
	}
}

// Extract parses one Python file and returns its symbols and references.
// Syntax errors do not fail the call: ERROR and MISSING subtrees are skipped
// and counted in FileResult.ErrorNodes, and their siblings are still read.
func (e *Extractor) Extract(fc syntax.FileContext, src []byte) (syntax.FileResult, error) {
	res := syntax.FileResult{Path: fc.RelPath, Language: Language, Package: fc.Module, Project: fc.Project.Key}
	if e.parser == nil {
		return res, errors.New("python extractor: Extract called after Close")
	}
	tree := e.parser.Parse(src, nil)
	if tree == nil {
		return res, fmt.Errorf("python extractor: parse %s: no tree", fc.RelPath)
	}
	defer tree.Close()

	root := tree.RootNode()
	cursor := root.Walk()
	defer cursor.Close()

	scipPkg := fc.Module
	if scipPkg == "" {
		scipPkg = "_" // a project-root __init__.py has no module path
	}
	w := &walker{
		src:        src,
		fc:         fc,
		cursor:     cursor,
		res:        &res,
		scipPrefix: "python " + syntax.ScipManager(fc.Project) + " " + scipPkg + " . ",
		scipSeen:   make(map[string]int),
		moduleVars: make(map[string]bool),
		typeVars:   make(map[string]bool),
		symOf:      make(map[uintptr]int),
		useSeen:    make(map[useKey]bool),
		g:          grammarIDs(),
	}
	w.collectTypeVars(root)
	w.walk(root)
	w.useWalk(root, -1)
	w.applyExported()
	return res, nil
}

// scope is one entry of the class/function nesting stack.
type scope struct {
	isClass bool
	name    string
	desc    string          // SCIP descriptor chain up to and including this scope, without collision suffixes
	sym     int             // index into FileResult.Symbols
	tparams map[string]bool // PEP 695 type parameters this scope declares
	// abstractBase: a class whose bases name Protocol or ABC, or pass
	// metaclass=ABCMeta; its bodiless methods are abstract (spec 005 R6).
	abstractBase bool
}

// symMeta carries per-symbol facts the export pass needs.
type symMeta struct {
	parent int  // enclosing symbol index, -1 at module level
	inFunc bool // some enclosing scope is a function
	isAll  bool // the __all__ module variable itself
}

// allState records how the module binds __all__.
type allState struct {
	assigned bool            // one plain assignment seen
	literal  bool            // that assignment was a list/tuple of plain strings
	dynamic  bool            // any other binding or mutation of __all__
	names    map[string]bool // the literal's names
}

type walker struct {
	src        []byte
	fc         syntax.FileContext
	cursor     *sitter.TreeCursor
	res        *syntax.FileResult
	scipPrefix string
	scipSeen   map[string]int
	moduleVars map[string]bool
	typeVars   map[string]bool // module-level TypeVar/ParamSpec/TypeVarTuple names
	defParams  map[string]bool // PEP 695 type parameters of the def whose parameters are being read
	symOf      map[uintptr]int // each def or class node's symbol index (Uses)
	useSeen    map[useKey]bool
	// inner holds the call nodes that a longer chain calls through
	// (Call.Inner), marked from the outer call before the walk reaches them.
	inner map[uintptr]bool
	// inAnnotated: the Uses walk is inside an annotation naming Annotated.
	inAnnotated bool
	scopes      []scope
	meta        []symMeta
	all         allState
	g           grammar
}

// --- traversal ---

func (w *walker) walk(n *sitter.Node) {
	if n.IsError() || n.IsMissing() {
		w.res.ErrorNodes++
		return
	}
	switch n.Kind() {
	case "decorated_definition":
		w.decorated(n)
		return
	case "function_definition":
		w.function(n, n, nil)
		return
	case "class_definition":
		w.class(n, n, nil)
		return
	case "import_statement":
		w.importStatement(n)
	case "import_from_statement":
		w.importFrom(n)
	case "call":
		w.call(n)
		return
	case "assignment":
		if len(w.scopes) == 0 {
			w.moduleAssignment(n)
		}
		// Binding facts are collected in every run: the resolver types a
		// receiver bound to several types from them (T027).
		w.assignmentFact(n)
		w.fieldFact(n)
		if left := n.ChildByFieldId(w.g.left); w.ident(left) == "" {
			first := len(w.res.Locals)
			w.locals(left, w.fromSymbol()) // a, b = ...; [a, *b] = ...
			w.firstFrom(n, left, first)
		} else {
			w.declaration(n, left) // x: T; x: T = v
		}
	case "for_statement", "for_in_clause":
		w.iterLocals(n)
	case "as_pattern": // with ... as x, except E as x
		w.locals(n.ChildByFieldName("alias"), w.fromSymbol())
	case "named_expression":
		w.locals(n.ChildByFieldName("name"), w.fromSymbol())
	case "case_clause":
		// match captures bind like a loop target (spec 011).
		for i := uint(0); i < n.NamedChildCount(); i++ {
			if c := n.NamedChild(i); c.Kind() == "case_pattern" {
				w.captures(c, w.fromSymbol())
			}
		}
	case "lambda":
		w.locals(n.ChildByFieldName("parameters"), w.fromSymbol())
	case "augmented_assignment":
		if len(w.scopes) == 0 && w.isAllIdent(n.ChildByFieldName("left")) {
			w.all.dynamic = true
		}
		w.augmentedFact(n)
	case "return_statement":
		w.returnFact(n)
	case "yield": // yield v, yield from g: a generator function
		if sym := w.fromSymbol(); n.IsNamed() && sym >= 0 && !w.top().isClass {
			w.res.Returns = append(w.res.Returns, syntax.Return{FromSymbol: sym, Line: int(n.StartPosition().Row) + 1, Yield: true})
		}
	case "global_statement", "nonlocal_statement":
		// x is written from another scope (a class body's included): a Ref
		// Local (spec 011).
		if sym := w.fromSymbol(); sym >= 0 {
			for i := uint(0); i < n.NamedChildCount(); i++ {
				if c := n.NamedChild(i); identText(c, w.src) != "" {
					w.res.Locals = append(w.res.Locals, syntax.Local{FromSymbol: sym, Name: identText(c, w.src),
						Line: int(c.StartPosition().Row) + 1, Param: -1, Ref: true})
				}
			}
		}
	}
	w.walkChildren(n, nil)
}

// walkChildren walks every child of n except skip.
func (w *walker) walkChildren(n, skip *sitter.Node) {
	children := n.Children(w.cursor)
	for i := range children {
		c := &children[i]
		if skip != nil && c.Id() == skip.Id() {
			continue
		}
		w.walk(c)
	}
}

func (w *walker) decorated(n *sitter.Node) {
	def := n.ChildByFieldName("definition")
	var decorators []string
	children := n.Children(w.cursor)
	for i := range children {
		c := &children[i]
		if def != nil && c.Id() == def.Id() {
			continue
		}
		if c.Kind() == "decorator" && !c.HasError() {
			if name := decoratorName(c, w.src); name != "" {
				decorators = append(decorators, "@"+name)
			}
		}
		w.walk(c) // calls in decorator arguments belong to the enclosing scope
	}
	switch {
	case def == nil:
	case def.IsError() || def.IsMissing():
		w.walk(def)
	case def.Kind() == "function_definition":
		w.function(def, n, decorators)
	case def.Kind() == "class_definition":
		w.class(def, n, decorators)
	default:
		w.walk(def)
	}
}

// function handles a def; span is the def or its decorated_definition.
func (w *walker) function(def, span *sitter.Node, decorators []string) {
	body := def.ChildByFieldName("body")
	w.walkChildren(def, body) // parameters (defaults), annotations, error counting

	name := identText(def.ChildByFieldName("name"), w.src)
	if name == "" {
		if body != nil {
			w.walk(body)
		}
		return
	}
	kind := KindFunc
	if top := w.top(); top != nil && top.isClass {
		kind = KindMethod
	}
	desc := w.parentDesc() + name + "()."
	idx := w.addSymbol(name, kind, desc, def, span, body, decorators)
	if kind == KindMethod {
		w.res.Symbols[idx].Abstract = hasAbstractDecorator(decorators) || (w.top().abstractBase && bodiless(body, w.src))
	}
	tparams := w.typeParamNames(def)
	w.defParams = tparams
	w.parameters(def.ChildByFieldName("parameters"), idx)
	w.defParams = nil
	if body != nil {
		w.push(scope{name: name, desc: desc, sym: idx, tparams: tparams})
		w.walk(body)
		w.pop()
	}
}

// class handles a class; span is the class or its decorated_definition.
func (w *walker) class(def, span *sitter.Node, decorators []string) {
	body := def.ChildByFieldName("body")
	name := identText(def.ChildByFieldName("name"), w.src)
	var idx = -1
	desc := w.parentDesc() + name + "#"
	if name != "" {
		idx = w.addSymbol(name, KindClass, desc, def, span, body, decorators)
		w.baseRefs(def.ChildByFieldName("superclasses"), idx)
	}
	w.walkChildren(def, body) // calls in the bases, error counting
	if body == nil {
		return
	}
	if idx < 0 {
		w.walk(body)
		return
	}
	w.push(scope{isClass: true, name: name, desc: desc, sym: idx, tparams: w.typeParamNames(def),
		abstractBase: abstractBases(def.ChildByFieldName("superclasses"), w.src)})
	w.walk(body)
	w.pop()
}

// moduleAssignment records plain identifier targets of a module-level
// assignment as module variables and tracks __all__.
func (w *walker) moduleAssignment(n *sitter.Node) {
	left := n.ChildByFieldName("left")
	if left == nil || left.Kind() != "identifier" {
		return
	}
	name := left.Utf8Text(w.src)
	if name == "__all__" {
		w.trackAll(n.ChildByFieldName("right"))
	}
	if w.moduleVars[name] {
		return // a reassignment, not a new declaration
	}
	w.moduleVars[name] = true

	sig := name
	if typ := n.ChildByFieldName("type"); typ != nil {
		sig += ": " + collapse(typ.Utf8Text(w.src))
	}
	if right := n.ChildByFieldName("right"); right != nil {
		sig += " = " + truncate(tidyHeader(collapse(right.Utf8Text(w.src))), maxValueLen)
	}
	sym := w.newSymbol(name, KindModuleVar, w.scip(name+"."), n)
	sym.Signature = sig
	w.res.Symbols = append(w.res.Symbols, sym)
	w.meta = append(w.meta, symMeta{parent: -1, isAll: name == "__all__"})
}

// --- symbols ---

func (w *walker) addSymbol(name, kind, desc string, def, span, body *sitter.Node, decorators []string) int {
	sym := w.newSymbol(name, kind, w.scip(desc), span)
	sig := w.header(def)
	if len(decorators) > 0 {
		sig = strings.Join(decorators, " ") + " " + sig
	}
	sym.Signature = sig
	sym.DocComment = w.docstring(body)

	m := symMeta{parent: -1}
	if top := w.top(); top != nil {
		m.parent = top.sym
	}
	for _, s := range w.scopes {
		if !s.isClass {
			m.inFunc = true
		}
	}
	w.res.Symbols = append(w.res.Symbols, sym)
	w.meta = append(w.meta, m)
	w.symOf[def.Id()] = len(w.res.Symbols) - 1
	return len(w.res.Symbols) - 1
}

func (w *walker) newSymbol(name, kind, scip string, span *sitter.Node) parser.Symbol {
	return parser.Symbol{
		Name:      name,
		Kind:      kind,
		Package:   w.fc.Module,
		Receiver:  w.receiver(),
		Body:      span.Utf8Text(w.src),
		LineStart: int(span.StartPosition().Row) + 1,
		LineEnd:   int(span.EndPosition().Row) + 1,
		FilePath:  w.fc.RelPath,
		Language:  Language,
		Scip:      scip,
		Roles:     1,
		Project:   w.fc.Project.Key,
	}
}

// scip returns the full identifier for desc, adding [n] to the second and
// later occurrences in this file (contracts/scip-ids.md § Collisions).
func (w *walker) scip(desc string) string {
	id := w.scipPrefix + desc
	w.scipSeen[id]++
	if n := w.scipSeen[id]; n > 1 {
		return fmt.Sprintf("%s[%d]", id, n)
	}
	return id
}

// header returns the def/class line as written up to its ':', with comments
// dropped and whitespace collapsed.
func (w *walker) header(def *sitter.Node) string {
	end := def.EndByte()
	children := def.Children(w.cursor)
	for i := range children {
		c := &children[i]
		if c.Kind() == ":" && !c.IsNamed() {
			end = c.StartByte()
		}
		if c.Kind() == "block" {
			break
		}
	}
	start := def.StartByte()
	text := string(w.src[start:end])
	if strings.Contains(text, "#") {
		text = w.stripComments(def, start, end)
	}
	return tidyHeader(collapse(text))
}

// stripComments returns src[start:end] without the comment nodes under n.
func (w *walker) stripComments(n *sitter.Node, start, end uint) string {
	var comments [][2]uint
	var collect func(*sitter.Node)
	collect = func(x *sitter.Node) {
		if x.EndByte() <= start || x.StartByte() >= end {
			return
		}
		if x.Kind() == "comment" {
			comments = append(comments, [2]uint{x.StartByte(), x.EndByte()})
			return
		}
		children := x.Children(w.cursor)
		for i := range children {
			collect(&children[i])
		}
	}
	collect(n)
	var b strings.Builder
	pos := start
	for _, c := range comments {
		if c[0] > pos {
			b.Write(w.src[pos:c[0]])
		}
		pos = max(pos, c[1])
	}
	if pos < end {
		b.Write(w.src[pos:end])
	}
	return b.String()
}

// docstring returns the cleaned docstring of a def/class body, or "".
func (w *walker) docstring(body *sitter.Node) string {
	if body == nil {
		return ""
	}
	children := body.NamedChildren(w.cursor)
	for i := range children {
		c := &children[i]
		if c.Kind() == "comment" {
			continue
		}
		if c.Kind() != "expression_statement" || c.NamedChildCount() != 1 {
			return ""
		}
		str := c.NamedChild(0)
		if str.Kind() != "string" {
			return ""
		}
		content, ok := w.stringContent(str)
		if !ok {
			return ""
		}
		return cleandoc(content)
	}
	return ""
}

// stringContent returns the text between a string's quotes. ok is false for
// f-strings with interpolations and for malformed strings.
func (w *walker) stringContent(str *sitter.Node) (string, bool) {
	var startEnd, endStart uint
	var haveStart, haveEnd bool
	children := str.Children(w.cursor)
	for i := range children {
		c := &children[i]
		switch c.Kind() {
		case "string_start":
			startEnd, haveStart = c.EndByte(), true
		case "string_end":
			endStart, haveEnd = c.StartByte(), true
		case "interpolation":
			return "", false
		}
	}
	if !haveStart || !haveEnd || endStart < startEnd {
		return "", false
	}
	return string(w.src[startEnd:endStart]), true
}

// --- references ---

func (w *walker) call(n *sitter.Node) {
	fn := n.ChildByFieldName("function")
	if fn == nil {
		w.walkChildren(n, nil)
		return
	}
	w.callRef(fn)
	w.markInner(fn)
	w.addCallFact(n, fn)
	w.walkChildren(n, fn) // arguments

	switch fn.Kind() {
	case "identifier":
	case "attribute":
		obj := fn.ChildByFieldName("object")
		if len(w.scopes) == 0 && w.isAllIdent(obj) {
			w.all.dynamic = true // __all__.extend(...), __all__.append(...)
		}
		if obj != nil && !isSuperCall(obj, w.src) {
			w.walkChildren(fn, nil)
		} else if obj != nil {
			w.addCallFact(obj, obj.ChildByFieldName("function"))
			w.walkChildren(obj, obj.ChildByFieldName("function")) // super(...) arguments
		}
	default:
		w.walk(fn)
	}
}

func (w *walker) callRef(fn *sitter.Node) {
	var nameNode *sitter.Node
	qualifier := ""
	switch fn.Kind() {
	case "identifier":
		nameNode = fn
	case "attribute":
		nameNode = fn.ChildByFieldName("attribute")
		obj := fn.ChildByFieldName("object")
		switch {
		case obj == nil:
		case isSuperCall(obj, w.src):
			qualifier = "super()"
		case obj.Kind() == "identifier" && obj.Utf8Text(w.src) == "cls":
			qualifier = "self" // a classmethod's receiver resolves like self
		default:
			qualifier, _ = dottedName(obj, w.src)
		}
	default:
		return
	}
	name := identText(nameNode, w.src)
	if name == "" {
		return
	}
	r, _ := utf8.DecodeRuneInString(name)
	w.res.Refs = append(w.res.Refs, syntax.Reference{
		Kind:          syntax.RefCall,
		FromSymbol:    w.fromSymbol(),
		Name:          name,
		Qualifier:     qualifier,
		IsConstructor: unicode.IsUpper(r),
		Line:          int(nameNode.StartPosition().Row) + 1,
	})
}

// baseRefs records one base reference per positional class argument that is
// a dotted name (or a subscripted one, such as Generic[T]).
func (w *walker) baseRefs(args *sitter.Node, classIdx int) {
	if args == nil {
		return
	}
	children := args.NamedChildren(w.cursor)
	for i := range children {
		c := &children[i]
		target := c
		if c.Kind() == "subscript" {
			target = c.ChildByFieldName("value")
		}
		if target == nil {
			continue
		}
		dotted, ok := dottedName(target, w.src)
		if !ok {
			continue // keyword_argument, *splat, calls, errors
		}
		qualifier, name := "", dotted
		if i := strings.LastIndexByte(dotted, '.'); i >= 0 {
			qualifier, name = dotted[:i], dotted[i+1:]
		}
		w.res.Refs = append(w.res.Refs, syntax.Reference{
			Kind:       syntax.RefBase,
			FromSymbol: classIdx,
			Name:       name,
			Qualifier:  qualifier,
			Line:       int(c.StartPosition().Row) + 1,
		})
	}
}

func (w *walker) importStatement(n *sitter.Node) {
	line := int(n.StartPosition().Row) + 1
	for _, c := range n.ChildrenByFieldName("name", w.cursor) {
		switch c.Kind() {
		case "dotted_name":
			mod, ok := dottedName(&c, w.src)
			if !ok {
				continue
			}
			top, rest, _ := strings.Cut(mod, ".")
			// The name bound is top's, the package at the head of the module.
			w.addModuleImport(top, mod, rest, line)
		case "aliased_import":
			mod, ok := dottedName(c.ChildByFieldName("name"), w.src)
			alias := identText(c.ChildByFieldName("alias"), w.src)
			if ok && alias != "" {
				w.addModuleImport(alias, mod, "", line)
			}
		}
	}
}

// addModuleImport records `import module [as name]`; inner is the part of
// module past the one the name is bound to.
func (w *walker) addModuleImport(name, module, inner string, line int) {
	at := w.absolute(module, "")
	w.addImport(name, at, "", line)
	if at != module {
		w.res.Refs[len(w.res.Refs)-1].Binds = strings.TrimSuffix(strings.TrimSuffix(at, inner), ".")
	}
}

// absolute is the module name an absolute import of the file stands for.
func (w *walker) absolute(module, member string) string {
	if w.fc.Import == nil {
		return module
	}
	return w.fc.Import(module, member)
}

func (w *walker) importFrom(n *sitter.Node) {
	modNode := n.ChildByFieldName("module_name")
	if modNode == nil {
		return
	}
	var module string
	from := func(string) string { return module } // a relative import is exact already
	switch modNode.Kind() {
	case "dotted_name":
		m, ok := dottedName(modNode, w.src)
		if !ok {
			return
		}
		module = m
		from = func(member string) string { return w.absolute(module, member) }
	case "relative_import":
		module = w.resolveRelative(modNode)
	default:
		return
	}
	line := int(n.StartPosition().Row) + 1
	children := n.Children(w.cursor)
	for i := range children {
		if children[i].Kind() == "wildcard_import" {
			w.addImport("*", from(""), "", line)
			return
		}
	}
	for _, c := range n.ChildrenByFieldName("name", w.cursor) {
		switch c.Kind() {
		case "dotted_name":
			member, ok := dottedName(&c, w.src)
			if ok {
				w.addImport(member, from(member), member, line)
			}
		case "aliased_import":
			member, ok := dottedName(c.ChildByFieldName("name"), w.src)
			alias := identText(c.ChildByFieldName("alias"), w.src)
			if ok && alias != "" {
				w.addImport(alias, from(member), member, line)
			}
		}
	}
}

func (w *walker) addImport(name, imported, member string, line int) {
	w.res.Refs = append(w.res.Refs, syntax.Reference{
		Kind:       syntax.RefImport,
		FromSymbol: -1,
		Name:       name,
		Imported:   imported,
		Member:     member,
		Nested:     len(w.scopes) > 0,
		Line:       line,
	})
}

// resolveRelative turns `.`, `..sub` etc. into an absolute dotted module path
// using the file's own module. The package of a module is the module minus its
// last segment, except in an __init__.py, which is its package. Levels above
// the project root are clamped at the root.
func (w *walker) resolveRelative(rel *sitter.Node) string {
	dots := 0
	sub := ""
	children := rel.Children(w.cursor)
	for i := range children {
		c := &children[i]
		switch c.Kind() {
		case "import_prefix":
			dots = strings.Count(c.Utf8Text(w.src), ".")
		case "dotted_name":
			sub, _ = dottedName(c, w.src)
		}
	}
	var parts []string
	if w.fc.Module != "" {
		parts = strings.Split(w.fc.Module, ".")
	}
	if path.Base(w.fc.RelPath) != "__init__.py" && len(parts) > 0 {
		parts = parts[:len(parts)-1]
	}
	up := min(max(dots-1, 0), len(parts))
	parts = parts[:len(parts)-up]
	if sub != "" {
		parts = append(parts, sub)
	}
	return strings.Join(parts, ".")
}

// --- data-access facts (data-model.md § In-memory facts) ---

// grammar holds the field and node-kind ids the fact code compares against.
// Ids avoid the C string ChildByFieldName allocates and the Go string Kind
// allocates on every call, which matter on a walk over every call site.
type grammar struct {
	// fields
	attribute, object, function, arguments, value, subscript, name, left, right uint16
	// node kinds
	kIdentifier, kAttribute, kCall, kSubscript, kString, kStringStart, kStringEnd, kInterpolation,
	kAwait, kParenthesized, kArgumentList, kKeywordArgument, kComment, kConditional, kNone, kBinaryOperator,
	kStringContent, kEscapeInterpolation, kListSplat, kDictionarySplat uint16
	// literals: the kinds of a literal value (syntax.ExprLiteral) other
	// than a string
	literals map[uint16]bool
}

// grammarIDs are constants of the Python grammar, looked up once.
var grammarIDs = sync.OnceValue(func() grammar {
	l := sitter.NewLanguage(tspython.Language())
	f := l.FieldIdForName
	k := func(kind string) uint16 { return l.IdForNodeKind(kind, true) }
	return grammar{
		attribute: f("attribute"), object: f("object"), function: f("function"), arguments: f("arguments"),
		value: f("value"), subscript: f("subscript"), name: f("name"), left: f("left"), right: f("right"),
		kIdentifier: k("identifier"), kAttribute: k("attribute"), kCall: k("call"), kSubscript: k("subscript"),
		kString: k("string"), kStringStart: k("string_start"), kStringEnd: k("string_end"),
		kInterpolation: k("interpolation"), kAwait: k("await"), kParenthesized: k("parenthesized_expression"),
		kArgumentList: k("argument_list"), kKeywordArgument: k("keyword_argument"), kComment: k("comment"),
		kConditional: k("conditional_expression"), kNone: k("none"), kBinaryOperator: k("binary_operator"),
		kStringContent: k("string_content"), kEscapeInterpolation: k("escape_interpolation"),
		kListSplat: k("list_splat"), kDictionarySplat: k("dictionary_splat"),
		literals: kindSet(k, "integer", "float", "true", "false", "concatenated_string",
			"dictionary", "list", "set", "tuple",
			"list_comprehension", "dictionary_comprehension", "set_comprehension", "generator_expression"),
	}
})

// kindSet maps node kinds to their ids.
func kindSet(k func(string) uint16, kinds ...string) map[uint16]bool {
	out := make(map[uint16]bool, len(kinds))
	for _, kind := range kinds {
		out[k(kind)] = true
	}
	return out
}

var literalExpr = syntax.Expr{Kind: syntax.ExprLiteral}

var otherExpr = syntax.Expr{Kind: syntax.ExprOther}

// addCallFact records call n, whose callee is fn, as a Call fact.
func (w *walker) addCallFact(n, fn *sitter.Node) {
	e, name := w.callExpr(n, fn, 1)
	if name == nil {
		name = n
	}
	var pos []syntax.Pos
	for _, a := range w.callArgNodes(n) {
		p := syntax.Pos{}
		if a != nil {
			p = syntax.Pos{Line: int(a.StartPosition().Row) + 1, Col: int(a.StartPosition().Column)}
		}
		pos = append(pos, p)
	}
	// An inner call gets no spine: the outermost call holds the whole chain,
	// and a copy per call is quadratic in the chain's length.
	if !w.inner[n.Id()] {
		e.Spine = w.spine(n)
	}
	w.res.Calls = append(w.res.Calls, syntax.Call{
		Inner:      w.inner[n.Id()],
		FromSymbol: w.fromSymbol(),
		Expr:       e,
		Line:       int(name.StartPosition().Row) + 1,
		ArgPos:     pos,
	})
}

// assignmentFact records `name = <expr>` as an Assign in functions and at
// module level, and `NAME = "literal"` in a class
// body as a Constant.
// Attribute, subscript and tuple targets are skipped.
func (w *walker) assignmentFact(n *sitter.Node) {
	name := w.ident(n.ChildByFieldId(w.g.left))
	right := n.ChildByFieldId(w.g.right)
	if name == "" || right == nil {
		return
	}
	line := int(n.StartPosition().Row) + 1
	if top := w.top(); top != nil && top.isClass {
		class := w.constantClass()
		if class == "" {
			return
		}
		if value, ok := w.literal(right); ok {
			w.res.Constants = append(w.res.Constants, syntax.Constant{Class: class, Name: name, Value: value, Line: line})
		}
		return
	}
	w.res.Assigns = append(w.res.Assigns, syntax.Assign{
		FromSymbol: w.fromSymbol(),
		Target:     name,
		Value:      w.rootExpr(right),
		Line:       line,
	})
}

// locals records the names a parameter list or binding target n binds
// inside function sym as Local facts: they shadow module-level names and
// imports. Attribute and subscript targets bind no name. A module-level
// binding (sym -1: a loop, with, walrus, comprehension or lambda binder, a
// tuple target) is recorded too (spec 011); receiver typing ignores it.
func (w *walker) locals(n *sitter.Node, sym int) {
	if n == nil {
		return
	}
	switch n.Kind() {
	case "identifier":
		if name := w.ident(n); name != "" {
			w.res.Locals = append(w.res.Locals, syntax.Local{FromSymbol: sym, Name: name, Line: int(n.StartPosition().Row) + 1, Param: -1})
		}
	case "default_parameter":
		w.locals(n.ChildByFieldName("name"), sym)
	case "typed_parameter", "typed_default_parameter": // (identifier) type: (type ...)
		id := n.ChildByFieldName("name")
		if n.Kind() == "typed_parameter" && n.NamedChildCount() > 0 {
			id = n.NamedChild(0)
		}
		name := w.ident(id)
		if name == "" {
			w.locals(id, sym) // *args: T, **kw: T
			return
		}
		l := syntax.Local{FromSymbol: sym, Name: name, Line: int(id.StartPosition().Row) + 1, Param: -1}
		if typ := n.ChildByFieldName("type"); typ != nil {
			ann := typ.Utf8Text(w.src)
			l.Union = unionMembers(ann) // `x: A | B`: the caller's value is one of them (T027)
			l.Type = w.declaredType(ann)
		}
		w.res.Locals = append(w.res.Locals, l)
	case "parameters", "lambda_parameters", "pattern_list", "tuple_pattern", "list_pattern",
		"tuple", "list", "parenthesized_expression", "as_pattern_target",
		"list_splat_pattern", "dictionary_splat_pattern", "list_splat":
		for i := uint(0); i < n.NamedChildCount(); i++ {
			w.locals(n.NamedChild(i), sym)
		}
	}
}

// iterLocals records the targets of a `for` statement or comprehension
// clause n; a simple-name target takes From the iterated value.
func (w *walker) iterLocals(n *sitter.Node) {
	left := n.ChildByFieldName("left")
	first := len(w.res.Locals)
	w.locals(left, w.fromSymbol())
	// A comprehension's `in a, b` repeats the right field: no one value.
	if w.ident(left) != "" && len(w.res.Locals) > first && len(w.fieldChildren(n, w.g.right)) == 1 {
		w.setFrom(first, n.ChildByFieldId(w.g.right), syntax.FromIter)
	}
}

// firstFrom gives the first name of tuple or list target left, whose Locals
// start at index first, From the value of assignment n. A first element that
// is no simple name (nested, starred, attribute) gets nothing.
func (w *walker) firstFrom(n, left *sitter.Node, first int) {
	switch left.Kind() {
	case "pattern_list", "tuple_pattern", "list_pattern":
	default:
		return
	}
	for i := uint(0); i < left.NamedChildCount(); i++ {
		c := left.NamedChild(i)
		if c.KindId() == w.g.kComment {
			continue
		}
		if w.ident(c) != "" && len(w.res.Locals) > first {
			w.setFrom(first, n.ChildByFieldId(w.g.right), syntax.FromFirst)
		}
		return
	}
}

// setFrom sets From and FromKind of Local i, unless value n says nothing
// (ExprOther, a literal or None).
func (w *walker) setFrom(i int, n *sitter.Node, kind string) {
	if n == nil {
		return
	}
	switch e := w.rootExpr(n); e.Kind {
	case syntax.ExprOther, syntax.ExprLiteral, syntax.ExprNull:
	default:
		w.res.Locals[i].From, w.res.Locals[i].FromKind = &e, kind
	}
}

// captures records the names match pattern n binds as Locals of sym: a
// capture (`case u`, `case [u]`, `case {"k": u}`, `case P(x=u)`), a star
// (`*rest`, `**kw`) and an `as` name. A class pattern's class and a
// keyword pattern's key bind nothing; a dotted value pattern neither.
func (w *walker) captures(n *sitter.Node, sym int) {
	for i := uint(0); i < n.NamedChildCount(); i++ {
		c := n.NamedChild(i)
		switch c.Kind() {
		case "dotted_name":
			if c.NamedChildCount() == 1 && n.Kind() != "class_pattern" {
				w.locals(c.NamedChild(0), sym)
			}
		case "identifier":
			if n.Kind() == "splat_pattern" || n.Kind() == "as_pattern" {
				w.locals(c, sym)
			}
		default:
			w.captures(c, sym)
		}
	}
}

// parameters records a def's parameters as Local facts with their position
// in the written list (`self`/`cls` included; the `*` and `/` separators
// take none), default and variadic flag.
func (w *walker) parameters(n *sitter.Node, sym int) {
	if n == nil {
		return
	}
	pos := 0
	for i := uint(0); i < n.NamedChildCount(); i++ {
		c := n.NamedChild(i)
		switch c.Kind() {
		case "comment", "keyword_separator", "positional_separator":
			continue
		}
		first := len(w.res.Locals)
		w.locals(c, sym)
		variadic := c.Kind() == "list_splat_pattern" || c.Kind() == "dictionary_splat_pattern" ||
			(c.Kind() == "typed_parameter" && c.NamedChildCount() > 0 &&
				(c.NamedChild(0).Kind() == "list_splat_pattern" || c.NamedChild(0).Kind() == "dictionary_splat_pattern"))
		var def *syntax.Expr
		if c.Kind() == "default_parameter" || c.Kind() == "typed_default_parameter" {
			if v := c.ChildByFieldName("value"); v != nil {
				e := w.expr(v, 1)
				def = &e
			}
		}
		for j := first; j < len(w.res.Locals); j++ {
			l := &w.res.Locals[j]
			l.Param, l.Variadic = pos, variadic
			if !l.Declared {
				l.Default = def
			}
		}
		pos++
	}
}

// augmentedFact records `x += v` as an Assign with Aug, and `self.x += v` (or
// a class-body `x += v`) as a Field with Aug, and `obj.x += v` as an Outside
// Aug field. Other targets are skipped.
func (w *walker) augmentedFact(n *sitter.Node) {
	left, right := n.ChildByFieldName("left"), n.ChildByFieldName("right")
	if left == nil || right == nil {
		return
	}
	line := int(n.StartPosition().Row) + 1
	v := w.rootExpr(right)
	top := w.top()
	switch {
	case left.KindId() == w.g.kAttribute:
		name := w.ident(left.ChildByFieldId(w.g.attribute))
		switch {
		case name == "":
		case w.selfField(left):
			w.res.Fields = append(w.res.Fields, syntax.Field{FromSymbol: top.sym, Name: name, Value: &v, Line: line, Aug: true})
		default: // through another object, as `x.f = v`
			w.res.Fields = append(w.res.Fields, syntax.Field{FromSymbol: w.fromSymbol(), Name: name, Line: line, Outside: true, Aug: true})
		}
	case w.ident(left) == "":
	case top != nil && top.isClass:
		w.res.Fields = append(w.res.Fields, syntax.Field{FromSymbol: top.sym, Name: w.ident(left), Value: &v, Line: line, Aug: true})
	default:
		w.res.Assigns = append(w.res.Assigns, syntax.Assign{
			FromSymbol: w.fromSymbol(), Target: w.ident(left), Value: v, Line: line, Aug: true,
		})
	}
}

// returnFact records a return statement inside a function; a bare return
// is a null value. Lambdas have no return statements.
func (w *walker) returnFact(n *sitter.Node) {
	sym := w.fromSymbol()
	if sym < 0 || w.top().isClass {
		return
	}
	v := syntax.Expr{Kind: syntax.ExprNull}
	for i := uint(0); i < n.NamedChildCount(); i++ {
		if c := n.NamedChild(i); c.Kind() != "comment" {
			v = w.rootExpr(c)
			break
		}
	}
	w.res.Returns = append(w.res.Returns, syntax.Return{FromSymbol: sym, Value: v, Line: int(n.StartPosition().Row) + 1})
}

// declaration records the annotation of a simple-name target (`x: T`, `x:
// T = v`) as a declared Local: it binds no value of its own (T027). In a
// function an annotation without a value is recorded as such (it makes x
// local); a union annotation (two or more members) is recorded with its
// members wherever the name is bound, module level included, since each
// member is a type the name may hold.
func (w *walker) declaration(n, left *sitter.Node) {
	typ := n.ChildByFieldName("type")
	if typ == nil {
		return // x = v
	}
	sym, valued := w.fromSymbol(), n.ChildByFieldId(w.g.right) != nil
	if top := w.top(); top != nil && top.isClass {
		if !valued {
			w.locals(left, sym) // a class-body annotation, as before
		}
		return // its declared type travels on the Field (fieldFact)
	}
	ann := typ.Utf8Text(w.src)
	union, declared := unionMembers(ann), w.declaredType(ann)
	if union == nil && declared == "" && (sym < 0 || valued) {
		return // nothing to record: the value, if any, is what the name holds
	}
	w.res.Locals = append(w.res.Locals, syntax.Local{
		FromSymbol: sym, Name: w.ident(left), Line: int(left.StartPosition().Row) + 1,
		Param: -1, Declared: true, Type: declared, Union: union,
	})
}

// fieldFact records a binding of a field of the enclosing class (T027):
// `self.x = v`, `self.x: T [= v]` in a method, `x = v`, `x: T [= v]` in a
// class body. An annotation without a value is kept only for a union.
func (w *walker) fieldFact(n *sitter.Node) {
	top, left := w.top(), n.ChildByFieldId(w.g.left)
	if left == nil {
		return
	}
	if left.KindId() != w.g.kAttribute {
		w.targetFields(left)
	}
	if top == nil && left.KindId() != w.g.kAttribute {
		return
	}
	var name string
	switch {
	case top != nil && top.isClass && left.KindId() != w.g.kAttribute:
		name = w.ident(left)
	case left.KindId() == w.g.kAttribute:
		if !w.selfField(left) {
			w.outsideField(left)
			return
		}
		name = w.ident(left.ChildByFieldId(w.g.attribute))
	}
	if name == "" {
		return
	}
	f := syntax.Field{FromSymbol: top.sym, Name: name, Line: int(n.StartPosition().Row) + 1}
	if right := n.ChildByFieldId(w.g.right); right != nil {
		v := w.rootExpr(right)
		f.Value = &v
	}
	if typ := n.ChildByFieldName("type"); typ != nil {
		ann := typ.Utf8Text(w.src)
		f.Union = unionMembers(ann)
		f.Type = w.declaredType(ann)
	}
	if f.Value == nil && f.Union == nil && f.Type == "" {
		return
	}
	w.res.Fields = append(w.res.Fields, f)
}

// selfField reports whether attribute target n is `self.x` in a method.
func (w *walker) selfField(n *sitter.Node) bool {
	top := w.top()
	return top != nil && !top.isClass && w.ident(n.ChildByFieldId(w.g.object)) == "self" &&
		top.sym >= 0 && w.res.Symbols[top.sym].Kind == KindMethod
}

// outsideField records an attribute target that is no `self.x` of a method
// (`x.f = v`, `self.a.f = v`) as an Outside field: another object's field,
// of a type nobody wrote (T027).
func (w *walker) outsideField(n *sitter.Node) {
	if name := w.ident(n.ChildByFieldId(w.g.attribute)); name != "" {
		w.res.Fields = append(w.res.Fields, syntax.Field{
			FromSymbol: w.fromSymbol(), Name: name, Line: int(n.StartPosition().Row) + 1, Outside: true,
		})
	}
}

// targetFields records the attribute targets inside a tuple or list target
// (`self.a, b.c = ...`): `self.x` binds a value nobody recorded, another
// object's attribute is an Outside field.
func (w *walker) targetFields(n *sitter.Node) {
	switch n.Kind() {
	case "pattern_list", "tuple_pattern", "list_pattern", "tuple", "list", "parenthesized_expression", "list_splat_pattern":
		for i := uint(0); i < n.NamedChildCount(); i++ {
			w.targetFields(n.NamedChild(i))
		}
	case "attribute":
		if !w.selfField(n) {
			w.outsideField(n)
			return
		}
		if name := w.ident(n.ChildByFieldId(w.g.attribute)); name != "" {
			v := syntax.Expr{Kind: syntax.ExprOther}
			w.res.Fields = append(w.res.Fields, syntax.Field{
				FromSymbol: w.top().sym, Name: name, Value: &v, Line: int(n.StartPosition().Row) + 1,
			})
		}
	}
}

// unionMembers returns the members of a union annotation as written
// (`A | B`, `Union[A, B]`, `Optional[A | B]`, a quoted forward reference),
// None dropped, or nil when fewer than two remain.
func unionMembers(annotation string) []string {
	out := annotationMembers(annotation)
	if len(out) < 2 {
		return nil
	}
	return out
}

// annotationMembers flattens an annotation into its members as written,
// None dropped and quotes stripped.
func annotationMembers(annotation string) []string {
	var out []string
	var add func(t string)
	add = func(t string) {
		t = strings.TrimSpace(collapse(t))
		if len(t) >= 2 && (t[0] == '"' || t[0] == '\'') && t[len(t)-1] == t[0] {
			add(t[1 : len(t)-1])
			return
		}
		if parts := splitTop(t, '|'); len(parts) > 1 {
			for _, p := range parts {
				add(p)
			}
			return
		}
		if open := strings.IndexByte(t, '['); open > 0 && strings.HasSuffix(t, "]") {
			// Union[...], Optional[...], typing.Union[...], t.Optional[...]
			head := t[:open]
			if i := strings.LastIndexByte(head, '.'); i >= 0 {
				head = head[i+1:]
			}
			if head == "Union" || head == "Optional" {
				for _, p := range splitTop(t[open+1:len(t)-1], ',') {
					add(p)
				}
				return
			}
		}
		if t != "" && t != "None" {
			out = append(out, t)
		}
	}
	add(annotation)
	return out
}

// declaredType normalises an annotation to the single type it declares
// (spec 005 research R1): quotes stripped, None dropped (`Optional[T]`,
// `T | None`), a subscripted generic reduced to its dotted head, and ""
// for a union of two or more, Any, object, type[...], Literal[...], a
// type variable or anything that is no dotted name.
func (w *walker) declaredType(annotation string) string {
	members := annotationMembers(annotation)
	if len(members) != 1 {
		return ""
	}
	t := members[0]
	for { // ClassVar[T], Final[T], Annotated[T, ...] declare T
		open := strings.IndexByte(t, '[')
		if open <= 0 || !strings.HasSuffix(t, "]") {
			break
		}
		head := t[:open]
		if i := strings.LastIndexByte(head, '.'); i >= 0 {
			head = head[i+1:]
		}
		if head != "ClassVar" && head != "Final" && head != "Annotated" {
			break
		}
		inner := splitTop(t[open+1:len(t)-1], ',')
		return w.declaredType(inner[0])
	}
	if open := strings.IndexByte(t, '['); open >= 0 {
		t = strings.TrimSpace(t[:open])
	}
	if t == "" || t == "object" || t == "type" {
		return ""
	}
	for _, seg := range strings.Split(t, ".") {
		if !isIdentifier(seg) {
			return ""
		}
	}
	switch last := t[strings.LastIndexByte(t, '.')+1:]; last {
	case "Any", "Type", "Literal", "Final", "ClassVar", "Self", "Annotated", "Callable", "NoReturn", "Never", "LiteralString":
		return ""
	}
	if w.isTypeParam(t) {
		return ""
	}
	return t
}

func isIdentifier(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		if r == '_' || unicode.IsLetter(r) || (i > 0 && unicode.IsDigit(r)) {
			continue
		}
		return false
	}
	return true
}

// isTypeParam reports whether name is a type variable in scope: a
// module-level TypeVar/ParamSpec/TypeVarTuple, or a PEP 695 parameter of
// the def being read or of an enclosing function or class.
func (w *walker) isTypeParam(name string) bool {
	if w.typeVars[name] || w.defParams[name] {
		return true
	}
	for _, s := range w.scopes {
		if s.tparams[name] {
			return true
		}
	}
	return false
}

// typeParamNames returns the PEP 695 type parameters a def or class
// declares (`def f[T, *Ts, **P](...)`), or nil.
func (w *walker) typeParamNames(def *sitter.Node) map[string]bool {
	tp := def.ChildByFieldName("type_parameters")
	if tp == nil {
		return nil
	}
	text := strings.TrimSpace(tp.Utf8Text(w.src))
	text = strings.TrimSuffix(strings.TrimPrefix(text, "["), "]")
	out := map[string]bool{}
	for _, part := range splitTop(text, ',') {
		part = strings.TrimLeft(strings.TrimSpace(part), "*")
		end := strings.IndexAny(part, ":= \t\n")
		if end >= 0 {
			part = part[:end]
		}
		if isIdentifier(part) {
			out[part] = true
		}
	}
	return out
}

// collectTypeVars records the names bound at module level (not inside a
// def or class) by `X = TypeVar(...)`, `typing.ParamSpec(...)` or
// `TypeVarTuple(...)`, before the walk so a use above the definition counts.
func (w *walker) collectTypeVars(n *sitter.Node) {
	switch n.Kind() {
	case "function_definition", "class_definition", "lambda":
		return
	case "assignment":
		left, right := n.ChildByFieldName("left"), n.ChildByFieldName("right")
		if name := w.ident(left); name != "" && right != nil && right.Kind() == "call" {
			if fn := right.ChildByFieldName("function"); fn != nil {
				callee := collapse(fn.Utf8Text(w.src))
				switch callee[strings.LastIndexByte(callee, '.')+1:] {
				case "TypeVar", "ParamSpec", "TypeVarTuple":
					w.typeVars[name] = true
				}
			}
		}
		return
	}
	for i := uint(0); i < n.NamedChildCount(); i++ {
		w.collectTypeVars(n.NamedChild(i))
	}
}

// splitTop splits s at sep outside brackets.
func splitTop(s string, sep byte) []string {
	var out []string
	depth, start := 0, 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '[', '(':
			depth++
		case ']', ')':
			depth--
		case sep:
			if depth == 0 {
				out = append(out, s[start:i])
				start = i + 1
			}
		}
	}
	return append(out, s[start:])
}

// constantClass is `<module>.<Class>[.<Nested>]` for a class body nested only
// in classes, or "" when a function encloses it.
func (w *walker) constantClass() string {
	names := make([]string, 0, len(w.scopes)+1)
	if w.fc.Module != "" {
		names = append(names, w.fc.Module)
	}
	for _, s := range w.scopes {
		if !s.isClass {
			return ""
		}
		names = append(names, s.name)
	}
	return strings.Join(names, ".")
}

// expr builds the bounded expression tree of n at the given depth (root 1).
// chain repeats the receiver-step classification of expr and callExpr: a
// change to what either reads as a step belongs there too.
func (w *walker) expr(n *sitter.Node, depth int) syntax.Expr {
	if n == nil || depth > syntax.MaxExprDepth || n.IsMissing() {
		return otherExpr
	}
	switch n.KindId() {
	case w.g.kIdentifier:
		return syntax.Expr{Kind: syntax.ExprName, Text: n.Utf8Text(w.src)}
	case w.g.kAttribute:
		attr := w.ident(n.ChildByFieldId(w.g.attribute))
		if attr == "" {
			return otherExpr
		}
		recv := w.expr(n.ChildByFieldId(w.g.object), depth+1)
		return syntax.Expr{Kind: syntax.ExprAttr, Text: attr, Recv: &recv}
	case w.g.kCall:
		e, _ := w.callExpr(n, n.ChildByFieldId(w.g.function), depth)
		return e
	case w.g.kSubscript:
		recv := w.expr(n.ChildByFieldId(w.g.value), depth+1)
		e := syntax.Expr{Kind: syntax.ExprSubscript, Recv: &recv}
		for _, c := range w.fieldChildren(n, w.g.subscript) {
			e.Args = append(e.Args, w.expr(&c, depth+1))
		}
		return e
	case w.g.kString:
		if value, ok := w.literal(n); ok {
			return syntax.Expr{Kind: syntax.ExprString, Text: value}
		}
		if !n.HasError() {
			if e, ok := w.fstring(n, depth); ok {
				return e
			}
			return literalExpr // a t-string or bytes
		}
	case w.g.kBinaryOperator:
		if e, ok := w.plusConcat(n, depth); ok {
			return e
		}
	case w.g.kAwait, w.g.kParenthesized:
		return w.expr(w.soleChild(n), depth) // transparent
	case w.g.kConditional: // a if c else b
		if n.NamedChildCount() == 3 {
			return syntax.Expr{Kind: syntax.ExprCond, Args: []syntax.Expr{
				w.expr(n.NamedChild(0), depth+1), w.expr(n.NamedChild(2), depth+1),
			}}
		}
	case w.g.kNone:
		return syntax.Expr{Kind: syntax.ExprNull}
	default:
		if w.g.literals[n.KindId()] {
			e := literalExpr
			switch t := n.Utf8Text(w.src); n.Kind() {
			case "integer":
				if syntax.DecimalInt(t) {
					e.Text = t
				}
			case "true", "false":
				e.Text = t // True, False
			}
			return e
		}
	}
	return otherExpr
}

var bracesUnescaped = strings.NewReplacer("{{", "{", "}}", "}")

// formatted reports whether f-string interpolation n carries a format spec
// (`{x:03d}`), a conversion (`{x!r}`) or a self-documenting `=`
// (`{x=}`): its text is not the value's plain rendering.
func formatted(n *sitter.Node) bool {
	for i := uint(0); i < n.ChildCount(); i++ {
		switch n.Child(i).Kind() {
		case "format_specifier", "type_conversion", "=":
			return true
		}
	}
	return false
}

// fstring builds an f-string as an ExprConcat: literal text and escaped
// braces are ExprString parts, each interpolation its expression; format
// specs and conversions are dropped. ok is false for any other prefixed
// string (bytes, t-strings).
func (w *walker) fstring(n *sitter.Node, depth int) (syntax.Expr, bool) {
	count := n.ChildCount()
	if count < 2 || n.KindId() != w.g.kString {
		return syntax.Expr{}, false
	}
	prefix := n.Child(0).Utf8Text(w.src)
	if !strings.ContainsAny(prefix, "fF") || strings.ContainsAny(prefix, "tTbB") {
		return syntax.Expr{}, false
	}
	e := syntax.Expr{Kind: syntax.ExprConcat}
	var lit strings.Builder
	flush := func() {
		if lit.Len() > 0 {
			e.Args = append(e.Args, syntax.Expr{Kind: syntax.ExprString, Text: lit.String()})
			lit.Reset()
		}
	}
	for i := uint(1); i < count-1; i++ {
		c := n.Child(i)
		switch c.KindId() {
		case w.g.kStringContent:
			lit.WriteString(bracesUnescaped.Replace(c.Utf8Text(w.src)))
		case w.g.kEscapeInterpolation:
			lit.WriteString(c.Utf8Text(w.src)[:1]) // `{{` is `{`, `}}` is `}`
		case w.g.kInterpolation:
			flush()
			if formatted(c) {
				e.Args = append(e.Args, otherExpr) // a format spec, conversion or `=`: any text
			} else {
				e.Args = append(e.Args, w.expr(c.ChildByFieldName("expression"), depth+1))
			}
		}
	}
	flush()
	return e, true
}

// plusConcat builds `a + b` as an ExprConcat when an operand is a string
// literal or itself a concatenation; the operands' parts are flattened in
// order. ok is false for any other binary operator or operands.
func (w *walker) plusConcat(n *sitter.Node, depth int) (syntax.Expr, bool) {
	op := n.ChildByFieldName("operator")
	left, right := n.ChildByFieldName("left"), n.ChildByFieldName("right")
	if op == nil || op.Utf8Text(w.src) != "+" || left == nil || right == nil {
		return syntax.Expr{}, false
	}
	l, r := w.expr(left, depth+1), w.expr(right, depth+1)
	isText := func(e syntax.Expr) bool { return e.Kind == syntax.ExprString || e.Kind == syntax.ExprConcat }
	if !isText(l) && !isText(r) {
		return syntax.Expr{}, false
	}
	e := syntax.Expr{Kind: syntax.ExprConcat}
	for _, p := range []syntax.Expr{l, r} {
		if p.Kind == syntax.ExprConcat {
			e.Args = append(e.Args, p.Args...)
		} else {
			e.Args = append(e.Args, p)
		}
	}
	return e, true
}

// rootExpr is the tree of a recorded expression n, with its Spine when the
// tree lost the root of its receiver chain.
func (w *walker) rootExpr(n *sitter.Node) syntax.Expr {
	e := w.expr(n, 1)
	e.Spine = w.spine(n)
	return e
}

// spine is Expr.Spine of n: nil unless its receiver chain is deeper than
// MaxExprDepth and at most MaxSpineSteps long. The chain is measured before
// any step is allocated.
func (w *walker) spine(n *sitter.Node) []syntax.SpineStep {
	depth, ok := w.chain(n, nil)
	if !ok || depth <= syntax.MaxExprDepth {
		return nil
	}
	steps := make([]syntax.SpineStep, depth)
	i := depth
	w.chain(n, func(name *sitter.Node, called bool) {
		i--
		steps[i] = syntax.SpineStep{Name: "[]", Called: called}
		if name != nil {
			steps[i].Name = name.Utf8Text(w.src)
		}
	})
	return steps
}

// chain follows the receiver chain of n from the outermost step to the root,
// passing visit (when not nil) each step's name node, nil for a subscript. It
// returns the number of steps, one per level of the tree expr builds, and
// false when the chain starts at neither a name nor a call of a name or has
// more than MaxSpineSteps steps, where it stops walking.
func (w *walker) chain(n *sitter.Node, visit func(name *sitter.Node, called bool)) (int, bool) {
	for depth := 1; depth <= syntax.MaxSpineSteps; depth++ {
		n = w.transparent(n)
		if n == nil || n.IsMissing() {
			return 0, false
		}
		var name, next *sitter.Node
		called := false
		switch n.KindId() {
		case w.g.kIdentifier:
			name = n
		case w.g.kAttribute:
			name, next = n.ChildByFieldId(w.g.attribute), n.ChildByFieldId(w.g.object)
			if !w.isName(name) || next == nil {
				return 0, false
			}
		case w.g.kSubscript:
			if next = n.ChildByFieldId(w.g.value); next == nil {
				return 0, false
			}
		case w.g.kCall:
			// The callee is read as callExpr reads it: a parenthesized one
			// is no name.
			fn := n.ChildByFieldId(w.g.function)
			called = true
			switch {
			case w.isName(fn):
				name = fn
			case fn != nil && fn.KindId() == w.g.kAttribute:
				name, next = fn.ChildByFieldId(w.g.attribute), fn.ChildByFieldId(w.g.object)
				if !w.isName(name) || next == nil {
					return 0, false
				}
			default:
				return 0, false
			}
		default:
			return 0, false
		}
		if visit != nil {
			visit(name, called)
		}
		if next == nil {
			return depth, true
		}
		n = next
	}
	return 0, false
}

// markInner marks the nearest call that callee fn is reached through, if
// any: that call is Inner (the calls below it are marked by it in turn).
func (w *walker) markInner(fn *sitter.Node) {
	through := false // an attribute or subscript lies between
	for n := fn; n != nil; {
		switch n.KindId() {
		case w.g.kAttribute:
			n, through = n.ChildByFieldId(w.g.object), true
		case w.g.kSubscript:
			n, through = n.ChildByFieldId(w.g.value), true
		case w.g.kAwait, w.g.kParenthesized:
			n = w.soleChild(n)
		case w.g.kCall:
			if through {
				if w.inner == nil {
					w.inner = map[uintptr]bool{}
				}
				w.inner[n.Id()] = true
			}
			return
		default:
			return
		}
	}
}

// transparent strips the parentheses and `await` around n, as expr does.
func (w *walker) transparent(n *sitter.Node) *sitter.Node {
	for n != nil && (n.KindId() == w.g.kAwait || n.KindId() == w.g.kParenthesized) {
		n = w.soleChild(n)
	}
	return n
}

// isName reports whether n is an identifier that is present.
func (w *walker) isName(n *sitter.Node) bool {
	return n != nil && n.KindId() == w.g.kIdentifier && !n.IsMissing()
}

// callArgNodes are the value nodes of call n's arguments, one per entry of
// the Expr.Args callExpr builds (a keyword argument contributes its value).
func (w *walker) callArgNodes(n *sitter.Node) []*sitter.Node {
	args := n.ChildByFieldId(w.g.arguments)
	if args == nil {
		return nil
	}
	if args.KindId() != w.g.kArgumentList {
		return []*sitter.Node{args} // a bare generator argument
	}
	var out []*sitter.Node
	for i := uint(0); i < args.NamedChildCount(); i++ {
		c := args.NamedChild(i)
		switch c.KindId() {
		case w.g.kComment:
		case w.g.kKeywordArgument:
			out = append(out, c.ChildByFieldId(w.g.value))
		default:
			out = append(out, c)
		}
	}
	return out
}

// callExpr builds call n with callee fn: a.f(x) has Text "f" and Recv a,
// f(x) has no Recv, and any other callee is kept whole in Recv with Text "".
// It also returns the called name's node (nil when the callee is not a name
// or attribute), whose line a Call fact carries.
func (w *walker) callExpr(n, fn *sitter.Node, depth int) (syntax.Expr, *sitter.Node) {
	e := syntax.Expr{Kind: syntax.ExprCall}
	var name *sitter.Node
	if fn != nil {
		switch fn.KindId() {
		case w.g.kIdentifier:
			name = fn
			e.Text = fn.Utf8Text(w.src)
		case w.g.kAttribute:
			if attr := fn.ChildByFieldId(w.g.attribute); w.ident(attr) != "" {
				name = attr
				e.Text = attr.Utf8Text(w.src)
				recv := w.expr(fn.ChildByFieldId(w.g.object), depth+1)
				e.Recv = &recv
			}
		}
		if name == nil {
			recv := w.expr(fn, depth+1)
			e.Recv = &recv
		}
	}
	args := n.ChildByFieldId(w.g.arguments)
	if args == nil {
		return e, name
	}
	if args.KindId() != w.g.kArgumentList {
		e.Args = []syntax.Expr{otherExpr} // a bare generator argument
		return e, name
	}
	count := args.NamedChildCount()
	if count == 0 {
		return e, name
	}
	e.Args = make([]syntax.Expr, 0, count)
	for i := uint(0); i < count; i++ {
		c := args.NamedChild(i)
		switch c.KindId() {
		case w.g.kComment:
		case w.g.kKeywordArgument:
			a := w.expr(c.ChildByFieldId(w.g.value), depth+1)
			a.Key = w.ident(c.ChildByFieldId(w.g.name))
			e.Args = append(e.Args, a)
		case w.g.kListSplat:
			e.Args = append(e.Args, syntax.Expr{Kind: syntax.ExprOther, Text: "*"})
		case w.g.kDictionarySplat:
			e.Args = append(e.Args, syntax.Expr{Kind: syntax.ExprOther, Text: "**"})
		default:
			e.Args = append(e.Args, w.expr(c, depth+1))
		}
	}
	return e, name
}

// literal returns the value of a plain string literal as written between its
// quotes (any quoting; r and u prefixes allowed). f-strings, t-strings and
// bytes are not literals.
func (w *walker) literal(n *sitter.Node) (string, bool) {
	if n.KindId() != w.g.kString || n.HasError() {
		return "", false
	}
	count := n.ChildCount()
	if count < 2 {
		return "", false
	}
	start, end := n.Child(0), n.Child(count-1)
	if start.KindId() != w.g.kStringStart || end.KindId() != w.g.kStringEnd ||
		strings.ContainsAny(start.Utf8Text(w.src), "fFtTbB") {
		return "", false
	}
	for i := uint(1); i < count-1; i++ {
		if n.Child(i).KindId() == w.g.kInterpolation {
			return "", false
		}
	}
	return string(w.src[start.EndByte():end.StartByte()]), true
}

// fieldChildren returns n's children under field id (a subscript may have
// several indexes).
func (w *walker) fieldChildren(n *sitter.Node, field uint16) []sitter.Node {
	var out []sitter.Node
	w.cursor.Reset(*n)
	for ok := w.cursor.GotoFirstChild(); ok; ok = w.cursor.GotoNextSibling() {
		if w.cursor.FieldId() == field {
			out = append(out, *w.cursor.Node())
		}
	}
	return out
}

// ident returns the text of a valid identifier node, or "".
func (w *walker) ident(n *sitter.Node) string {
	if n == nil || n.KindId() != w.g.kIdentifier || n.IsMissing() {
		return ""
	}
	return n.Utf8Text(w.src)
}

// soleChild returns the one named non-comment child of n, or nil.
func (w *walker) soleChild(n *sitter.Node) *sitter.Node {
	var only *sitter.Node
	for i := uint(0); i < n.NamedChildCount(); i++ {
		c := n.NamedChild(i)
		if c == nil || c.KindId() == w.g.kComment {
			continue
		}
		if only != nil {
			return nil
		}
		only = c
	}
	return only
}

// --- __all__ and export rules ---

func (w *walker) isAllIdent(n *sitter.Node) bool {
	return n != nil && n.Kind() == "identifier" && n.Utf8Text(w.src) == "__all__"
}

// trackAll records a module-level `__all__ = <rhs>`. Only a single
// assignment of a list or tuple of plain string literals counts as literal.
func (w *walker) trackAll(rhs *sitter.Node) {
	if w.all.assigned {
		w.all.dynamic = true
		return
	}
	w.all.assigned = true
	if rhs == nil || (rhs.Kind() != "list" && rhs.Kind() != "tuple") {
		w.all.dynamic = true
		return
	}
	names := make(map[string]bool)
	elems := rhs.NamedChildren(w.cursor)
	for i := range elems {
		e := &elems[i]
		if e.Kind() == "comment" {
			continue
		}
		if e.Kind() != "string" {
			w.all.dynamic = true
			return
		}
		s, ok := w.stringContent(e)
		if !ok {
			w.all.dynamic = true
			return
		}
		names[s] = true
	}
	w.all.literal = true
	w.all.names = names
}

// applyExported sets Symbol.Exported once the whole module (and so its
// __all__) has been read. Symbols are in source order, so a class is always
// decided before its members.
func (w *walker) applyExported() {
	useAll := w.all.literal && !w.all.dynamic
	for i := range w.res.Symbols {
		s := &w.res.Symbols[i]
		m := w.meta[i]
		switch {
		case m.isAll, m.inFunc:
			s.Exported = false
		case m.parent == -1:
			if useAll {
				s.Exported = w.all.names[s.Name]
			} else {
				s.Exported = !strings.HasPrefix(s.Name, "_")
			}
		default:
			s.Exported = w.res.Symbols[m.parent].Exported && memberExported(s.Name)
		}
	}
}

// memberExported applies the underscore rule to a class member. Dunder names
// (__init__, __repr__) are part of the class's public protocol and count as
// exported; other leading-underscore names, including name-mangled __x, do
// not.
func memberExported(name string) bool {
	if isDunder(name) {
		return true
	}
	return !strings.HasPrefix(name, "_")
}

func isDunder(name string) bool {
	return len(name) > 4 && strings.HasPrefix(name, "__") && strings.HasSuffix(name, "__")
}

// --- scope helpers ---

func (w *walker) push(s scope) { w.scopes = append(w.scopes, s) }
func (w *walker) pop()         { w.scopes = w.scopes[:len(w.scopes)-1] }

func (w *walker) top() *scope {
	if len(w.scopes) == 0 {
		return nil
	}
	return &w.scopes[len(w.scopes)-1]
}

func (w *walker) parentDesc() string {
	if top := w.top(); top != nil {
		return top.desc
	}
	return ""
}

// receiver is the enclosing class chain ("Outer.Inner"); function scopes are
// skipped, so a nested function keeps its method's class chain.
func (w *walker) receiver() string {
	var names []string
	for _, s := range w.scopes {
		if s.isClass {
			names = append(names, s.name)
		}
	}
	return strings.Join(names, ".")
}

// fromSymbol is the innermost enclosing symbol, -1 at module level.
func (w *walker) fromSymbol() int {
	if top := w.top(); top != nil {
		return top.sym
	}
	return -1
}

// --- node and text helpers ---

// identText returns the text of a valid identifier node, or "".
func identText(n *sitter.Node, src []byte) string {
	if n == nil || n.IsMissing() || n.IsError() || n.Kind() != "identifier" {
		return ""
	}
	return n.Utf8Text(src)
}

// dottedName returns "a.b.c" for an identifier, an attribute chain of
// identifiers, or a dotted_name node.
func dottedName(n *sitter.Node, src []byte) (string, bool) {
	if n == nil || n.HasError() {
		return "", false
	}
	switch n.Kind() {
	case "identifier":
		return n.Utf8Text(src), true
	case "attribute":
		obj, ok := dottedName(n.ChildByFieldName("object"), src)
		attr := identText(n.ChildByFieldName("attribute"), src)
		if !ok || attr == "" {
			return "", false
		}
		return obj + "." + attr, true
	case "dotted_name":
		var parts []string
		for i := uint(0); i < n.NamedChildCount(); i++ {
			id := identText(n.NamedChild(i), src)
			if id == "" {
				return "", false
			}
			parts = append(parts, id)
		}
		return strings.Join(parts, "."), len(parts) > 0
	}
	return "", false
}

// isSuperCall reports whether n is a `super(...)` call.
func isSuperCall(n *sitter.Node, src []byte) bool {
	if n == nil || n.Kind() != "call" {
		return false
	}
	return identText(n.ChildByFieldName("function"), src) == "super"
}

func hasAbstractDecorator(decorators []string) bool {
	for _, d := range decorators {
		if d == "@abstractmethod" || d == "@abc.abstractmethod" {
			return true
		}
	}
	return false
}

// abstractBases reports a base list naming Protocol or ABC (also dotted or
// subscripted) or passing metaclass=ABCMeta.
func abstractBases(args *sitter.Node, src []byte) bool {
	if args == nil {
		return false
	}
	for i := uint(0); i < args.NamedChildCount(); i++ {
		c := args.NamedChild(i)
		switch c.Kind() {
		case "keyword_argument":
			name, val := c.ChildByFieldName("name"), c.ChildByFieldName("value")
			if name == nil || val == nil || name.Utf8Text(src) != "metaclass" {
				continue
			}
			if d, ok := dottedName(val, src); ok && (d == "ABCMeta" || d == "abc.ABCMeta") {
				return true
			}
		default:
			t := c
			if c.Kind() == "subscript" {
				t = c.ChildByFieldName("value")
			}
			if t == nil {
				continue
			}
			if d, ok := dottedName(t, src); ok {
				switch d {
				case "Protocol", "typing.Protocol", "ABC", "abc.ABC":
					return true
				}
			}
		}
	}
	return false
}

// bodiless reports a body of only `...`, `pass`, a docstring or
// `raise NotImplementedError`.
func bodiless(body *sitter.Node, src []byte) bool {
	if body == nil {
		return false
	}
	stmts := 0
	for i := uint(0); i < body.NamedChildCount(); i++ {
		c := body.NamedChild(i)
		switch c.Kind() {
		case "comment":
			continue
		case "pass_statement":
		case "expression_statement":
			if c.NamedChildCount() != 1 {
				return false
			}
			if k := c.NamedChild(0).Kind(); k != "ellipsis" && k != "string" {
				return false
			}
		case "raise_statement":
			if c.NamedChildCount() != 1 {
				return false
			}
			e := c.NamedChild(0)
			if e.Kind() == "call" {
				e = e.ChildByFieldName("function")
			}
			if e == nil || e.Kind() != "identifier" || e.Utf8Text(src) != "NotImplementedError" {
				return false
			}
		default:
			return false
		}
		stmts++
	}
	return stmts > 0
}

// decoratorName returns a decorator's expression without call arguments:
// "property", "value.setter", "app.route" for @app.route("/").
func decoratorName(dec *sitter.Node, src []byte) string {
	for i := uint(0); i < dec.NamedChildCount(); i++ {
		c := dec.NamedChild(i)
		if c.Kind() == "comment" {
			continue
		}
		if c.Kind() == "call" {
			if fn := c.ChildByFieldName("function"); fn != nil {
				c = fn
			}
		}
		return collapse(c.Utf8Text(src))
	}
	return ""
}

// collapse replaces every whitespace run with one space and trims the ends.
func collapse(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// tidyHeader removes the spaces collapse leaves inside brackets of text that
// was split over several lines (a def header, a multi-line list value).
func tidyHeader(s string) string {
	r := strings.NewReplacer("( ", "(", " )", ")", "[ ", "[", " ]", "]")
	return r.Replace(s)
}

// truncate shortens s to at most n bytes on a rune boundary, adding "...".
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := n
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "..."
}

// cleandoc dedents a docstring like Python's inspect.cleandoc: the first
// line is left-trimmed, the common indentation of the other lines is removed,
// and leading and trailing blank lines are dropped.
func cleandoc(s string) string {
	lines := strings.Split(strings.ReplaceAll(s, "\t", "        "), "\n")
	margin := -1
	for _, l := range lines[1:] {
		trimmed := strings.TrimLeft(l, " ")
		if trimmed == "" {
			continue
		}
		if ind := len(l) - len(trimmed); margin < 0 || ind < margin {
			margin = ind
		}
	}
	lines[0] = strings.TrimLeft(lines[0], " ")
	if margin > 0 {
		for i := 1; i < len(lines); i++ {
			if len(lines[i]) >= margin {
				lines[i] = lines[i][margin:]
			} else {
				lines[i] = strings.TrimLeft(lines[i], " ")
			}
		}
	}
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], " \r")
	}
	for len(lines) > 0 && lines[0] == "" {
		lines = lines[1:]
	}
	for len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return strings.Join(lines, "\n")
}
