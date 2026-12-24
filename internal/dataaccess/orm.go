package dataaccess

import (
	"cmp"
	"slices"

	"github.com/hman-pro/projectlens/internal/syntax"
)

// The Django reader, in the order to read it (specs/013-django-model-tables):
//
//  1. Index and models: django_models.go builds djangoIndex once per member
//     and reads each model's Meta, app label and table name. The classes it
//     indexes, names followed through imports and re-exports, string values
//     and the method resolution order are in django_classes.go.
//  2. Scopes and names: django_access.go, "scopes" and "classes": what a name
//     holds in a function, and which classes it denotes there.
//  3. Chains: django_access.go, "chains" and "result": accessReader walks
//     each chain of calls from a manager, query set or instance and records
//     its table and direction, or why it is unattached.
//  4. Continued queries: django_continued.go joins a chain that goes on
//     through a variable into one access.
//  5. Managers: django_access.go, "managers", finds the manager a model has
//     under a name; django_managers.go says of which class a manager or query
//     set is, and which definition a step calls.
//  6. Methods: django_methods.go reads from a project method's body what it
//     returns and whether it reads or writes.

// Name sources of a MappedModel: how its table name is known.
const (
	NameExplicit   = "explicit"   // the model states it
	NameDefault    = "default"    // the framework's default name
	NameBuiltin    = "builtin"    // a fixed table of the framework itself
	NameUnreadable = "unreadable" // the source does not show it: Table is ""
)

// Reasons of ORMResult.Unattached that every reader may give.
const (
	MissUnknownModel  = "unknown_model"
	MissNoTableName   = "no_table_name"
	MissTooManyModels = "too_many_models"
)

// ORMResult is what the readers of ORM models found in one member (spec 013):
// RecogniseModels for Django, efcore.Recognise for EF Core (spec 014).
type ORMResult struct {
	Models   []MappedModel // sorted by file and line
	Accesses []TableAccess // sorted by file and line
	// Unattached counts the accesses whose table could not be determined,
	// by reason. Never nil.
	Unattached map[string]int
}

// MappedModel is a concrete model class and the table it maps.
type MappedModel struct {
	Framework  string // "django" or "efcore"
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
	Candidates int    // ambiguous: how many tables the code allows, an unseen one included; else 0
	// For names the classes a function of a generic base class makes the access
	// for, sorted; nil for any other access (spec 015).
	For []string
}

// RecogniseModels finds the ORM models of one member, the tables they map and
// the code that accesses them (specs/013-django-model-tables). It needs no
// declaration. ambiguityCap bounds the candidates of an ambiguous access: one
// with more is unattached. The framework's own models are tables only of a
// member that accesses them, so they are not in Models unless an access names
// them.
func RecogniseModels(files []syntax.FileResult, ambiguityCap int) ORMResult {
	ix := newDjangoIndex(files)
	r := newAccessReader(ix, ambiguityCap)
	r.read()
	res := ORMResult{Accesses: r.accesses, Unattached: r.missed}
	for _, m := range ix.models {
		if !m.abstract {
			res.Models = append(res.Models, m.mapped())
		}
	}
	for m := range r.builtins {
		res.Models = append(res.Models, m.mapped())
	}
	slices.SortStableFunc(res.Models, CompareModels)
	return res
}

// Merge joins what two readers found in one member. A model belongs to one
// framework, so nothing is found twice.
func (r ORMResult) Merge(o ORMResult) ORMResult {
	out := ORMResult{Models: slices.Concat(r.Models, o.Models), Accesses: slices.Concat(r.Accesses, o.Accesses), Unattached: map[string]int{}}
	slices.SortStableFunc(out.Models, CompareModels)
	slices.SortStableFunc(out.Accesses, func(a, b TableAccess) int {
		return cmp.Or(cmp.Compare(a.File, b.File), cmp.Compare(a.Line, b.Line))
	})
	for _, m := range []map[string]int{r.Unattached, o.Unattached} {
		for reason, n := range m {
			out.Unattached[reason] += n
		}
	}
	return out
}

// CompareModels orders models by file, line, name and table.
func CompareModels(a, b MappedModel) int {
	return cmp.Or(cmp.Compare(a.File, b.File), cmp.Compare(a.Line, b.Line), cmp.Compare(a.Model, b.Model), cmp.Compare(a.Table, b.Table))
}
