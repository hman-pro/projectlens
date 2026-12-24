package efcore

import (
	"slices"
	"strings"

	"github.com/hman-pro/projectlens/internal/syntax"
)

// kind is what an expression holds, as far as the reader cares.
type kind int

const (
	_          kind = iota
	kContext        // a context, or any of several
	kQuery          // a set, a query or a list
	kObject         // an object of a type; a row when a context maps the type
	kEntry          // what Entry(row) gives
	kEntryPart      // one property of an entry
	kEntryAll       // the values of an entry
	kParts          // an anonymous object or a tuple
	kFactory        // a context factory
	kFunc           // a delegate or local function
	kType           // a type named in an expression
	kString         // a string the source shows
	kUnclear        // a string the source shows in part, or one of several
	kModel          // mapping: the model builder
	kEntity         // mapping: the builder of an entity
)

// value is what an expression holds; nil means that nothing is known. A value
// is shared by the names that hold it, so a change to it (an attached row, an
// item added to a list) is seen through each.
type value struct {
	kind kind

	ctxs []*dbContext // kContext, and the rows of an Entry
	sure bool         // the contexts are those the code names

	// kQuery
	recs  []*access // the sets it reads from; none for a list in memory
	elem  *value    // one item
	isSet bool      // a DbSet nothing was called on
	typed bool      // a DbSet known by its declared type: each mention is an access
	dict  bool      // a dictionary: elem is what its keys give

	// kObject
	super   bool     // written `base`: in is the base class
	outer   bool     // the type around a nested one, named by its members
	in      instance // in.typ is nil for a type the member does not define
	ent     *entity
	generic bool // its type is an open type parameter: param, when a type declares it
	param   typeParam
	bind    binding   // how the type parameter that is its type was bound
	tracked bool      // a loaded or attached row
	arg     *value    // in a repository function walked for a use: the caller's row that was passed
	was     *value    // of a name that keeps its written type: what it holds (uses.go)
	from    []*access // the sets it was loaded from

	row    *value // kEntry, kEntryPart, kEntryAll
	parts  map[string]*value
	order  []string // kParts: names in the order written
	result *value   // kFunc: what a call gives
	str    string   // kString, and the name of a kType
	of     *mapping // kEntity
}

// typeParam names a type parameter of a type.
type typeParam struct {
	of   *typ
	name string
}

func (v *value) is(k kind) bool { return v != nil && v.kind == k }

// untracked is v with rows that are not loaded rows.
func (v *value) untracked() *value { return v.track(false) }

func (v *value) track(on bool) *value { return v.trackOnce(on, map[*value]*value{}) }

// trackOnce visits a value that several names share once.
func (v *value) trackOnce(on bool, done map[*value]*value) *value {
	if v == nil {
		return nil
	}
	if w, ok := done[v]; ok {
		return w
	}
	w := *v
	done[v] = &w
	switch v.kind {
	case kObject:
		w.tracked = on && len(v.from) > 0
	case kQuery:
		w.elem = v.elem.trackOnce(on, done)
	case kParts:
		w.parts = make(map[string]*value, len(v.parts))
		for k, p := range v.parts {
			w.parts[k] = p.trackOnce(on, done)
		}
	}
	return &w
}

// copy is a value of its own, so that attaching one row marks no other.
func (v *value) copy() *value {
	if v == nil {
		return nil
	}
	w := *v
	return &w
}

func list(elem *value) *value { return &value{kind: kQuery, elem: elem} }

func union[T comparable](a, b []T) []T {
	out := slices.Clip(a)
	for _, x := range b {
		if !slices.Contains(out, x) {
			out = append(out, x)
		}
	}
	return out
}

// merge is a value that is a or b.
func merge(a, b *value) *value {
	switch {
	case a == nil:
		return b
	case b == nil || a == b:
		return a
	case a.is(kUnclear) || b.is(kUnclear) || a.is(kString) && b.is(kString) && a.str != b.str:
		return &value{kind: kUnclear}
	case a.kind != b.kind:
		if b.kind == kObject && !b.tracked {
			return a
		}
		return b
	}
	m := *b
	switch a.kind {
	case kContext:
		m.ctxs, m.sure = union(a.ctxs, b.ctxs), a.sure && b.sure
	case kQuery:
		m.recs, m.elem, m.isSet = union(a.recs, b.recs), merge(a.elem, b.elem), a.isSet && b.isSet
	case kObject:
		if a.ent != b.ent {
			if a.tracked && !b.tracked {
				return a
			}
			return b
		}
		m.tracked, m.from, m.bind = a.tracked || b.tracked, union(a.from, b.from), max(a.bind, b.bind)
	case kEntry, kEntryPart, kEntryAll:
		m.row = merge(a.row, b.row)
	}
	return &m
}

// maxText bounds the strings the reader puts together: no table name is near
// as long, and code can double a string again and again.
const maxText = 4096

// text is the parts joined to one string.
func text(parts ...string) *value {
	n := 0
	for _, p := range parts {
		n += len(p)
	}
	if n > maxText {
		return &value{kind: kUnclear}
	}
	return &value{kind: kString, str: strings.Join(parts, "")}
}

// either is a value that is a or b, where nil is a value nobody knows: a
// string is then no longer certain.
func either(a, b *value) *value {
	if a == nil && b.is(kString) || b == nil && a.is(kString) {
		return &value{kind: kUnclear}
	}
	return merge(a, b)
}

// access is one mention of a set, or one write that names none, and what the
// function does to it.
type access struct {
	line    int
	ent     *entity
	generic bool
	param   typeParam // of a generic one, when a type declares it
	closed  bool      // the closing class of the walk gives the entity
	named   bool      // the use the function is walked for gives the entity
	use     bool      // made by a repository function for the use at this place
	row     *value    // of a change of the caller's row: that row, as the caller sees it
	through []*typ    // of a use: the generic classes it went through
	stored  bool      // see onlyStored
	ctxs    []*dbContext
	sure    bool // the code names a set of these contexts
	raw     bool // raw SQL starts at the set
	read    mark // a query method that does not run it
	run     mark // a method that runs it, or iteration
	write   mark
	via     *member // the project method a write of its own goes through
	key     sinkKey
}

// of sets the entity of an access to that of a row.
func (a *access) of(row *value) {
	if row.is(kObject) {
		a.ent, a.generic, a.param = row.ent, row.generic, row.param
	}
	a.closed = row != nil && row.bind == bindClosed
	a.named = row != nil && row.bind == bindUse
}

// onlyStored reports a set that went to a member, was compared with null or is
// what an accessor gives, and nothing else: whatever uses that member makes the access (spec 015 FR-005).
func (a *access) onlyStored() bool { return a.stored && !a.touched() }

// stored marks the set v is; see onlyStored.
func stored(v *value) {
	if v.is(kQuery) && v.isSet {
		for _, a := range v.recs {
			a.stored = true
		}
	}
}

// touched reports that the function did something to the set.
func (a *access) touched() bool { return a.read.on || a.run.on || a.write.on || a.raw }

// mark says that something happened to a set, and in which project method when
// the function itself did nothing of the kind.
type mark struct {
	on     bool
	direct bool
	via    *member
}

func (m *mark) set(via *member) {
	m.on = true
	if via == nil {
		m.direct = true
	} else if m.via == nil {
		m.via = via
	}
}

func (m mark) through() *member {
	if m.direct {
		return nil
	}
	return m.via
}

// sink collects the accesses of one function.
type sink struct {
	recs   []*access
	byNode map[sinkKey]*access
	uses   map[*syntax.Node]*value // what the uses evaluated so far gave
}

type sinkKey struct {
	node *syntax.Node
	ent  *entity
	line int
	via  *member
}

func newSink() *sink { return &sink{byNode: map[sinkKey]*access{}, uses: map[*syntax.Node]*value{}} }

// at returns the access recorded for the key, or records a new one: a node
// that is looked at twice is still one mention.
func (s *sink) at(k sinkKey, a access) *access {
	if got := s.byNode[k]; got != nil {
		return got
	}
	a.key = k
	s.byNode[k] = &a
	s.recs = append(s.recs, &a)
	return &a
}

// env is one lexical scope.
type env struct {
	up    *env
	names map[string]*value
	types map[string]tref // the written types of names, for those of no value, such as an id
	// cond marks a block that may not run, or runs later: what it assigns to a
	// name outside is one of two values.
	cond bool
}

func newEnv(up *env, cond bool) *env { return &env{up: up, names: map[string]*value{}, cond: cond} }

func (e *env) get(name string) (*value, bool) {
	for ; e != nil; e = e.up {
		if v, ok := e.names[name]; ok {
			return v, true
		}
	}
	return nil, false
}

// typeOf is the written type of a name.
func (e *env) typeOf(name string) tref {
	for ; e != nil; e = e.up {
		if _, ok := e.names[name]; ok {
			return e.types[name]
		}
	}
	return tref{}
}

// declareAs is declare for a name with a written type.
func (e *env) declareAs(name string, v *value, t tref) {
	e.declare(name, v)
	if t.name != "" {
		if e.types == nil {
			e.types = map[string]tref{}
		}
		e.types[name] = t
	}
}

func (e *env) declare(name string, v *value) {
	if name != "" && name != "_" {
		e.names[name] = v
	}
}

// assign gives a declared name a new value and reports whether it is one.
func (e *env) assign(name string, v *value) bool {
	cond := false
	for ; e != nil; e = e.up {
		if old, ok := e.names[name]; ok {
			if cond {
				v = either(old, v)
			}
			e.names[name] = v
			return true
		}
		cond = cond || e.cond
	}
	return false
}
