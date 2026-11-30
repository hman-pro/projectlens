// Package dataaccess recognises reads and writes of shared data containers
// (spec 003) from the C#/Python extractor facts (internal/syntax) and the
// workspace's data declaration (config.DataDeclaration). It is pure Go: it
// never imports tree-sitter, so lens-mcp and lens-tui stay CGO_ENABLED=0.
//
// Compile turns a declaration into lookup maps once per run; Recognise turns
// one member's facts plus its inferred C#/Python call edges into accesses,
// catalog values and the declaration ids that matched. Rules:
// specs/003-shared-data-containers/data-model.md § Recognition rules and
// research.md R6–R8, R11.
package dataaccess
