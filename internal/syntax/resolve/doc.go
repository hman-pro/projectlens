// Package resolve narrows and resolves syntax references to symbol
// candidates for the non-Go languages.
//
// cgo boundary: this package is pure Go and must stay that way, so the
// resolution algorithm is unit-testable everywhere and contains no C. It
// must not import the csharp or python subpackages or tree-sitter.
package resolve
