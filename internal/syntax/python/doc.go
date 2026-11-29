// Package python extracts Python symbols and references with tree-sitter.
//
// cgo boundary: this package uses cgo (the tree-sitter runtime and the
// Python grammar). Only internal/indexer may import it, so lens-mcp and
// lens-tui stay buildable with CGO_ENABLED=0.
package python

import (
	// Keep the cgo runtime and grammar pinned in go.mod until the extractor
	// imports them directly.
	_ "github.com/tree-sitter/go-tree-sitter"
	_ "github.com/tree-sitter/tree-sitter-python/bindings/go"
)
