// Package syntax holds the language-neutral types shared by the non-Go
// extractors: references, per-file results and the Extractor interface.
//
// cgo boundary: this package is pure Go and must stay that way. lens-mcp
// and lens-tui are built with CGO_ENABLED=0, so nothing here may import the
// tree-sitter runtime or a grammar. The cgo code lives only in the csharp and
// python subpackages, and only internal/indexer imports those.
package syntax
