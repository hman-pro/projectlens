package syntax

import (
	"strconv"
	"strings"

	"github.com/hman-pro/projectlens/internal/parser"
)

// Reference kinds (data-model.md § Reference).
const (
	RefCall   = "call"   // a call site: Foo(), obj.Foo(), new Foo()
	RefBase   = "base"   // a base-list / class-bases entry
	RefImport = "import" // using / import statement; narrowing input only, never an edge
)

// Reference is an unresolved name use found by an extractor. The resolver
// (internal/syntax/resolve) turns call and base references into edges.
type Reference struct {
	Kind string // RefCall, RefBase or RefImport

	// FromSymbol is the index into FileResult.Symbols of the innermost
	// enclosing symbol (call, base). -1 when the reference is at file or
	// module level (always -1 for imports).
	FromSymbol int

	// Name is the referenced simple name ("Save", "BaseHandler"). For imports
	// it is the bound name (alias or last segment), e.g. "c" for
	// `import a.b as c`, "y" for `from m import x as y`, "" for a plain
	// `using Acme.Billing;`.
	Name string

	// Qualifier is what precedes Name: "self", "this", "base", "super()",
	// a module alias, a type name, a variable name, or "" when unqualified.
	Qualifier string

	// Imported is, for imports, the module or namespace path ("Acme.Billing",
	// "reports.util"). For `from m import x as y` it is "m" and Member is "x".
	Imported string
	Member   string

	// Binds is, for a Python `import a.b [as c]`, the module Name stands for: a,
	// or a.b with an alias. Like Imported it is that module's own name, which a
	// declared import root can make longer than the name written.
	Binds string

	// IsConstructor marks `new T(...)` (C#) or a call whose target is
	// resolved as a type (Python `T()`); the resolver then looks for a type
	// or constructor named Name.
	IsConstructor bool

	// Import flags (Kind RefImport). Static marks a C# `using static N.T;`
	// (Imported is the type), Global a C# `global using` (in scope in every
	// file of the project), and Nested a Python import inside a function or
	// class body (it binds no name of the module, so it is no re-export) or
	// a C# using inside a namespace declaration (looked at before the
	// enclosing namespaces; spec 011 value sets read it). The in-project
	// resolver ignores them; spec 004's outbound calls and re-exports read
	// them.
	Static, Global, Nested bool

	Line int // 1-based
}

// ModuleBound returns Binds or, for a reference made without it, the reading
// of the statement that Name and Imported suggest.
func (r Reference) ModuleBound() string {
	if r.Binds != "" {
		return r.Binds
	}
	if top, _, _ := strings.Cut(r.Imported, "."); top == r.Name {
		return top
	}
	return r.Imported
}

// FileContext tells an extractor where a file lives.
type FileContext struct {
	RelPath string  // repo-relative, slash-separated
	Project Project // from ProjectIndex.ProjectFor
	Module  string  // Python dotted module path (ProjectIndex.PythonModulePath); empty for C#
	// Import names what an import of a Python file in a declared project stands
	// for (ProjectIndex.PythonImports): module as written, a relative one with
	// its dots, and in `from module import member` the member, which may be a
	// module itself. The result is the module's own name, module as written for
	// a library's, or "" for a member at the top of an import root. nil: absolute
	// imports stay as written and relative ones start at Module.
	Import func(module, member string) string
}

// FileResult is everything an extractor produced for one file.
type FileResult struct {
	Path     string // repo-relative
	Language string
	// Project is the file's project key (FileContext.Project.Key), set even
	// when the file declares no symbol (a C# GlobalUsings.cs).
	Project string
	// Package is the file-level package: the first namespace declared in a
	// C# file ("" if none), or the Python module path.
	Package    string
	Symbols    []parser.Symbol
	Refs       []Reference
	ErrorNodes int // count of ERROR/MISSING nodes skipped (FR-005)

	// Facts for data-access recognition (internal/dataaccess), HTTP value
	// sets and receiver typing, collected in the same walk as Symbols and
	// Refs. All of them are collected in every run (spec 011).
	Calls     []Call     // every call expression, nested ones included
	Assigns   []Assign   // simple-name assignments
	Locals    []Local    // other bindings: parameters, loop, with, catch, pattern targets, declarations
	Fields    []Field    // values and union annotations given to fields of the enclosing type
	Constants []Constant // class-body string constants
	Returns   []Return   // every return statement of a function or method
	// Constructions are C# object creations `new T(a)` and target-typed
	// `new(a)` (Expr.New; Text "" and Call.Type for the latter), kept apart
	// from Calls since no method is invoked: a constructor's call sites
	// (spec 011). Python constructions are Calls.
	Constructions []Call
	// Uses are the names a Python file uses as a value rather than calling
	// them, once per scope (spec 011): what may hand a function or class to
	// a caller the index does not see. C# leaves it empty.
	Uses []Use
}

// Use is a name used as a value, not called: a bare name read (not a
// binding target, parameter, definition, import, base class or
// annotation), an attribute read (`obj.n`, Attr; Self when the receiver is
// written `self`), or a segment of a string literal that reads as a dotted
// or `module:name` path (Attr). An identifier inside a syntax error is a
// Use.
type Use struct {
	FromSymbol int // enclosing symbol index, -1 at module level
	Name       string
	Attr, Self bool
}

// Expression kinds (Expr.Kind).
const (
	ExprName      = "name"      // users, db, self, this
	ExprAttr      = "attr"      // a.b: Text "b", Recv a
	ExprCall      = "call"      // a.f(x): Text "f", Recv a (nil for f(x)), Args [x]
	ExprSubscript = "subscript" // a[i]: Recv a, Args [i]
	ExprString    = "string"    // a plain string literal: Text is the unquoted value
	ExprConcat    = "concat"    // a string built from ordered parts: Args are the parts, literal text an ExprString
	ExprCond      = "cond"      // c ? a : b, a if c else b: Args [a, b] (the condition is not kept)
	ExprNull      = "null"      // C# null, Python None
	ExprLiteral   = "literal"   // another builtin value (see below)
	ExprOther     = "other"     // anything else, or deeper than MaxExprDepth
)

// An ExprLiteral is a value of a builtin type other than a plain string or
// null: a number, a boolean, a character, a Python
// concatenated string literal, a Python dict/list/set/tuple display or comprehension, a C#
// collection expression, array creation or array initializer. A receiver
// bound to one holds no library's type (spec 004 way 5). An f-string or
// interpolated string is an ExprConcat. Text is the literal as the language
// renders it inside a string, for a decimal integer (`42`) and a boolean
// (`True`, `False` in both languages); "" for any other literal.

// MaxExprDepth bounds an expression tree: a node nested deeper than this
// (the root is depth 1) is recorded as ExprOther. Six keeps the root of
// `self.archive.containers[C.users].query_items(q)` (five levels) and of a
// qualified catalog member inside a subscript.
const MaxExprDepth = 6

// MaxSpineSteps bounds Expr.Spine. A longer chain gets none at all, so it is
// missed and never half read; the bound keeps the work per call constant on
// generated or hostile source.
const MaxSpineSteps = 64

// Expr is a small, bounded expression tree (research R2). Parentheses,
// `await` and C# `?.` are transparent; `self`/`this` stay as a name receiver.
type Expr struct {
	Kind string // one of the Expr* kinds
	// Text is the name (name), attribute or member name (attr), called simple
	// name without generic arguments (call; "" when the callee is neither a
	// name nor a member access, and Recv then holds the callee), or the
	// literal value as written between the quotes (string); for other, "*"
	// or "**" marks a Python unpacked call argument (`*a`, `**k`).
	Text string
	Key  string // keyword-argument name (Python `k=v`, C# `k: v`); "" if positional
	Recv *Expr  // attr: object; call: object the method is called on (nil for a bare name); subscript: object
	Args []Expr // call: arguments in order; subscript: index expressions; cond: the two branches
	// New marks a C# object creation: `new T(a)` is a call named T, and a
	// target-typed `new(a)` a call with Text "" (the declared type is then
	// Assign.Type). Python constructor calls are plain calls.
	New bool
	// Spine is the whole receiver chain, root first and this node's own step
	// last, of a Python chain deeper than MaxExprDepth, whose root the tree
	// lost (spec 013 research R1). Set only on the root of a recorded
	// expression (Call.Expr, Assign.Value, Return.Value, Field.Value,
	// Local.From); nil when the tree holds the chain, when the chain starts
	// at neither a name nor a call of a name, when it has more than
	// MaxSpineSteps steps, on a Call that is Inner (the outermost call of the
	// chain carries it), and for C#.
	Spine []SpineStep
}

// SpineStep is one step of Expr.Spine: the root name, an attribute, or a
// subscript (Name "[]").
type SpineStep struct {
	Name   string
	Called bool // the step is called: `f(...)` or `.f(...)`
}

// String renders e compactly for tests and diagnostics, for example
// `self.containers[C.users].query_items(q, key="k")`. ExprOther renders as "?".
func (e Expr) String() string {
	var b strings.Builder
	e.write(&b)
	return b.String()
}

func (e Expr) write(b *strings.Builder) {
	if e.Key != "" {
		b.WriteString(e.Key + "=")
	}
	switch e.Kind {
	case ExprName:
		b.WriteString(e.Text)
	case ExprAttr:
		e.writeRecv(b, true)
		b.WriteString(e.Text)
	case ExprCall:
		e.writeRecv(b, e.Text != "")
		b.WriteString(e.Text)
		writeArgs(b, "(", e.Args, ")", ", ")
	case ExprSubscript:
		e.writeRecv(b, false)
		writeArgs(b, "[", e.Args, "]", ", ")
	case ExprString:
		b.WriteString(strconv.Quote(e.Text))
	case ExprConcat:
		writeArgs(b, "concat(", e.Args, ")", ", ")
	case ExprCond:
		writeArgs(b, "<", e.Args, ">", " | ")
	case ExprNull:
		b.WriteString("null")
	case ExprLiteral:
		if e.Text != "" {
			b.WriteString("{lit " + e.Text + "}")
		} else {
			b.WriteString("{lit}")
		}
	default:
		b.WriteString("?")
	}
}

func (e Expr) writeRecv(b *strings.Builder, dot bool) {
	if e.Recv == nil {
		return
	}
	r := *e.Recv
	r.Key = ""
	r.write(b)
	if dot {
		b.WriteString(".")
	}
}

func writeArgs(b *strings.Builder, open string, args []Expr, end, sep string) {
	b.WriteString(open)
	for i, a := range args {
		if i > 0 {
			b.WriteString(sep)
		}
		a.write(b)
	}
	b.WriteString(end)
}

// Pos is a source position: Line is 1-based, Col the 0-based byte column
// within the line.
type Pos struct{ Line, Col int }

// Call is one call expression. Expr.Kind is ExprCall; Expr.Recv carries the
// receiver chain and Expr.Args the arguments.
type Call struct {
	FromSymbol int // as Reference.FromSymbol: innermost enclosing symbol, -1 at file/module level
	Expr       Expr
	Line       int // 1-based line of the called name
	// ArgPos has one entry per Expr.Args entry: the position of the
	// argument's value expression (for `k=v` or `k: v`, the position of v).
	ArgPos []Pos
	// Type is, for a C# target-typed `new(...)` construction (Expr.Text
	// ""), the type its context declares as Assign.Type renders it: a typed
	// local, field or property, or the return type of the method, local
	// function or property returning it (not an async one). "" when the
	// context does not name it.
	Type string
	// Inner marks a Python call that is the receiver of a further attribute
	// or subscript ending in a call: `a.f()` in `a.f().g()`. The outermost
	// call of a chain has it false (spec 013 research R1). An Inner Call has
	// no Expr.Spine.
	Inner bool
}

// Assign is an assignment to a single simple name: Python `x = <expr>`
// (functions and module level), C# `var x = <expr>;`, `T x = <expr>;` and
// `x = <expr>;`. Attribute, subscript and tuple targets are not recorded.
type Assign struct {
	FromSymbol int
	Target     string
	Value      Expr
	Line       int
	// Type is the declared type of a C# typed local (`T x = ...`), dotted,
	// generic arguments dropped; "" for `var`, other assignments and Python.
	Type string
	// Aug marks an augmented assignment (`x += v`, any augmented operator);
	// Value is v.
	Aug bool
}

// Local is a name a function binds other than by `name = <expr>`: a
// parameter (of the function or a lambda in it), a loop, with/using, catch
// or except target, a pattern or `out var` designation, a tuple or walrus
// target, or a declaration. The value is unknown; the name shadows a
// module-level name, a field or an import inside that function (spec 004
// way 5).
type Local struct {
	FromSymbol int // the enclosing symbol, as Assign.FromSymbol
	Name       string
	Line       int
	// Declared marks a declaration that binds no value of its own (T027): a
	// C# local declaration (`T x;`, `var x = v;`: the value is an Assign)
	// and a Python annotation (`x: T`, `x: T = v`). Any other Local binds a
	// value nobody recorded.
	Declared bool
	// Type is the single declared type of a parameter or declared local,
	// normalised (spec 005 research R1): a dotted identifier chain, or
	// System.Array / System.ValueTuple. "" when untyped or a union (Union
	// holds those), and never a type parameter, object, dynamic, Any or
	// type[...].
	Type string
	// Union lists the members of a Python union annotation (`x: A | B`,
	// `Union[A, B]`, `Optional[A | B]`; None dropped) as written, when there
	// are two or more, on a declaration or a parameter (`def f(x: A | B)`:
	// not Declared, its value is the caller's, bounded by the annotation).
	// Such an annotation is also recorded at module level (FromSymbol -1),
	// where no other Local is.
	Union []string
	// Param is the 0-based position of a parameter in the written parameter
	// list (`self`/`cls` included), -1 for every other Local.
	Param int
	// Default is a parameter's default value, nil when it has none.
	Default *Expr
	// Variadic marks `*args`, `**kwargs` (Python) and `params` (C#).
	Variadic bool
	// Ref marks a write of no recorded value to a name the scope does not
	// declare here (spec 011): a C# `out x` or `ref x` argument or a
	// deconstruction target `(x, y) = v` (x a local or a field), and a
	// Python `global x` or `nonlocal x` (x is then written from another
	// scope). Receiver typing ignores it.
	Ref bool
	// From is, for a Python binding whose source is one expression, that
	// expression: what `for x in v` (a loop or comprehension) iterates, and
	// the value whose first item `x, created = v` takes; FromKind says which
	// (spec 013 research R1). Nil for every other Local, for nested or
	// starred targets and for a source that says nothing: one that reads as
	// ExprOther, ExprLiteral or ExprNull.
	From     *Expr
	FromKind string // FromIter or FromFirst; "" when From is nil
}

// Binding kinds (Local.FromKind).
const (
	FromIter  = "iter"  // the name takes each item of From
	FromFirst = "first" // the name takes the first item of From
)

// Return is a return statement: Python `return v`, C# `return v;`. A bare
// `return` and `return None` record Value ExprNull.
type Return struct {
	FromSymbol int // the enclosing symbol, as Assign.FromSymbol
	Value      Expr
	Line       int
	// Yield marks a C# `yield return`/`yield break` or a Python
	// `yield`/`yield from` instead: the function is an iterator or a
	// generator, so a call returns no returned value. Value is unset.
	Yield bool
}

// Field is a value or a union annotation a type gives one of its fields
// (T027): Python `self.x = v`, `self.x: T = v` or `self.x: T` in a method
// and `x = v`, `x: T = v` or `x: T` in a class body; C# `this.x = v` in a
// member, a field declarator with a value (`T x = v;`) and an object
// initializer's `X = v` (Owner). A C# `x = v` to a field is an Assign of
// the member. An assignment through another object is an Outside field.
type Field struct {
	// FromSymbol is the member that binds the field, or the type itself (a
	// Python class body) or the field's own symbol (a C# declarator): the
	// type is the symbol's receiver, or the symbol when it is a type.
	FromSymbol int
	Name       string
	Value      *Expr    // nil for an annotation without a value
	Union      []string // a Python union annotation's members, as Local.Union
	Line       int
	// Owner is the type a C# object initializer builds (`new T { X = v }`),
	// as written: the field is T's, and FromSymbol only places the
	// binding (its file and namespace) for resolving T.
	Owner string
	// Type is the declared type of a C# field or property (`T x = v;`, `T
	// P { get; set; } = v;`), normalised as Local.Type: the type a
	// target-typed `new()` builds. Also set when there is no Value (a
	// declaration only: a C# declarator without initializer, a Python
	// class-body or `self.x` annotation, whose single annotation type it
	// holds); such a Field may have neither Value nor Union. "" for other
	// bindings.
	Type string
	// Outside marks a binding through another object (`x.f = v`,
	// `self.a.f = v`, `this.a.f = v`) whose type is unknown: any field of
	// that name in the project may hold a value nobody typed. Value and
	// Union are not set.
	Outside bool
	// Aug marks an augmented assignment to the field (`self.x += v`); Value
	// is v.
	Aug bool
	// Ref marks a write of no recorded value (spec 011): a C# `out this.x`
	// or `ref this.x` argument or a deconstruction target `(this.x, y) = v`
	// (Outside for another object's member). Receiver typing ignores it.
	Ref bool
}

// Constant is a class-body string constant: Python `NAME = "v"` in a class
// body, C# `const string` or `static readonly string` field with a literal
// initializer. Class is qualified: Python `<module>.<Class>[.<Nested>]`,
// C# `<Namespace>.<Class>[.<Nested>]`.
type Constant struct {
	Class, Name, Value string
	Line               int
}

// Extractor parses one file of a single language. Implementations are not
// safe for concurrent use; create one per goroutine and Close it.
type Extractor interface {
	Language() string
	Extract(fc FileContext, src []byte) (FileResult, error)
	Close()
}

// DecimalInt reports whether s is a decimal integer literal written as a
// string renders it: digits only, no leading zero.
func DecimalInt(s string) bool {
	if s == "" || len(s) > 1 && s[0] == '0' {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
