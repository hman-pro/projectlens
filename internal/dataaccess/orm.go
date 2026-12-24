package dataaccess

import (
	"sort"

	"github.com/hman-pro/projectlens/internal/syntax"
)

// Name sources of a MappedModel: how its table name is known.
const (
	NameExplicit   = "explicit"   // the model states it
	NameDefault    = "default"    // the framework's default name
	NameBuiltin    = "builtin"    // a fixed table of the framework itself
	NameUnreadable = "unreadable" // the source does not show it: Table is ""
)

// ORMResult is what RecogniseModels found in one member (spec 013).
type ORMResult struct {
	Models   []MappedModel // sorted by file and line
	Accesses []TableAccess
	// Unattached counts the accesses whose table could not be determined,
	// by reason. Never nil.
	Unattached map[string]int
}

// MappedModel is a concrete model class and the table it maps.
type MappedModel struct {
	Framework  string // "django"
	Model      string // qualified class name
	Table      string // "" when NameSource is NameUnreadable
	NameSource string // one of the Name* constants
	File       string // repo-relative; "" for one of the framework's own models
	Line       int    // first line of the class; 0 for the framework's own
}

// TableAccess is one read, write, read-write or reference of a mapped table.
type TableAccess struct {
	File       string // repo-relative path of the file holding FromSymbol
	FromSymbol int    // index into the file's Symbols, -1 = module-level code
	Line       int
	Table      string
	Direction  string // a Dir* constant
	Class      string // a Class* constant
	Via        string // display name of the project method the access goes through
	ViaScip    string // that method's SCIP id
	Candidates int    // ambiguous: how many tables the code allows
}

// RecogniseModels finds the ORM models of one member and the tables they map
// (specs/013-django-model-tables). It needs no declaration. ambiguityCap
// bounds the candidates of an ambiguous access. The framework's own models
// are tables only of a member that accesses them, so they are not in Models
// unless an access names them.
func RecogniseModels(files []syntax.FileResult, ambiguityCap int) ORMResult {
	res := ORMResult{Unattached: map[string]int{}}
	for _, m := range newDjangoIndex(files).models {
		if !m.abstract {
			res.Models = append(res.Models, m.mapped())
		}
	}
	sort.SliceStable(res.Models, func(i, j int) bool {
		a, b := res.Models[i], res.Models[j]
		if a.File != b.File {
			return a.File < b.File
		}
		return a.Line < b.Line
	})
	return res
}
