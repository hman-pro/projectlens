package syntax

import "github.com/hman-pro/projectlens/internal/parser"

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

	// IsConstructor marks `new T(...)` (C#) or a call whose target is
	// resolved as a type (Python `T()`); the resolver then looks for a type
	// or constructor named Name.
	IsConstructor bool

	Line int // 1-based
}

// FileContext tells an extractor where a file lives.
type FileContext struct {
	RelPath string  // repo-relative, slash-separated
	Project Project // from ProjectIndex.ProjectFor
	Module  string  // Python dotted module path (ProjectIndex.PythonModulePath); empty for C#
}

// FileResult is everything an extractor produced for one file.
type FileResult struct {
	Path     string // repo-relative
	Language string
	// Package is the file-level package: the first namespace declared in a
	// C# file ("" if none), or the Python module path.
	Package    string
	Symbols    []parser.Symbol
	Refs       []Reference
	ErrorNodes int // count of ERROR/MISSING nodes skipped (FR-005)
}

// Extractor parses one file of a single language. Implementations are not
// safe for concurrent use; create one per goroutine and Close it.
type Extractor interface {
	Language() string
	Extract(fc FileContext, src []byte) (FileResult, error)
	Close()
}
