// Package efcore finds the SQL tables that Entity Framework Core contexts map
// and the C# code that reads and writes them (specs/014-efcore-model-tables).
//
// In the order to read it: types.go says which type a C# name denotes;
// contexts.go finds the contexts and their sets; snapshot.go and mapping.go
// give each entity its table; files.go picks the files that can reach a
// context; values.go, eval.go and calls.go walk a function and record what it
// does to the sets.
package efcore

import (
	"github.com/hman-pro/projectlens/internal/dataaccess"
	"github.com/hman-pro/projectlens/internal/syntax"
)

// Input is one member's C# code.
type Input struct {
	// Files is the member's parse, test and generated files left out; files of
	// other languages are ignored.
	Files []syntax.FileResult
	// Snapshots are the paths of the generated model snapshots.
	Snapshots []string
	// Source returns the text of a file by its FileResult or snapshot path, and
	// Parse the tree of a text.
	Source func(path string) ([]byte, error)
	Parse  func(src []byte) (*syntax.Node, error)
	// AmbiguityCap bounds the candidate tables of an ambiguous access.
	AmbiguityCap int
}

// Recognise finds one member's EF Core tables and the code that accesses them.
func Recognise(in Input) dataaccess.ORMResult {
	return dataaccess.ORMResult{Unattached: map[string]int{}}
}
