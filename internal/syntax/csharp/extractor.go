package csharp

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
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
	}
	root := tree.RootNode()
	w.walk(root, scope{manager: syntax.ScipManager(fc.Project), from: -1})

	res := syntax.FileResult{
		Path:     fc.RelPath,
		Language: Language,
		Package:  w.filePkg,
		Symbols:  w.symbols,
		Refs:     w.refs,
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
	seen    map[string]int  // Scip -> occurrences so far, for the [n] suffix
	partial map[string]bool // Scips first declared as a partial type or member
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
		w.addImport(n)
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
		sc.from = idx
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
		sc.from = idx
		w.walkChildren(n, sc)
	case "field_declaration", "event_field_declaration":
		w.fieldDecl(n, sc)
	case "invocation_expression":
		w.addCall(n, sc)
		w.walkChildren(n, sc)
	case "object_creation_expression":
		w.addConstruction(n, sc)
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
	}
	w.symbols = append(w.symbols, sym)
	return len(w.symbols) - 1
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
func (w *walker) addImport(n *sitter.Node) {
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
		Line:       int(n.StartPosition().Row) + 1,
	}
	if alias != nil {
		ref.Name = alias.Utf8Text(w.src)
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
// Type.Foo(), x?.Foo() and Foo<T>(). The qualifier is `this`, `base`, a
// simple identifier or predefined type name, or "" for anything more complex.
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
