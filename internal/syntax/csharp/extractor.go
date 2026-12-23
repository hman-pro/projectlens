package csharp

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"unicode"

	sitter "github.com/tree-sitter/go-tree-sitter"
	tscsharp "github.com/tree-sitter/tree-sitter-c-sharp/bindings/go"

	"github.com/hman-pro/projectlens/internal/parser"
	"github.com/hman-pro/projectlens/internal/syntax"
)

// Language is the language tag this extractor writes on symbols and files.
const Language = "csharp"

// Extractor walks tree-sitter C# syntax trees (research R3). It owns one
// tree-sitter parser, so it is not safe for concurrent use: create one per
// goroutine and Close it.
type Extractor struct {
	parser *sitter.Parser
}

var _ syntax.Extractor = (*Extractor)(nil)

// New returns an Extractor with its own tree-sitter parser.
func New() (*Extractor, error) {
	p := sitter.NewParser()
	if err := p.SetLanguage(sitter.NewLanguage(tscsharp.Language())); err != nil {
		p.Close()
		return nil, fmt.Errorf("csharp: set language: %w", err)
	}
	return &Extractor{parser: p}, nil
}

// Language returns "csharp".
func (e *Extractor) Language() string { return Language }

// Close frees the parser. tree-sitter v0.25 sets no finalizers, so this must
// be called; calling it again is a no-op.
func (e *Extractor) Close() {
	if e.parser != nil {
		e.parser.Close()
		e.parser = nil
	}
}

// Extract parses one C# file and returns its symbols and references. ERROR
// and MISSING subtrees are skipped (their siblings are kept) and counted in
// FileResult.ErrorNodes.
func (e *Extractor) Extract(fc syntax.FileContext, src []byte) (syntax.FileResult, error) {
	if e.parser == nil {
		return syntax.FileResult{}, errors.New("csharp: extractor is closed")
	}
	tree := e.parser.Parse(src, nil)
	if tree == nil {
		return syntax.FileResult{}, fmt.Errorf("csharp: parse %s: no tree", fc.RelPath)
	}
	defer tree.Close()

	w := &walker{
		src:     src,
		fc:      fc,
		seen:    make(map[string]int),
		partial: make(map[string]bool),
		g:       grammarIDs(),
	}
	root := tree.RootNode()
	w.walk(root, scope{manager: syntax.ScipManager(fc.Project), from: -1})

	res := syntax.FileResult{
		Path:          fc.RelPath,
		Language:      Language,
		Project:       fc.Project.Key,
		Package:       w.filePkg,
		Symbols:       w.symbols,
		Refs:          w.refs,
		Calls:         w.calls,
		Constructions: w.news,
		Assigns:       w.assigns,
		Locals:        w.locals,
		Fields:        w.fields,
		Constants:     w.constants,
		Returns:       w.returns,
	}
	if root.HasError() {
		res.ErrorNodes = countErrors(root)
	}
	return res, nil
}

// typeFrame is one enclosing type on the scope stack.
type typeFrame struct {
	name        string // simple name, for Receiver
	desc        string // SCIP descriptor, e.g. "Repo`1#"
	exported    bool
	isInterface bool
}

// scope is the walker's position: namespace, enclosing types and the index of
// the innermost enclosing symbol (the FromSymbol of references found here).
type scope struct {
	manager string // SCIP manager slot: project key or "." (syntax.ScipManager)
	ns      string
	types   []typeFrame
	from    int
	// tparams are the type parameter names of the enclosing types, method
	// and local function: a declared type naming one is untyped.
	tparams []string
	// inLambda marks the body of a lambda, anonymous method or local
	// function: its return and yield statements are its own, not sc.from's.
	inLambda bool
}

// withTypeParams returns s with the names of tp's type parameters added.
func (s scope) withTypeParams(w *walker, tp *sitter.Node) scope {
	if tp == nil {
		return s
	}
	names := append([]string(nil), s.tparams...)
	for i := uint(0); i < tp.NamedChildCount(); i++ {
		if c := tp.NamedChild(i); c != nil && c.Kind() == "type_parameter" {
			if id := firstNamedOfKind(c, "identifier"); id != nil {
				names = append(names, id.Utf8Text(w.src))
			}
		}
	}
	s.tparams = names
	return s
}

func (s scope) withType(f typeFrame) scope {
	types := make([]typeFrame, len(s.types), len(s.types)+1)
	copy(types, s.types)
	s.types = append(types, f)
	return s
}

func (s scope) receiver() string {
	names := make([]string, len(s.types))
	for i, t := range s.types {
		names[i] = t.name
	}
	return strings.Join(names, ".")
}

// scipPrefix is "csharp <manager> <ns or _> . <Outer#Inner#...>".
func (s scope) scipPrefix() string {
	ns := s.ns
	if ns == "" {
		ns = "_"
	}
	var b strings.Builder
	b.WriteString(Language + " " + s.manager + " " + ns + " . ")
	for _, t := range s.types {
		b.WriteString(t.desc)
	}
	return b.String()
}

func (s scope) enclosingExported() bool {
	for _, t := range s.types {
		if !t.exported {
			return false
		}
	}
	return true
}

func (s scope) inInterface() bool {
	return len(s.types) > 0 && s.types[len(s.types)-1].isInterface
}

type walker struct {
	src     []byte
	fc      syntax.FileContext
	filePkg string
	nsSeen  bool
	symbols []parser.Symbol
	refs    []syntax.Reference
	// Data-access facts (data-model.md § In-memory facts).
	calls     []syntax.Call
	news      []syntax.Call // object creations
	assigns   []syntax.Assign
	locals    []syntax.Local
	constants []syntax.Constant
	fields    []syntax.Field
	returns   []syntax.Return
	g         grammar
	seen      map[string]int  // Scip -> occurrences so far, for the [n] suffix
	partial   map[string]bool // Scips first declared as a partial type or member
}

var typeKinds = map[string]string{
	"class_declaration":         "class",
	"struct_declaration":        "struct",
	"record_declaration":        "record",
	"record_struct_declaration": "record",
	"interface_declaration":     "interface",
	"enum_declaration":          "enum",
}

func (w *walker) walk(n *sitter.Node, sc scope) {
	if n.IsError() || n.IsMissing() {
		return
	}
	switch kind := n.Kind(); kind {
	case "compilation_unit", "declaration_list":
		w.walkChildren(n, sc)
	case "file_scoped_namespace_declaration":
		// Handled by walkChildren, which applies the namespace to the
		// following siblings.
		w.walkChildren(n, sc)
	case "namespace_declaration":
		name := n.ChildByFieldName("name")
		if !usable(name) {
			return
		}
		sc.ns = w.enterNamespace(sc.ns, name)
		if body := n.ChildByFieldName("body"); body != nil {
			w.walk(body, sc)
		}
	case "using_directive":
		w.addImport(n, sc.ns != "")
	case "attribute_list":
		// Attribute arguments are constants (nameof, typeof); no references.
	case "class_declaration", "struct_declaration", "record_declaration",
		"record_struct_declaration", "interface_declaration", "enum_declaration":
		w.typeDecl(n, typeKinds[kind], sc)
	case "delegate_declaration":
		name := n.ChildByFieldName("name")
		if !usable(name) {
			return
		}
		desc := name.Utf8Text(w.src) + arity(typeParams(n)) + "#"
		w.addSymbol(n, sc, name.Utf8Text(w.src), "delegate", sc.scipPrefix()+desc, false)
	case "method_declaration":
		name := n.ChildByFieldName("name")
		if !usable(name) {
			return
		}
		desc := name.Utf8Text(w.src) + arity(typeParams(n)) + "(" + w.paramTypes(n) + ")."
		// A partial method's defining and implementing declarations share
		// one identifier; CanonicalizePartials keeps one as the definition.
		partial := hasModifier(n, w.src, "partial")
		idx := w.addSymbol(n, sc, name.Utf8Text(w.src), "method", sc.scipPrefix()+desc, partial)
		w.symbols[idx].Extension = w.isExtension(n)
		w.symbols[idx].ExplicitInterface = w.explicitInterface(n)
		sc.from = idx
		sc = sc.withTypeParams(w, typeParams(n))
		w.walkChildren(n, sc)
	case "constructor_declaration":
		name := n.ChildByFieldName("name")
		if !usable(name) || len(sc.types) == 0 {
			return
		}
		desc := ".ctor(" + w.paramTypes(n) + ")."
		idx := w.addSymbol(n, sc, name.Utf8Text(w.src), "constructor", sc.scipPrefix()+desc, false)
		sc.from = idx
		w.walkChildren(n, sc)
	case "property_declaration", "event_declaration":
		name := n.ChildByFieldName("name")
		if !usable(name) {
			return
		}
		symKind := "property"
		if kind == "event_declaration" {
			symKind = "event"
		}
		partial := hasModifier(n, w.src, "partial") // C# 13 partial property
		idx := w.addSymbol(n, sc, name.Utf8Text(w.src), symKind, sc.scipPrefix()+name.Utf8Text(w.src)+".", partial)
		w.symbols[idx].ExplicitInterface = w.explicitInterface(n)
		if v := n.ChildByFieldName("value"); v != nil && len(sc.types) > 0 {
			// `T P { get; set; } = v;` binds the property (T027).
			e := w.expr(v, 1)
			w.fields = append(w.fields, syntax.Field{FromSymbol: idx, Name: name.Utf8Text(w.src), Value: &e,
				Type: w.declType(n.ChildByFieldId(w.g.typ), sc), Line: int(v.StartPosition().Row) + 1})
		} else if t := w.declType(n.ChildByFieldId(w.g.typ), sc); t != "" && kind == "property_declaration" && len(sc.types) > 0 {
			// `T P { get; set; }`: the declaration types the property (spec 005).
			w.fields = append(w.fields, syntax.Field{FromSymbol: idx, Name: name.Utf8Text(w.src), Type: t,
				Line: int(name.StartPosition().Row) + 1})
		}
		sc.from = idx
		w.walkChildren(n, sc)
	case "field_declaration", "event_field_declaration":
		w.fieldDecl(n, sc)
	case "invocation_expression":
		w.addCall(n, sc)
		w.addCallFact(n, sc)
		w.walkChildren(n, sc)
	case "variable_declaration":
		// Locals (`var x = ...;`, `T x = ...;`, using and for declarations);
		// fieldDecl reads field declarations without coming here.
		w.localAssigns(n, sc) // binding facts: every run (T027)
		w.walkChildren(n, sc)
	case "assignment_expression":
		w.assignFact(n, sc)
		w.walkChildren(n, sc)
	case "prefix_unary_expression", "postfix_unary_expression":
		w.incrementFact(n, sc)
		w.walkChildren(n, sc)
	case "argument":
		if refModifier(n) {
			w.refWrite(argValue(n), sc)
		}
		w.walkChildren(n, sc)
	case "ref_expression":
		// `ref x` outside an argument (a ref local's initializer, a ref
		// return): x may be written through the reference.
		if n.NamedChildCount() > 0 {
			w.refWrite(n.NamedChild(0), sc)
		}
		w.walkChildren(n, sc)
	case "with_initializer":
		// `r with { X = v }` sets X of r's type, which is not written.
		if id := n.NamedChild(0); id != nil && id.Kind() == "identifier" {
			w.fields = append(w.fields, syntax.Field{FromSymbol: sc.from, Name: id.Utf8Text(w.src), Line: int(id.StartPosition().Row) + 1, Outside: true})
		}
		w.walkChildren(n, sc)
	case "implicit_object_creation_expression":
		w.targetNewFact(n, sc)
		w.walkChildren(n, sc)
	case "object_creation_expression":
		w.addConstruction(n, sc)
		w.constructionFact(n, sc)
		w.walkChildren(n, sc)
	case "parameter", "catch_declaration", "declaration_pattern", "declaration_expression", "from_clause":
		before := len(w.locals)
		w.local(n.ChildByFieldId(w.g.name), sc)
		if kind == "parameter" || kind == "catch_declaration" {
			w.typeSince(before, w.declType(n.ChildByFieldId(w.g.typ), sc))
		}
		if kind == "parameter" {
			w.paramFact(n, before)
		}
		w.walkChildren(n, sc)
	case "parameter_list":
		// The grammar inlines a `params T[] x` parameter into the list.
		if name := n.ChildByFieldId(w.g.name); name != nil && name.Kind() == "identifier" && n.ChildByFieldId(w.g.typ) != nil {
			before := len(w.locals)
			w.local(name, sc)
			w.typeSince(before, w.declType(n.ChildByFieldId(w.g.typ), sc))
			if len(w.locals) > before && declaresParams(n) {
				w.locals[before].Param, w.locals[before].Variadic = countKind(n, "parameter"), true
			}
		}
		w.walkChildren(n, sc)
	case "lambda_expression", "anonymous_method_expression":
		sc.inLambda = true
		w.walkChildren(n, sc)
	case "return_statement":
		w.returnFact(n, sc)
		w.walkChildren(n, sc)
	case "arrow_expression_clause":
		w.arrowReturn(n, sc)
		w.walkChildren(n, sc)
	case "constructor_initializer":
		w.initializerCall(n, sc)
		w.walkChildren(n, sc)
	case "local_function_statement":
		// Its name is a local of the member: it hides a method of that name.
		w.local(n.ChildByFieldName("name"), sc)
		lsc := sc.withTypeParams(w, typeParams(n))
		lsc.inLambda = true
		w.walkChildren(n, lsc)
	case "yield_statement":
		if sc.from >= 0 && !sc.inLambda {
			w.returns = append(w.returns, syntax.Return{FromSymbol: sc.from, Line: int(n.StartPosition().Row) + 1, Yield: true})
		}
		w.walkChildren(n, sc)
	case "implicit_parameter": // y => ...
		w.local(n, sc)
	case "foreach_statement":
		before := len(w.locals)
		w.local(n.ChildByFieldName("left"), sc)
		w.typeSince(before, w.declType(n.ChildByFieldId(w.g.typ), sc))
		w.walkChildren(n, sc)
	default:
		w.walkChildren(n, sc)
	}
}

// walkChildren walks n's children in order. A file-scoped namespace applies
// to every sibling after it.
func (w *walker) walkChildren(n *sitter.Node, sc scope) {
	for i := uint(0); i < n.ChildCount(); i++ {
		c := n.Child(i)
		if c == nil || !c.IsNamed() {
			continue
		}
		if c.Kind() == "file_scoped_namespace_declaration" && !c.IsError() {
			if name := c.ChildByFieldName("name"); usable(name) {
				sc.ns = w.enterNamespace(sc.ns, name)
			}
		}
		w.walk(c, sc)
	}
}

// enterNamespace returns the namespace nested in outer and records the
// file-level package (the first namespace declared in the file).
func (w *walker) enterNamespace(outer string, name *sitter.Node) string {
	ns := stripSpace(name.Utf8Text(w.src))
	if outer != "" {
		ns = outer + "." + ns
	}
	if !w.nsSeen {
		w.nsSeen = true
		w.filePkg = ns
	}
	return ns
}

func (w *walker) typeDecl(n *sitter.Node, kind string, sc scope) {
	name := n.ChildByFieldName("name")
	if !usable(name) {
		return
	}
	simple := name.Utf8Text(w.src)
	desc := simple + arity(typeParams(n)) + "#"
	partial := hasModifier(n, w.src, "partial")
	idx := w.addSymbol(n, sc, simple, kind, sc.scipPrefix()+desc, partial)

	inner := sc.withType(typeFrame{
		name:        simple,
		desc:        desc,
		exported:    w.symbols[idx].Exported,
		isInterface: kind == "interface",
	})
	inner.from = idx
	inner = inner.withTypeParams(w, typeParams(n))

	for i := uint(0); i < n.ChildCount(); i++ {
		c := n.Child(i)
		if c == nil || c.IsError() || c.IsMissing() || !c.IsNamed() {
			continue
		}
		switch c.Kind() {
		case "base_list":
			w.addBases(c, idx)
		case "declaration_list":
			w.walk(c, inner)
		case "enum_member_declaration_list", "attribute_list", "modifier", "identifier",
			"type_parameter_list", "type_parameter_constraints_clause":
			// Enum members are not symbols; the rest hold no declarations.
		default:
			// Record primary-constructor parameters, preprocessor wrappers.
			w.walk(c, inner)
		}
	}
}

func (w *walker) fieldDecl(n *sitter.Node, sc scope) {
	var decl *sitter.Node
	for i := uint(0); i < n.NamedChildCount(); i++ {
		if c := n.NamedChild(i); c != nil && c.Kind() == "variable_declaration" {
			decl = c
			break
		}
	}
	if decl == nil || decl.IsError() {
		return
	}
	typ := decl.ChildByFieldName("type")
	kind := "field"
	if n.Kind() == "event_field_declaration" {
		kind = "event"
	}
	constant := len(sc.types) > 0 && !sc.inInterface() && typ != nil && isStringType(typ.Utf8Text(w.src)) &&
		(hasModifier(n, w.src, "const") || (hasModifier(n, w.src, "static") && hasModifier(n, w.src, "readonly")))
	// Header: modifiers and type as written, before the declarators.
	header := ""
	if typ != nil {
		header = string(w.src[headerStart(n):typ.EndByte()])
	}
	for i := uint(0); i < decl.NamedChildCount(); i++ {
		d := decl.NamedChild(i)
		if d == nil || d.Kind() != "variable_declarator" || d.IsError() || d.IsMissing() {
			continue
		}
		name := d.ChildByFieldName("name")
		if !usable(name) {
			continue
		}
		simple := name.Utf8Text(w.src)
		idx := w.addSymbol(n, sc, simple, kind, sc.scipPrefix()+simple+".", false)
		w.symbols[idx].Signature = collapseSpace(header + " " + simple)
		if constant {
			w.addConstant(sc, simple, d)
		}
		if v := w.declaratorValue(d); v != nil && len(sc.types) > 0 {
			e := w.expr(v, 1)
			w.fields = append(w.fields, syntax.Field{FromSymbol: idx, Name: simple, Value: &e, Type: w.declType(typ, sc), Line: int(d.StartPosition().Row) + 1})
		} else if t := w.declType(typ, sc); t != "" && kind == "field" && len(sc.types) > 0 {
			// `T x;`: the declaration types the field (spec 005).
			w.fields = append(w.fields, syntax.Field{FromSymbol: idx, Name: simple, Type: t, Line: int(d.StartPosition().Row) + 1})
		}
		dsc := sc
		dsc.from = idx
		w.walkChildren(d, dsc) // initializer
	}
}

// addSymbol appends a symbol for declaration n and returns its index. Signature
// is the header up to the body; fieldDecl overrides it per declarator.
func (w *walker) addSymbol(n *sitter.Node, sc scope, name, kind, scip string, partial bool) int {
	// [n] suffix for in-file collisions, except between partial type parts,
	// which share the canonical identifier by design.
	if count := w.seen[scip]; count > 0 && !(partial && w.partial[scip]) {
		w.seen[scip] = count + 1
		scip += "[" + strconv.Itoa(count+1) + "]"
	} else {
		w.seen[scip] = count + 1
		if partial && count == 0 {
			w.partial[scip] = true
		}
	}

	sym := parser.Symbol{
		Name:       name,
		Kind:       kind,
		Package:    sc.ns,
		Receiver:   sc.receiver(),
		Signature:  w.signature(n),
		DocComment: w.docComment(n),
		Body:       n.Utf8Text(w.src),
		LineStart:  int(n.StartPosition().Row) + 1,
		LineEnd:    int(n.EndPosition().Row) + 1,
		FilePath:   w.fc.RelPath,
		Language:   Language,
		Exported:   w.isPublic(n, sc) && sc.enclosingExported(),
		Scip:       scip,
		Roles:      1,
		Project:    w.fc.Project.Key,
		Partial:    partial,
		Abstract:   w.isAbstract(n, sc, kind),
	}
	w.symbols = append(w.symbols, sym)
	return len(w.symbols) - 1
}

// isAbstract reports a method, property or event with no body to dispatch to:
// the abstract modifier, or an interface member without a default body
// (spec 005 R6).
func (w *walker) isAbstract(n *sitter.Node, sc scope, kind string) bool {
	if kind != "method" && kind != "property" && kind != "event" {
		return false
	}
	if hasModifier(n, w.src, "abstract") {
		return true
	}
	return sc.inInterface() && !hasBody(n)
}

// explicitInterface is the simple name of the interface member n implements
// explicitly (`void Ns.IStore<T>.Save()` gives "IStore"), or "".
func (w *walker) explicitInterface(n *sitter.Node) string {
	spec := firstNamedOfKind(n, "explicit_interface_specifier")
	if spec == nil || spec.NamedChildCount() == 0 {
		return ""
	}
	name, _, _ := w.typeName(spec.NamedChild(0))
	return name
}

// isExtension reports an extension method: static, its first parameter
// carrying the `this` modifier.
func (w *walker) isExtension(n *sitter.Node) bool {
	if !hasModifier(n, w.src, "static") {
		return false
	}
	list := n.ChildByFieldName("parameters")
	if list == nil {
		return false
	}
	first := list.NamedChild(0)
	return first != nil && first.Kind() == "parameter" && hasModifier(first, w.src, "this")
}

// hasBody reports a block or expression body on a member or on one of its
// accessors.
func hasBody(n *sitter.Node) bool {
	for i := uint(0); i < n.NamedChildCount(); i++ {
		c := n.NamedChild(i)
		switch c.Kind() {
		case "block", "arrow_expression_clause":
			return true
		case "accessor_list":
			if hasBody(c) {
				return true
			}
		case "accessor_declaration":
			if hasBody(c) {
				return true
			}
		}
	}
	return false
}

// isPublic applies the C# access rule: an explicit `public`, or no access
// modifier at all on an interface member (implicitly public).
func (w *walker) isPublic(n *sitter.Node, sc scope) bool {
	access := false
	for i := uint(0); i < n.NamedChildCount(); i++ {
		c := n.NamedChild(i)
		if c == nil || c.Kind() != "modifier" {
			continue
		}
		switch c.Utf8Text(w.src) {
		case "public":
			return true
		case "private", "protected", "internal":
			access = true
		}
	}
	return !access && sc.inInterface()
}

// bodyFields and bodyKinds mark where a declaration's header ends.
var (
	bodyFields = map[string]bool{"body": true, "accessors": true, "value": true}
	bodyKinds  = map[string]bool{
		"declaration_list": true, "block": true, "arrow_expression_clause": true,
		"accessor_list": true, "enum_member_declaration_list": true,
	}
)

// signature is the declaration header as written, from the first modifier
// (attributes excluded) up to but excluding the body, `=>` or trailing `;`,
// with whitespace runs collapsed.
func (w *walker) signature(n *sitter.Node) string {
	start := headerStart(n)
	end := n.EndByte()
	for i := uint(0); i < n.ChildCount(); i++ {
		c := n.Child(i)
		if c == nil {
			continue
		}
		if bodyFields[n.FieldNameForChild(uint32(i))] || bodyKinds[c.Kind()] {
			end = c.StartByte()
			break
		}
	}
	if end < start {
		end = start
	}
	text := strings.TrimRight(string(w.src[start:end]), " \t\r\n;")
	return collapseSpace(text)
}

// headerStart is the byte offset of n's first child that is not an attribute
// list or comment.
func headerStart(n *sitter.Node) uint {
	for i := uint(0); i < n.ChildCount(); i++ {
		c := n.Child(i)
		if c == nil {
			continue
		}
		if k := c.Kind(); k != "attribute_list" && k != "comment" {
			return c.StartByte()
		}
	}
	return n.StartByte()
}

// docComment collects the contiguous `///` lines directly above n.
func (w *walker) docComment(n *sitter.Node) string {
	var lines []string
	wantRow := n.StartPosition().Row
	for p := n.PrevSibling(); p != nil; p = p.PrevSibling() {
		if p.Kind() != "comment" || p.EndPosition().Row+1 != wantRow {
			break
		}
		text := p.Utf8Text(w.src)
		if !strings.HasPrefix(text, "///") {
			break
		}
		text = strings.TrimPrefix(text, "///")
		text = strings.TrimPrefix(text, " ")
		lines = append(lines, strings.TrimRight(text, " \t\r"))
		wantRow = p.StartPosition().Row
	}
	for i, j := 0, len(lines)-1; i < j; i, j = i+1, j-1 {
		lines[i], lines[j] = lines[j], lines[i]
	}
	return strings.Join(lines, "\n")
}

// paramTypes renders a declaration's parameter types for its SCIP descriptor:
// each type as written with all whitespace removed, comma-separated.
// Parameter modifiers (ref, out, in, params, this, scoped) and names are
// dropped; overloads that differ only by ref-kind then fall back to the [n]
// collision suffix.
func (w *walker) paramTypes(n *sitter.Node) string {
	list := n.ChildByFieldName("parameters")
	if list == nil {
		return ""
	}
	var types []string
	for i := uint(0); i < list.ChildCount(); i++ {
		c := list.Child(i)
		if c == nil || c.IsError() || c.IsMissing() || !c.IsNamed() {
			continue
		}
		switch {
		case c.Kind() == "parameter":
			if t := c.ChildByFieldName("type"); t != nil {
				types = append(types, stripSpace(t.Utf8Text(w.src)))
			}
		case list.FieldNameForChild(uint32(i)) == "type":
			// A `params T[] x` parameter: its type and name sit directly in
			// the parameter list.
			types = append(types, stripSpace(c.Utf8Text(w.src)))
		}
	}
	return strings.Join(types, ",")
}

// typeParams returns the type_parameter_list child of n, or nil.
func typeParams(n *sitter.Node) *sitter.Node {
	if tp := n.ChildByFieldName("type_parameters"); tp != nil {
		return tp
	}
	for i := uint(0); i < n.NamedChildCount(); i++ {
		if c := n.NamedChild(i); c != nil && c.Kind() == "type_parameter_list" {
			return c
		}
	}
	return nil
}

// arity renders the generic arity suffix ("`2"), or "" for none.
func arity(tp *sitter.Node) string {
	if tp == nil {
		return ""
	}
	count := 0
	for i := uint(0); i < tp.NamedChildCount(); i++ {
		if c := tp.NamedChild(i); c != nil && c.Kind() == "type_parameter" {
			count++
		}
	}
	if count == 0 {
		return ""
	}
	return "`" + strconv.Itoa(count)
}

func hasModifier(n *sitter.Node, src []byte, mod string) bool {
	for i := uint(0); i < n.NamedChildCount(); i++ {
		c := n.NamedChild(i)
		if c != nil && c.Kind() == "modifier" && c.Utf8Text(src) == mod {
			return true
		}
	}
	return false
}

// addImport records a using directive: `using A.B;`, `using X = A.B;`,
// `using static A.B.C;` and `global using A.B;`.
func (w *walker) addImport(n *sitter.Node, nested bool) {
	alias := n.ChildByFieldName("name")
	var target *sitter.Node
	for i := uint(0); i < n.NamedChildCount(); i++ {
		c := n.NamedChild(i)
		if c == nil || c.IsError() || c.IsMissing() {
			continue
		}
		if alias != nil && c.StartByte() == alias.StartByte() && c.EndByte() == alias.EndByte() {
			continue
		}
		target = c
	}
	if target == nil {
		return
	}
	ref := syntax.Reference{
		Kind:       syntax.RefImport,
		FromSymbol: -1,
		Imported:   stripSpace(target.Utf8Text(w.src)),
		Nested:     nested,
		Line:       int(n.StartPosition().Row) + 1,
	}
	if alias != nil {
		ref.Name = alias.Utf8Text(w.src)
	}
	for i := uint(0); i < n.ChildCount(); i++ { // `global` and `static` are anonymous tokens
		if c := n.Child(i); c != nil && !c.IsNamed() {
			switch c.Kind() {
			case "global":
				ref.Global = true
			case "static":
				ref.Static = true
			}
		}
	}
	w.refs = append(w.refs, ref)
}

// addBases records one base reference per base-list entry of a type.
func (w *walker) addBases(list *sitter.Node, from int) {
	for i := uint(0); i < list.NamedChildCount(); i++ {
		c := list.NamedChild(i)
		if c == nil || c.IsError() || c.IsMissing() {
			continue
		}
		if c.Kind() == "primary_constructor_base_type" {
			c = c.ChildByFieldName("type")
			if c == nil {
				continue
			}
		}
		name, qual, ok := w.typeName(c)
		if !ok {
			continue // predefined types (enum underlying type), tuples, ...
		}
		w.refs = append(w.refs, syntax.Reference{
			Kind:       syntax.RefBase,
			FromSymbol: from,
			Name:       name,
			Qualifier:  qual,
			Line:       int(c.StartPosition().Row) + 1,
		})
	}
}

// declaredType is a local declaration's type t as Assign.Type records it
// (the target-typed `new()` hint): dotted, generic arguments dropped; "" for
// a predefined, array, nullable or tuple type and for `var`.
func (w *walker) declaredType(t *sitter.Node) string {
	if t == nil || t.HasError() {
		return ""
	}
	name, qual, ok := w.typeName(t)
	if !ok {
		return ""
	}
	if qual != "" {
		return qual + "." + name
	}
	return name
}

// declType is a declaration's type t as Local.Type and Field.Type record it
// (spec 005 research R1): dotted, generic arguments dropped, `global::`
// dropped, `T?` as T, predefined types as written, arrays System.Array,
// tuples System.ValueTuple. "" for `var`, object, dynamic, a type parameter
// in sc and anything unnameable.
func (w *walker) declType(t *sitter.Node, sc scope) string {
	if t == nil || t.HasError() || t.IsMissing() {
		return ""
	}
	switch t.Kind() {
	case "nullable_type", "ref_type", "scoped_type":
		if inner := t.ChildByFieldName("type"); inner != nil {
			return w.declType(inner, sc)
		}
		if n := t.NamedChildCount(); n > 0 {
			return w.declType(t.NamedChild(n-1), sc)
		}
		return ""
	case "array_type":
		return "System.Array"
	case "tuple_type":
		return "System.ValueTuple"
	case "predefined_type":
		if text := t.Utf8Text(w.src); text != "object" && text != "void" {
			return text
		}
		return ""
	case "implicit_type":
		return ""
	}
	name, qual, ok := w.typeName(t)
	if !ok {
		return ""
	}
	if t.Kind() == "alias_qualified_name" && qual == "global" {
		qual = ""
	}
	qual = strings.TrimPrefix(qual, "global::")
	if qual == "" {
		if name == "dynamic" || name == "var" {
			return ""
		}
		for _, p := range sc.tparams {
			if p == name {
				return ""
			}
		}
		return name
	}
	return qual + "." + name
}

// typeName splits a named type into its simple name (generic arguments
// stripped) and qualifier: `A.B.Base<T>` gives ("Base", "A.B").
func (w *walker) typeName(n *sitter.Node) (name, qualifier string, ok bool) {
	switch n.Kind() {
	case "identifier":
		return n.Utf8Text(w.src), "", true
	case "generic_name":
		if id := firstNamedOfKind(n, "identifier"); id != nil {
			return id.Utf8Text(w.src), "", true
		}
	case "qualified_name":
		nameNode := n.ChildByFieldName("name")
		qualNode := n.ChildByFieldName("qualifier")
		if nameNode == nil {
			return "", "", false
		}
		simple, _, ok := w.typeName(nameNode)
		if !ok {
			return "", "", false
		}
		if qualNode != nil {
			qualifier = stripSpace(qualNode.Utf8Text(w.src))
		}
		return simple, qualifier, true
	case "alias_qualified_name":
		if nameNode := n.ChildByFieldName("name"); nameNode != nil {
			simple, _, ok := w.typeName(nameNode)
			if q := n.ChildByFieldName("alias"); q != nil {
				qualifier = q.Utf8Text(w.src)
			}
			return simple, qualifier, ok
		}
	}
	return "", "", false
}

// addCall records an invocation: Foo(), this.Foo(), base.Foo(), x.Foo(),
// this.x.Foo(), Type.Foo(), x?.Foo() and Foo<T>(). The qualifier is `this`,
// `base`, a simple identifier or predefined type name, `this.<name>` (spec
// 005 FR-012: the field or property x), or "" for anything more complex.
func (w *walker) addCall(n *sitter.Node, sc scope) {
	fn := n.ChildByFieldName("function")
	if fn == nil || fn.IsError() || fn.IsMissing() {
		return
	}
	var nameNode, qualNode *sitter.Node
	switch fn.Kind() {
	case "identifier", "generic_name":
		nameNode = fn
	case "member_access_expression":
		nameNode = fn.ChildByFieldName("name")
		qualNode = fn.ChildByFieldName("expression")
	case "conditional_access_expression":
		qualNode = fn.ChildByFieldName("condition")
		if mb := firstNamedOfKind(fn, "member_binding_expression"); mb != nil {
			nameNode = mb.ChildByFieldName("name")
		}
	}
	if nameNode == nil {
		return
	}
	name, _, ok := w.typeName(nameNode)
	if !ok {
		return
	}
	qual := w.qualifier(qualNode)
	if name == "nameof" && qualNode == nil {
		return // compile-time operator, not a call
	}
	w.refs = append(w.refs, syntax.Reference{
		Kind:       syntax.RefCall,
		FromSymbol: sc.from,
		Name:       name,
		Qualifier:  qual,
		Line:       int(nameNode.StartPosition().Row) + 1,
	})
}

func (w *walker) qualifier(q *sitter.Node) string {
	if q == nil {
		return ""
	}
	if q.Kind() == "member_access_expression" {
		// this.x: a member of the enclosing type, typed like the bare x.
		name := q.ChildByFieldName("name")
		if name != nil && name.Kind() == "identifier" && w.qualifier(q.ChildByFieldName("expression")) == "this" {
			return "this." + name.Utf8Text(w.src)
		}
		return ""
	}
	switch q.Kind() {
	case "this", "base", "identifier", "predefined_type":
		return q.Utf8Text(w.src)
	case "this_expression":
		return "this"
	case "base_expression":
		return "base"
	}
	// `this` and `base` are anonymous tokens in this grammar.
	if !q.IsNamed() {
		switch t := q.Utf8Text(w.src); t {
		case "this", "base":
			return t
		}
	}
	return ""
}

// addConstruction records `new T(...)` as a constructor reference.
func (w *walker) addConstruction(n *sitter.Node, sc scope) {
	t := n.ChildByFieldName("type")
	if t == nil || t.IsError() || t.IsMissing() {
		return
	}
	name, qual, ok := w.typeName(t)
	if !ok {
		return
	}
	w.refs = append(w.refs, syntax.Reference{
		Kind:          syntax.RefCall,
		FromSymbol:    sc.from,
		Name:          name,
		Qualifier:     qual,
		IsConstructor: true,
		Line:          int(t.StartPosition().Row) + 1,
	})
}

// --- data-access facts (data-model.md § In-memory facts) ---

// grammar holds the field and node-kind ids the fact code compares against.
// Ids avoid the C string ChildByFieldName allocates and the Go string Kind
// allocates on every call, which matter on a walk over every call site.
type grammar struct {
	// fields
	function, arguments, expression, name, condition, subscript, left, right, operator, typ, qualifier,
	consequence, alternative uint16
	// node kinds
	kIdentifier, kPredefinedType, kThis, kThisNamed, kBase, kBaseNamed, kGenericName,
	kMemberAccess, kConditionalAccess, kMemberBinding, kElementBinding, kInvocation,
	kElementAccess, kStringLiteral, kVerbatimString, kAwait, kParenthesized, kArgument,
	kVariableDeclarator, kEquals, kObjectCreation, kImplicitObjectCreation, kQualifiedName,
	kConditional, kNull, kInitializer, kAssignment, kRawString, kInterpolated, kBinary uint16
	// literals: the kinds of a literal value (syntax.ExprLiteral)
	literals map[uint16]bool
}

// grammarIDs are constants of the C# grammar, looked up once.
var grammarIDs = sync.OnceValue(func() grammar {
	l := sitter.NewLanguage(tscsharp.Language())
	f := l.FieldIdForName
	k := func(kind string) uint16 { return l.IdForNodeKind(kind, true) }
	return grammar{
		function: f("function"), arguments: f("arguments"), expression: f("expression"), name: f("name"),
		condition: f("condition"), subscript: f("subscript"), left: f("left"), right: f("right"), operator: f("operator"),
		typ: f("type"), qualifier: f("qualifier"), consequence: f("consequence"), alternative: f("alternative"),
		kIdentifier: k("identifier"), kPredefinedType: k("predefined_type"),
		kThis: l.IdForNodeKind("this", false), kThisNamed: k("this"),
		kBase: l.IdForNodeKind("base", false), kBaseNamed: k("base"),
		kGenericName: k("generic_name"), kMemberAccess: k("member_access_expression"),
		kConditionalAccess: k("conditional_access_expression"), kMemberBinding: k("member_binding_expression"),
		kElementBinding: k("element_binding_expression"), kInvocation: k("invocation_expression"),
		kElementAccess: k("element_access_expression"), kStringLiteral: k("string_literal"),
		kVerbatimString: k("verbatim_string_literal"), kAwait: k("await_expression"),
		kParenthesized: k("parenthesized_expression"), kArgument: k("argument"),
		kVariableDeclarator: k("variable_declarator"), kEquals: l.IdForNodeKind("=", false),
		kObjectCreation: k("object_creation_expression"), kQualifiedName: k("qualified_name"),
		kImplicitObjectCreation: k("implicit_object_creation_expression"),
		kConditional:            k("conditional_expression"), kNull: k("null_literal"),
		literals: kindSet(k, "integer_literal", "real_literal", "boolean_literal", "character_literal",
			"collection_expression", "array_creation_expression", "implicit_array_creation_expression",
			"stackalloc_expression", "implicit_stackalloc_expression"),
		kInitializer: k("initializer_expression"), kAssignment: k("assignment_expression"),
		kRawString: k("raw_string_literal"), kInterpolated: k("interpolated_string_expression"),
		kBinary: k("binary_expression"),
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

// addCallFact records invocation n as a Call fact.
func (w *walker) addCallFact(n *sitter.Node, sc scope) {
	e, name := w.callExpr(n, 1)
	if name == nil {
		name = n
	}
	w.calls = append(w.calls, syntax.Call{
		FromSymbol: sc.from,
		Expr:       e,
		Line:       int(name.StartPosition().Row) + 1,
		ArgPos:     w.argPositions(n.ChildByFieldId(w.g.arguments)),
	})
}

// constructionFact records object creation n as a construction fact, on
// the line of its type name (the constructor reference's).
func (w *walker) constructionFact(n *sitter.Node, sc scope) {
	t := n.ChildByFieldId(w.g.typ)
	e := w.expr(n, 1)
	if t == nil || e.Kind != syntax.ExprCall || !e.New {
		return
	}
	w.news = append(w.news, syntax.Call{
		FromSymbol: sc.from,
		Expr:       e,
		Line:       int(t.StartPosition().Row) + 1,
		ArgPos:     w.argPositions(n.ChildByFieldId(w.g.arguments)),
	})
}

// targetNewFact records target-typed creation n (`new(a)`) as a
// construction fact with the type its context declares.
func (w *walker) targetNewFact(n *sitter.Node, sc scope) {
	e := w.expr(n, 1)
	if e.Kind != syntax.ExprCall || !e.New {
		return
	}
	var args *sitter.Node
	for i := uint(0); i < n.NamedChildCount(); i++ {
		if c := n.NamedChild(i); c != nil && c.Kind() == "argument_list" {
			args = c
		}
	}
	w.news = append(w.news, syntax.Call{
		FromSymbol: sc.from,
		Expr:       e,
		Line:       int(n.StartPosition().Row) + 1,
		ArgPos:     w.argPositions(args),
		Type:       w.targetType(n),
	})
}

// targetType is the type the context of target-typed creation n declares:
// a typed variable or field it initializes, a property it initializes, or
// the return type of the member it is returned from (a return statement
// or `=>` body of a method, local function, property or indexer; "" in a
// lambda or an async member, whose return type is not the value's).
func (w *walker) targetType(n *sitter.Node) string {
	p := n.Parent()
	for p != nil && p.Kind() == "parenthesized_expression" {
		n, p = p, p.Parent()
	}
	if p == nil {
		return ""
	}
	switch p.Kind() {
	case "variable_declarator":
		if d := p.Parent(); d != nil && d.Kind() == "variable_declaration" {
			return w.declaredType(d.ChildByFieldName("type"))
		}
	case "property_declaration":
		if v := p.ChildByFieldName("value"); v != nil && v.Id() == n.Id() {
			return w.declaredType(p.ChildByFieldName("type"))
		}
	case "return_statement", "arrow_expression_clause":
		for m := p.Parent(); m != nil; m = m.Parent() {
			switch m.Kind() {
			case "lambda_expression", "anonymous_method_expression":
				return ""
			case "method_declaration":
				if hasModifier(m, w.src, "async") {
					return ""
				}
				return w.declaredType(m.ChildByFieldName("returns"))
			case "local_function_statement":
				if hasModifier(m, w.src, "async") {
					return ""
				}
				return w.declaredType(m.ChildByFieldName("type"))
			case "property_declaration", "indexer_declaration":
				return w.declaredType(m.ChildByFieldName("type"))
			case "accessor_declaration":
				if name := m.ChildByFieldName("name"); name == nil || name.Utf8Text(w.src) != "get" {
					return ""
				}
			case "constructor_declaration", "destructor_declaration", "operator_declaration",
				"conversion_operator_declaration", "class_declaration", "struct_declaration", "record_declaration":
				return ""
			}
		}
	}
	return ""
}

// initializerCall records `: base(a)` and `: this(a)` of a constructor as a
// Call named "base" or "this".
func (w *walker) initializerCall(n *sitter.Node, sc scope) {
	var kw *sitter.Node
	for i := uint(0); i < n.ChildCount(); i++ {
		if c := n.Child(i); c != nil && !c.IsNamed() && (c.Kind() == "base" || c.Kind() == "this") {
			kw = c
			break
		}
	}
	list := firstNamedOfKind(n, "argument_list")
	if kw == nil || list == nil || sc.from < 0 {
		return
	}
	w.calls = append(w.calls, syntax.Call{
		FromSymbol: sc.from,
		Expr:       syntax.Expr{Kind: syntax.ExprCall, Text: kw.Kind(), Args: w.args(list, 2)},
		Line:       int(kw.StartPosition().Row) + 1,
		ArgPos:     w.argPositions(list),
	})
}

// returnFact records `return v;` in a member; a bare `return;` is a null
// value. A return in a lambda is the lambda's, not recorded.
func (w *walker) returnFact(n *sitter.Node, sc scope) {
	if sc.from < 0 || sc.inLambda {
		return
	}
	v := syntax.Expr{Kind: syntax.ExprNull}
	for i := uint(0); i < n.NamedChildCount(); i++ {
		if c := n.NamedChild(i); c.Kind() != "comment" {
			v = w.expr(c, 1)
			break
		}
	}
	w.returns = append(w.returns, syntax.Return{FromSymbol: sc.from, Value: v, Line: int(n.StartPosition().Row) + 1})
}

// arrowReturn records the `=> v` body of a method, property or property
// getter as a Return of v.
func (w *walker) arrowReturn(n *sitter.Node, sc scope) {
	if sc.from < 0 || sc.inLambda || n.NamedChildCount() == 0 {
		return
	}
	p := n.Parent()
	if p == nil {
		return
	}
	switch p.Kind() {
	case "method_declaration", "property_declaration":
	case "accessor_declaration":
		if !getAccessor(p) {
			return
		}
	default:
		return
	}
	v := n.NamedChild(0)
	w.returns = append(w.returns, syntax.Return{FromSymbol: sc.from, Value: w.expr(v, 1), Line: int(v.StartPosition().Row) + 1})
}

// getAccessor reports whether accessor n is a `get`, after any attributes
// and modifiers.
func getAccessor(n *sitter.Node) bool {
	for i := uint(0); i < n.ChildCount(); i++ {
		if c := n.Child(i); !c.IsNamed() && c.Kind() == "get" {
			return true
		}
	}
	return false
}

// paramFact fills the position, default and variadic flag of the parameter
// Local recorded at index before (if any) for parameter n. Only the
// parameters of a method, constructor or type (primary constructor) have a
// position: those of lambdas and local functions have none, since their
// Locals are the enclosing member's.
func (w *walker) paramFact(n *sitter.Node, before int) {
	if len(w.locals) == before {
		return
	}
	l := &w.locals[before]
	list := n.Parent()
	if list == nil || list.Kind() != "parameter_list" {
		return
	}
	owner := list.Parent()
	if owner == nil {
		return
	}
	switch owner.Kind() {
	case "method_declaration", "constructor_declaration", "class_declaration", "struct_declaration",
		"record_declaration", "record_struct_declaration":
	default:
		return
	}
	l.Param = paramIndex(list, n)
	seenEq := false
	for i := uint(0); i < n.ChildCount(); i++ {
		c := n.Child(i)
		if !c.IsNamed() {
			seenEq = seenEq || c.KindId() == w.g.kEquals
			continue
		}
		if seenEq {
			d := w.expr(c, 1)
			l.Default = &d
			break
		}
	}
}

// paramIndex is the 0-based position of parameter n among the parameters of
// list.
func paramIndex(list, n *sitter.Node) int {
	pos := 0
	for i := uint(0); i < list.NamedChildCount(); i++ {
		x := list.NamedChild(i)
		if x.StartByte() == n.StartByte() {
			return pos
		}
		if x.Kind() == "parameter" {
			pos++
		}
	}
	return -1
}

// countKind is the number of named children of n of the given kind.
func countKind(n *sitter.Node, kind string) int {
	count := 0
	for i := uint(0); i < n.NamedChildCount(); i++ {
		if n.NamedChild(i).Kind() == kind {
			count++
		}
	}
	return count
}

// declaresParams reports whether parameter list n is a method's or
// constructor's (the only lists whose parameters have positions).
func declaresParams(n *sitter.Node) bool {
	p := n.Parent()
	if p == nil {
		return false
	}
	switch p.Kind() {
	case "method_declaration", "constructor_declaration":
		return true
	}
	return false
}

// localAssigns records each `x = <expr>` declarator of a local declaration,
// with the declared type of a typed declaration (`T x = ...`).
func (w *walker) localAssigns(n *sitter.Node, sc scope) {
	typ := w.declaredType(n.ChildByFieldId(w.g.typ))
	declared := w.declType(n.ChildByFieldId(w.g.typ), sc)
	for i := uint(0); i < n.NamedChildCount(); i++ {
		d := n.NamedChild(i)
		if d.KindId() != w.g.kVariableDeclarator || d.HasError() {
			continue
		}
		name := w.ident(d.ChildByFieldId(w.g.name))
		if name != "" {
			before := len(w.locals)
			w.declare(d.ChildByFieldId(w.g.name), sc) // T x; var x = ...;
			w.typeSince(before, declared)
		} else if d.NamedChildCount() > 0 {
			w.local(d.NamedChild(0), sc) // var (a, b) = ...;
		}
		value := w.declaratorValue(d)
		if name == "" || value == nil {
			continue
		}
		w.assigns = append(w.assigns, syntax.Assign{
			FromSymbol: sc.from,
			Target:     name,
			Value:      w.expr(value, 1),
			Line:       int(d.StartPosition().Row) + 1,
			Type:       typ,
		})
	}
}

// local records the names a declaration, parameter, loop, catch or pattern
// binding n binds inside function sc.from as Local facts: they shadow
// fields and properties (an assignment may set a field: no local). A
// binding outside a function is no local.
func (w *walker) local(n *sitter.Node, sc scope) {
	if sc.from < 0 || n == nil || n.IsMissing() {
		return
	}
	switch n.Kind() {
	case "identifier", "implicit_parameter":
		w.locals = append(w.locals, syntax.Local{FromSymbol: sc.from, Name: n.Utf8Text(w.src), Line: int(n.StartPosition().Row) + 1, Param: -1})
	case "tuple_pattern", "parenthesized_variable_designation", "single_variable_designation":
		for i := uint(0); i < n.NamedChildCount(); i++ {
			w.local(n.NamedChild(i), sc)
		}
	}
}

// refModifier reports whether argument n is passed `out` or `ref`.
func refModifier(n *sitter.Node) bool {
	for i := uint(0); i < n.ChildCount(); i++ {
		if c := n.Child(i); !c.IsNamed() && (c.Kind() == "out" || c.Kind() == "ref") {
			return true
		}
	}
	return false
}

// argValue is the value expression of argument n (after a `name:`).
func argValue(n *sitter.Node) *sitter.Node {
	if c := n.NamedChildCount(); c > 0 {
		return n.NamedChild(c - 1)
	}
	return nil
}

// refWrite records a write of no recorded value (spec 011) to target n of
// an out/ref argument or a deconstruction: a Ref Local for a simple name
// (a local or a field), a Ref Field for `this.x`, an Outside Ref Field for
// another object's member; tuple targets recursively. Declarations (`out
// var x`, `(var x, y)`) are Locals already.
func (w *walker) refWrite(n *sitter.Node, sc scope) {
	if n == nil || n.IsMissing() {
		return
	}
	line := int(n.StartPosition().Row) + 1
	switch {
	case n.KindId() == w.g.kIdentifier:
		if sc.from >= 0 {
			w.locals = append(w.locals, syntax.Local{FromSymbol: sc.from, Name: n.Utf8Text(w.src), Line: line, Param: -1, Ref: true})
		}
	case n.KindId() == w.g.kMemberAccess:
		name := w.simpleName(n.ChildByFieldId(w.g.name))
		if name == "" {
			return
		}
		obj := n.ChildByFieldId(w.g.expression)
		outside := sc.from < 0 || obj == nil || (obj.KindId() != w.g.kThis && obj.KindId() != w.g.kThisNamed)
		w.fields = append(w.fields, syntax.Field{FromSymbol: sc.from, Name: name, Line: line, Outside: outside, Ref: true})
	case n.Kind() == "tuple_expression":
		for i := uint(0); i < n.NamedChildCount(); i++ {
			if a := n.NamedChild(i); a.KindId() == w.g.kArgument {
				w.refWrite(argValue(a), sc)
			}
		}
	}
}

// thisFieldFact records `this.x = v` in a member as a Field (T027), and an
// assignment through another object (`x.f = v`, `this.a.f = v`) as an
// Outside field; aug marks a compound operator.
func (w *walker) thisFieldFact(left, right *sitter.Node, aug bool, sc scope) {
	if left == nil || left.KindId() != w.g.kMemberAccess {
		return
	}
	name := w.simpleName(left.ChildByFieldId(w.g.name))
	if name == "" {
		return
	}
	line := int(left.StartPosition().Row) + 1
	if obj := left.ChildByFieldId(w.g.expression); sc.from < 0 || obj == nil || (obj.KindId() != w.g.kThis && obj.KindId() != w.g.kThisNamed) {
		w.fields = append(w.fields, syntax.Field{FromSymbol: sc.from, Name: name, Line: line, Outside: true, Aug: aug})
		return
	}
	v := w.expr(right, 1)
	w.fields = append(w.fields, syntax.Field{FromSymbol: sc.from, Name: name, Value: &v, Line: line, Aug: aug})
}

// initializerFact records `X = v` in an object initializer: a binding of
// field X of the type `new T { ... }` builds (Owner T), or, in a nested or
// any other initializer whose type is not written, an Outside field. It is
// no assignment of the enclosing member.
func (w *walker) initializerFact(init, left *sitter.Node, name string, right *sitter.Node, sc scope) {
	if name == "" {
		return // `[key] = v`: an element, no field
	}
	line := int(left.StartPosition().Row) + 1
	if ctor := init.Parent(); ctor != nil && ctor.KindId() == w.g.kObjectCreation {
		if t := ctor.ChildByFieldName("type"); t != nil {
			if tname, qual, ok := w.typeName(t); ok {
				owner := tname
				if qual != "" {
					owner = qual + "." + tname
				}
				v := w.expr(right, 1)
				w.fields = append(w.fields, syntax.Field{FromSymbol: sc.from, Name: name, Value: &v, Line: line, Owner: owner})
				return
			}
		}
	}
	w.fields = append(w.fields, syntax.Field{FromSymbol: sc.from, Name: name, Line: line, Outside: true})
}

// typeSince sets the declared type t on the Locals recorded since
// len(w.locals) was before. An unnamed or out-of-function binding records
// none, and then no earlier Local is touched.
func (w *walker) typeSince(before int, t string) {
	if t == "" {
		return
	}
	for i := before; i < len(w.locals); i++ {
		if w.locals[i].Type == "" {
			w.locals[i].Type = t
		}
	}
}

// declare records the name a local declarator binds as a declared Local:
// its value, if any, is the declarator's Assign (T027).
func (w *walker) declare(n *sitter.Node, sc scope) {
	if sc.from < 0 || n == nil || n.IsMissing() {
		return
	}
	w.locals = append(w.locals, syntax.Local{FromSymbol: sc.from, Name: n.Utf8Text(w.src), Line: int(n.StartPosition().Row) + 1, Param: -1, Declared: true})
}

// assignFact records a simple `x = <expr>` assignment. A compound operator
// (`x += v`, any other `op=`) to a simple name is an Assign with Aug, and
// to `this.x` or another object's member a Field with Aug; element and
// tuple targets are skipped.
func (w *walker) assignFact(n *sitter.Node, sc scope) {
	left := w.writeTarget(n.ChildByFieldId(w.g.left))
	name := w.ident(left)
	op, right := n.ChildByFieldId(w.g.operator), n.ChildByFieldId(w.g.right)
	if op == nil || right == nil {
		return
	}
	aug := op.KindId() != w.g.kEquals
	if init := n.Parent(); init != nil && init.Kind() == "initializer_expression" {
		if !aug {
			w.initializerFact(init, left, name, right, sc)
		}
		return
	}
	if name == "" && !aug && left != nil && left.Kind() == "tuple_expression" {
		w.refWrite(left, sc) // (x, y) = v: the targets' values are not recorded
		return
	}
	if name == "" {
		w.thisFieldFact(left, right, aug, sc)
		return
	}
	w.assigns = append(w.assigns, syntax.Assign{
		FromSymbol: sc.from,
		Target:     name,
		Value:      w.expr(right, 1),
		Line:       int(n.StartPosition().Row) + 1,
		Aug:        aug,
	})
}

// writeTarget is assignment or increment target n without the
// parentheses and null-forgiving `!` around it: `(a)++` and `c!++` write a
// and c.
func (w *walker) writeTarget(n *sitter.Node) *sitter.Node {
	for n != nil && n.NamedChildCount() == 1 {
		switch n.Kind() {
		case "parenthesized_expression":
		case "postfix_unary_expression":
			if op := n.Child(n.ChildCount() - 1); op == nil || op.Kind() != "!" {
				return n
			}
		default:
			return n
		}
		n = n.NamedChild(0)
	}
	return n
}

// incrementFact records `x++`, `++x`, `x--` or `--x` as an augmented
// assignment (Aug, no recorded value): an Assign for a simple name, a Field
// for `this.x` or another object's member.
func (w *walker) incrementFact(n *sitter.Node, sc scope) {
	inc := false
	for i := uint(0); i < n.ChildCount(); i++ {
		if c := n.Child(i); !c.IsNamed() && (c.Kind() == "++" || c.Kind() == "--") {
			inc = true
		}
	}
	if !inc || n.NamedChildCount() == 0 {
		return
	}
	target := w.writeTarget(n.NamedChild(0))
	if name := w.ident(target); name != "" {
		w.assigns = append(w.assigns, syntax.Assign{FromSymbol: sc.from, Target: name, Value: otherExpr,
			Line: int(n.StartPosition().Row) + 1, Aug: true})
		return
	}
	w.thisFieldFact(target, nil, true, sc)
}

// addConstant records a const or static readonly string field declarator
// initialised with a string literal.
func (w *walker) addConstant(sc scope, name string, d *sitter.Node) {
	value, ok := w.literal(w.declaratorValue(d))
	if !ok {
		return
	}
	class := sc.receiver()
	if sc.ns != "" {
		class = sc.ns + "." + class
	}
	w.constants = append(w.constants, syntax.Constant{
		Class: class,
		Name:  name,
		Value: value,
		Line:  int(d.StartPosition().Row) + 1,
	})
}

// expr builds the bounded expression tree of n at the given depth (root 1).
func (w *walker) expr(n *sitter.Node, depth int) syntax.Expr {
	if n == nil || depth > syntax.MaxExprDepth || n.IsMissing() {
		return otherExpr
	}
	switch n.KindId() {
	case w.g.kIdentifier, w.g.kPredefinedType:
		return syntax.Expr{Kind: syntax.ExprName, Text: n.Utf8Text(w.src)}
	case w.g.kThis, w.g.kThisNamed:
		return syntax.Expr{Kind: syntax.ExprName, Text: "this"}
	case w.g.kBase, w.g.kBaseNamed:
		return syntax.Expr{Kind: syntax.ExprName, Text: "base"}
	case w.g.kGenericName:
		if name := w.simpleName(n); name != "" {
			return syntax.Expr{Kind: syntax.ExprName, Text: name}
		}
	case w.g.kMemberAccess:
		if name := w.simpleName(n.ChildByFieldId(w.g.name)); name != "" {
			recv := w.expr(n.ChildByFieldId(w.g.expression), depth+1)
			return syntax.Expr{Kind: syntax.ExprAttr, Text: name, Recv: &recv}
		}
	case w.g.kConditionalAccess:
		// a?.b and a?[i]: `?` is transparent. In this grammar the node is
		// the condition plus one member or element binding.
		binding := w.binding(n)
		if binding == nil {
			break
		}
		recv := w.expr(n.ChildByFieldId(w.g.condition), depth+1)
		if binding.KindId() == w.g.kElementBinding {
			return syntax.Expr{Kind: syntax.ExprSubscript, Recv: &recv, Args: w.args(binding, depth+1)}
		}
		if name := w.simpleName(binding.ChildByFieldId(w.g.name)); name != "" {
			return syntax.Expr{Kind: syntax.ExprAttr, Text: name, Recv: &recv}
		}
	case w.g.kInvocation:
		e, _ := w.callExpr(n, depth)
		return e
	case w.g.kElementAccess:
		recv := w.expr(n.ChildByFieldId(w.g.expression), depth+1)
		e := syntax.Expr{Kind: syntax.ExprSubscript, Recv: &recv}
		if sub := n.ChildByFieldId(w.g.subscript); sub != nil {
			e.Args = w.args(sub, depth+1)
		}
		return e
	case w.g.kStringLiteral, w.g.kVerbatimString:
		if value, ok := w.literal(n); ok {
			return syntax.Expr{Kind: syntax.ExprString, Text: value}
		}
	case w.g.kAwait, w.g.kParenthesized:
		if n.NamedChildCount() == 1 {
			return w.expr(n.NamedChild(0), depth) // transparent
		}
	case w.g.kConditional: // c ? a : b
		a, b := n.ChildByFieldId(w.g.consequence), n.ChildByFieldId(w.g.alternative)
		if a != nil && b != nil {
			return syntax.Expr{Kind: syntax.ExprCond, Args: []syntax.Expr{w.expr(a, depth+1), w.expr(b, depth+1)}}
		}
	case w.g.kRawString:
		return syntax.Expr{Kind: syntax.ExprString, Text: w.rawString(n)}
	case w.g.kInterpolated:
		return w.interpolated(n, depth)
	case w.g.kBinary:
		if e, ok := w.plusConcat(n, depth); ok {
			return e
		}
	case w.g.kNull:
		return syntax.Expr{Kind: syntax.ExprNull}
	case w.g.kObjectCreation:
		// `new T(a)` is a call named T (`new A.B.T(a)`: Recv A.B), so a
		// local assigned one can be bound to a declared class (research R7).
		// It is not a Call fact: no method is invoked.
		t := n.ChildByFieldId(w.g.typ)
		if t == nil {
			break
		}
		e := syntax.Expr{Kind: syntax.ExprCall, New: true}
		if t.KindId() == w.g.kQualifiedName {
			q := w.typeExpr(t.ChildByFieldId(w.g.qualifier), depth+1)
			e.Recv = &q
			t = t.ChildByFieldId(w.g.name)
		}
		if e.Text = w.simpleName(t); e.Text == "" || (e.Recv != nil && e.Recv.Kind == syntax.ExprOther) {
			break
		}
		if args := n.ChildByFieldId(w.g.arguments); args != nil {
			e.Args = w.args(args, depth+1)
		}
		return e
	case w.g.kImplicitObjectCreation:
		// Target-typed `new(a)`: the type is the declaration's (Assign.Type).
		e := syntax.Expr{Kind: syntax.ExprCall, New: true}
		if args := firstNamedOfKind(n, "argument_list"); args != nil {
			e.Args = w.args(args, depth+1)
		}
		return e
	case w.g.kInitializer:
		// `T[] x = { 1, 2 }` is an array; `X = { Y = v }` in an object
		// initializer sets members of the existing X, no value.
		if p := n.Parent(); p == nil || p.KindId() != w.g.kAssignment {
			return literalExpr
		}
	default:
		if w.g.literals[n.KindId()] {
			e := literalExpr
			switch t := n.Utf8Text(w.src); {
			case n.Kind() == "integer_literal" && syntax.DecimalInt(t):
				e.Text = t
			case t == "true":
				e.Text = "True" // bool.ToString()
			case t == "false":
				e.Text = "False"
			}
			return e
		}
	}
	return otherExpr
}

// typeExpr turns a type qualifier (`A`, `A.B`) into a name or attr chain.
func (w *walker) typeExpr(n *sitter.Node, depth int) syntax.Expr {
	if n == nil || depth > syntax.MaxExprDepth {
		return otherExpr
	}
	if n.KindId() == w.g.kQualifiedName {
		name := w.simpleName(n.ChildByFieldId(w.g.name))
		if name == "" {
			return otherExpr
		}
		recv := w.typeExpr(n.ChildByFieldId(w.g.qualifier), depth+1)
		return syntax.Expr{Kind: syntax.ExprAttr, Text: name, Recv: &recv}
	}
	if name := w.simpleName(n); name != "" {
		return syntax.Expr{Kind: syntax.ExprName, Text: name}
	}
	return otherExpr
}

// callExpr builds invocation n: x.M(a) and x?.M(a) have Text "M" and Recv x,
// M(a) and M<T>(a) have no Recv, and any other callee is kept whole in Recv
// with Text "". It also returns the called name's node (nil when the callee
// is not a name or member access), whose line a Call fact carries.
func (w *walker) callExpr(n *sitter.Node, depth int) (syntax.Expr, *sitter.Node) {
	e := syntax.Expr{Kind: syntax.ExprCall}
	fn := n.ChildByFieldId(w.g.function)
	var name, recv *sitter.Node
	if fn != nil {
		switch fn.KindId() {
		case w.g.kIdentifier, w.g.kGenericName:
			name = fn
		case w.g.kMemberAccess:
			name, recv = fn.ChildByFieldId(w.g.name), fn.ChildByFieldId(w.g.expression)
		case w.g.kConditionalAccess:
			if b := w.binding(fn); b != nil && b.KindId() == w.g.kMemberBinding {
				name, recv = b.ChildByFieldId(w.g.name), fn.ChildByFieldId(w.g.condition)
			}
		}
		if e.Text = w.simpleName(name); e.Text == "" {
			name, recv = nil, fn // keep an unusual callee whole
		}
		if recv != nil {
			r := w.expr(recv, depth+1)
			e.Recv = &r
		}
	}
	if args := n.ChildByFieldId(w.g.arguments); args != nil {
		e.Args = w.args(args, depth+1)
	}
	return e, name
}

// args builds the arguments of an argument_list, bracketed_argument_list or
// element_binding_expression. A named argument `k: v` keeps its name in Key;
// ref, out and in modifiers are dropped.
func (w *walker) args(list *sitter.Node, depth int) []syntax.Expr {
	var out []syntax.Expr
	w.eachArg(list, func(key string, value *sitter.Node) {
		e := w.expr(value, depth)
		e.Key = key
		out = append(out, e)
	})
	return out
}

// argPositions is the position of each argument's value expression, one per
// entry of args (for `k: v` the position of v, after any ref, out or in).
func (w *walker) argPositions(list *sitter.Node) []syntax.Pos {
	var out []syntax.Pos
	if list == nil {
		return nil
	}
	w.eachArg(list, func(_ string, value *sitter.Node) {
		p := syntax.Pos{}
		if value != nil {
			p = syntax.Pos{Line: int(value.StartPosition().Row) + 1, Col: int(value.StartPosition().Column)}
		}
		out = append(out, p)
	})
	return out
}

// eachArg calls f with the name and value node of each argument of list.
func (w *walker) eachArg(list *sitter.Node, f func(key string, value *sitter.Node)) {
	for i := uint(0); i < list.NamedChildCount(); i++ {
		a := list.NamedChild(i)
		if a.KindId() != w.g.kArgument {
			continue
		}
		var key string
		var value *sitter.Node
		for j := uint(0); j < a.NamedChildCount(); j++ {
			c := a.NamedChild(j)
			if j == 0 && a.NamedChildCount() > 1 && c.KindId() == w.g.kIdentifier &&
				a.ChildByFieldId(w.g.name) != nil {
				key = c.Utf8Text(w.src) // `name: value`
				continue
			}
			value = c
		}
		f(key, value)
	}
}

// rawString is the text of a raw string literal `"""..."""` between its
// delimiters, as written.
func (w *walker) rawString(n *sitter.Node) string {
	for i := uint(0); i < n.NamedChildCount(); i++ {
		if c := n.NamedChild(i); c.Kind() == "raw_string_content" {
			return c.Utf8Text(w.src)
		}
	}
	return ""
}

// interpolated builds an interpolated string as an ExprConcat: literal text
// (escaped braces and verbatim quotes unescaped) is an ExprString part, each
// interpolation its expression; alignment and format clauses are dropped.
func (w *walker) interpolated(n *sitter.Node, depth int) syntax.Expr {
	e := syntax.Expr{Kind: syntax.ExprConcat}
	var lit strings.Builder
	flush := func() {
		if lit.Len() > 0 {
			e.Args = append(e.Args, syntax.Expr{Kind: syntax.ExprString, Text: lit.String()})
			lit.Reset()
		}
	}
	prefix := ""
	if start := firstNamedOfKind(n, "interpolation_start"); start != nil {
		prefix = start.Utf8Text(w.src)
	}
	verbatim := strings.Contains(prefix, "@")
	// `$$"""` raw strings write a literal `{` as is: braces are not doubled.
	doubled := strings.Count(prefix, "$") < 2
	for i := uint(0); i < n.NamedChildCount(); i++ {
		c := n.NamedChild(i)
		switch c.Kind() {
		case "string_content", "escape_sequence":
			text := c.Utf8Text(w.src)
			if doubled {
				text = strings.NewReplacer("{{", "{", "}}", "}").Replace(text)
			}
			if verbatim {
				text = strings.ReplaceAll(text, `""`, `"`)
			}
			lit.WriteString(text)
		case "interpolation":
			flush()
			e.Args = append(e.Args, w.interpolationValue(c, depth+1))
		}
	}
	flush()
	return e
}

// interpolationValue is the expression of one `{x}` interpolation; one
// with an alignment or format clause (`{x,8:N2}`) is ExprOther, any text.
func (w *walker) interpolationValue(n *sitter.Node, depth int) syntax.Expr {
	for i := uint(0); i < n.NamedChildCount(); i++ {
		switch n.NamedChild(i).Kind() {
		case "interpolation_alignment_clause", "interpolation_format_clause":
			return otherExpr
		}
	}
	for i := uint(0); i < n.NamedChildCount(); i++ {
		switch c := n.NamedChild(i); c.Kind() {
		case "interpolation_brace", "comment":
		default:
			return w.expr(c, depth)
		}
	}
	return otherExpr
}

// plusConcat builds `a + b` as an ExprConcat when an operand is a string
// literal or itself a concatenation; the operands' parts are flattened in
// order. ok is false for any other binary operator or operands.
func (w *walker) plusConcat(n *sitter.Node, depth int) (syntax.Expr, bool) {
	op := n.ChildByFieldId(w.g.operator)
	left, right := n.ChildByFieldId(w.g.left), n.ChildByFieldId(w.g.right)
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

// literal returns the value of a regular or verbatim string literal as
// written between its quotes (verbatim `""` unescaped). Interpolated and raw
// string literals are not literals here.
func (w *walker) literal(n *sitter.Node) (string, bool) {
	if n == nil || n.HasError() {
		return "", false
	}
	switch n.KindId() {
	case w.g.kStringLiteral:
		text := n.Utf8Text(w.src)
		if len(text) >= 2 && text[0] == '"' && text[len(text)-1] == '"' {
			return text[1 : len(text)-1], true
		}
	case w.g.kVerbatimString:
		text := n.Utf8Text(w.src)
		if len(text) >= 3 && strings.HasPrefix(text, `@"`) && text[len(text)-1] == '"' {
			return strings.ReplaceAll(text[2:len(text)-1], `""`, `"`), true
		}
	}
	return "", false
}

// binding returns the member or element binding of a conditional access.
func (w *walker) binding(n *sitter.Node) *sitter.Node {
	for i := uint(0); i < n.NamedChildCount(); i++ {
		c := n.NamedChild(i)
		if id := c.KindId(); id == w.g.kMemberBinding || id == w.g.kElementBinding {
			return c
		}
	}
	return nil
}

// simpleName is the text of an identifier, or of a generic_name without its
// type arguments; "" for anything else.
func (w *walker) simpleName(n *sitter.Node) string {
	if n == nil || n.IsMissing() {
		return ""
	}
	switch n.KindId() {
	case w.g.kIdentifier:
		return n.Utf8Text(w.src)
	case w.g.kGenericName:
		if n.NamedChildCount() > 0 {
			return w.ident(n.NamedChild(0))
		}
	}
	return ""
}

// ident returns the text of a valid identifier node, or "".
func (w *walker) ident(n *sitter.Node) string {
	if n == nil || n.KindId() != w.g.kIdentifier || n.IsMissing() {
		return ""
	}
	return n.Utf8Text(w.src)
}

// declaratorValue returns the initializer of a variable_declarator (the named
// node after `=`), or nil.
func (w *walker) declaratorValue(d *sitter.Node) *sitter.Node {
	seenEq := false
	for i := uint(0); i < d.ChildCount(); i++ {
		c := d.Child(i)
		if !c.IsNamed() {
			seenEq = seenEq || c.KindId() == w.g.kEquals
			continue
		}
		if seenEq {
			return c
		}
	}
	return nil
}

func isStringType(t string) bool {
	switch strings.TrimSuffix(stripSpace(t), "?") { // string? is a nullable reference annotation
	case "string", "String", "System.String", "global::System.String":
		return true
	}
	return false
}

func firstNamedOfKind(n *sitter.Node, kind string) *sitter.Node {
	for i := uint(0); i < n.NamedChildCount(); i++ {
		if c := n.NamedChild(i); c != nil && c.Kind() == kind {
			return c
		}
	}
	return nil
}

// usable reports whether a name node exists and was not invented by error
// recovery.
func usable(n *sitter.Node) bool {
	return n != nil && !n.IsMissing() && !n.IsError() && n.EndByte() > n.StartByte()
}

// countErrors counts ERROR nodes (without descending into them) and MISSING
// nodes in the tree.
func countErrors(root *sitter.Node) int {
	count := 0
	var visit func(n *sitter.Node)
	visit = func(n *sitter.Node) {
		if n.IsError() || n.IsMissing() {
			count++
			return
		}
		if !n.HasError() {
			return
		}
		for i := uint(0); i < n.ChildCount(); i++ {
			if c := n.Child(i); c != nil {
				visit(c)
			}
		}
	}
	visit(root)
	return count
}

func stripSpace(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s)
}

func collapseSpace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
