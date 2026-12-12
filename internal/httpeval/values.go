package httpeval

// Pos is a position in a file: 1-based line, 0-based byte column of an
// argument's value.
type Pos struct{ Line, Col int }

// ArgRef is an argument value in a file.
type ArgRef struct {
	File string
	Pos  Pos
}

// ValueQuery asks for the values of the argument at Arg in File. Bind maps a
// parameter of the enclosing function to the call-site argument bound to it.
type ValueQuery struct {
	File string
	Arg  Pos
	Bind map[string]ArgRef
}

// PartKind says what a Part of a Value is.
type PartKind uint8

const (
	PartLit PartKind = iota
	PartLeaf
	PartOpaque
)

// Part is one piece of a Value: a literal, a named leaf or an opaque piece.
type Part struct {
	Kind PartKind
	Text string
	Call bool
}

// Value is one possible value of an argument, as parts in order.
type Value struct{ Parts []Part }

// ValueSet is the possible values of one argument. It mirrors the syntax
// resolver's set field for field; httpeval does not import it.
type ValueSet struct {
	Closed   bool
	Reason   string
	Values   []Value
	Form     string
	FormName string
	OwnLocal bool
}

// Reasons a ValueSet is open. The first five are the syntax resolver's.
const (
	ReasonUnknownBinding = "unknown_binding"
	ReasonLibraryCall    = "library_call"
	ReasonNoCallSite     = "no_call_site"
	ReasonTooManyValues  = "too_many_values"
	ReasonAmbiguousCall  = "ambiguous_call"
	ReasonGo             = "go"
)

// ValueSource answers value queries: one result per query, in order.
type ValueSource interface {
	ValueSets(qs []ValueQuery) []ValueSet
}

// attachValueSets queries src once for every caller that has a query and
// keeps the answers on the callers. A Go caller gets an open set with reason
// go; an unbindable caller already holds no_call_site. A nil src asks nothing.
func attachValueSets(callers []Caller, src ValueSource) {
	if src == nil { // no value sets at all, preset ones included
		for i := range callers {
			callers[i].vals = nil
		}
		return
	}
	var qs []ValueQuery
	var at []int
	for i := range callers {
		cl := &callers[i]
		switch {
		case cl.vals != nil:
		case cl.Language == "go":
			cl.vals = &ValueSet{Reason: ReasonGo}
		case cl.vq != nil:
			qs = append(qs, *cl.vq)
			at = append(at, i)
		}
	}
	if len(qs) == 0 {
		return
	}
	res := src.ValueSets(qs)
	for k, i := range at {
		if k < len(res) {
			callers[i].vals = &res[k]
		} else {
			callers[i].vals = &ValueSet{Reason: ReasonUnknownBinding} // a short answer never leaves a caller without a set
		}
	}
}
