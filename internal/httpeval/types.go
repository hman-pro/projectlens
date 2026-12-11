// Package httpeval evaluates how well HTTP client calls can be linked to the
// server endpoints they reach across services. It is read-only: it reads the
// index and member checkouts and writes nothing to ProjectLens storage.
// It imports no tree-sitter or cgo package.
package httpeval

import (
	"fmt"
	"strings"
	"time"
)

// TopLevel names code that sits outside every symbol.
const TopLevel = "<top-level>"

// ShortlistSize is the maximum number of candidates in a Question.
const ShortlistSize = 20

// FileText is an indexed source file with its checkout text.
type FileText struct {
	Member, Path, Language string
	Lines                  []string
	Symbols                []SymbolSpan
}

// SymbolSpan is one symbol's line range (1-based, inclusive). Scip is the
// symbol's SCIP id ("" when the index has none): stable across re-indexes,
// unlike ID.
type SymbolSpan struct {
	ID              int64
	Name, Signature string
	Start, End      int
	Scip            string
}

// Enclosing returns the innermost symbol span containing line.
func (f FileText) Enclosing(line int) (SymbolSpan, bool) {
	var best SymbolSpan
	found := false
	for _, s := range f.Symbols {
		if line < s.Start || line > s.End {
			continue
		}
		if !found || s.End-s.Start < best.End-best.Start ||
			(s.End-s.Start == best.End-best.Start && s.Start > best.Start) {
			best, found = s, true
		}
	}
	return best, found
}

// ConfigValue is one tracked config key/value after filtering.
type ConfigValue struct {
	Member, File string
	Line         int
	Key, Value   string
}

// CallSite is one call to a function, from the call graph.
type CallSite struct {
	Member string
	Caller SymbolSpan
	File   string
	Line   int
	// Ambiguous: the call edge into the wrapper is `ambiguous` (the call
	// may reach another candidate of the name instead).
	Ambiguous bool
}

// Ref locates a candidate in a member's file.
type Ref struct {
	Member, File string
	Line         int
}

// ID is the candidate id member:file:line.
func (r Ref) ID() string { return fmt.Sprintf("%s:%s:%d", r.Member, r.File, r.Line) }

// Endpoint is a server route candidate. Template and Handler are raw source
// text, used for matching; ShownTemplate and ShownHandler are their display
// forms, redacted once where endpoints are extracted (Assemble), and are what
// prompts and files show.
type Endpoint struct {
	Ref
	Language, Method, Template, Norm, Handler string
	ShownTemplate, ShownHandler               string
	// router is the last name segment of the receiver the route was registered
	// on; unexported so it never reaches output. Empty for Django and Go.
	router string
	// byArg: Handler names a function passed as an argument (Go, Python
	// add_api_route), so its symbol must match uniquely. anon: Handler is
	// "<enclosing function>:<METHOD>" for an inline Go handler, whose symbol
	// is the enclosing function.
	byArg, anon bool
}

// RawCall is one client call found in source.
type RawCall struct {
	Ref
	Language, Method, URLExpr string
	Symbol                    SymbolSpan
	TopLevel                  bool
	urlPos                    Pos // where the URL argument's value starts in File
}

// WrapperSite is the raw call a wrapper caller came through. SnippetStart is
// the line number of Snippet's first line. SymbolScip is the wrapper symbol's
// SCIP id.
type WrapperSite struct {
	Ref
	Symbol, Param, URLExpr, Snippet string
	SnippetStart                    int
	SymbolScip                      string
}

// Caller is a raw call (Wrapper nil) or a wrapper call site. SnippetStart is
// the line number of Snippet's first line. SymbolScip is the SCIP id of the
// enclosing symbol named by Symbol ("" for top-level code). A prepared Caller
// is stored as JSON: its exported fields round-trip, its unexported state is
// dropped and Res stands in for it. That JSON is the stored facts format, so
// renaming or retyping an exported field (here or in Ref, WrapperSite or
// Resolution) requires bumping ExtractorVersion.
type Caller struct {
	Ref
	Language, Method, URLExpr, Symbol, Snippet string
	SnippetStart                               int
	SymbolScip                                 string
	Wrapper                                    *WrapperSite
	// Res is the caller's URL resolution against its own member's config
	// values, set by PrepareCallers at extraction. When set, every reader
	// after extraction (Shortlist, Rules, Assemble, the prompt) uses it
	// instead of the unexported state below, so a stored Caller decides
	// the same without the member's source.
	Res      *Resolution         `json:"res,omitempty"`
	consts   *pathConsts         // the caller member's path constants; nil is empty
	locals   map[string][]string // bare local names in the URL expression to the literal path texts of their one assignment; scoring only
	scope    nameScope           // where names in URLExpr are read: the call's enclosing function and class
	wscope   nameScope           // the same for names in Wrapper.URLExpr (the wrapper's raw call)
	fn       fnInfo              // the function holding the call (for a wrapper caller, the call site's), for path-source classification
	vq       *ValueQuery         // the value-set query of a C#/Python caller; nil for Go and unbindable callers
	valParts []part              // set only on the copy prepare resolves a value-set value with: the value's parts replace those of URLExpr
	vals     *ValueSet           // the value set src answered, or the open set of a Go or unbindable caller
}

// Resolution is a caller's URL resolution against its own member's config
// values, computed once at extraction (PrepareCallers) so a Caller can be
// stored and decided on without the member's source.
type Resolution struct {
	Full     string   `json:"full,omitempty"`     // joined URL before normalisation; "" when it does not resolve (host check off)
	Host     string   `json:"host,omitempty"`     // lower-cased absolute host in Full, "" when Full is not absolute
	Segments []string `json:"segments,omitempty"` // sorted literal segments Shortlist scores with (callerSegments result)
	Tail     string   `json:"tail,omitempty"`     // pathTail result; "" when none

	// State says how much of the path the extractor knows: StateResolved
	// (Full is set), StatePartial (only literal Segments) or StateUnresolved.
	State string `json:"state,omitempty"`
	// Pattern is the caller's path with "*" for every opaque part, no scheme,
	// host, query or fragment (see MayReach); "" when resolved. An empty
	// Pattern means "*".
	Pattern string `json:"pattern,omitempty"`
	// Source and SourceName classify the first opaque part of an unresolved
	// call (Source* constants): "" when resolved. SourceName is an identifier
	// already visible in URLExpr, "" when there is none.
	Source     string `json:"source,omitempty"`
	SourceName string `json:"source_name,omitempty"`
	// BaseKey is the config key the leading variable resolved through; BaseHost
	// the lower-cased host (no port) of the URL's absolute base, whether it is
	// a literal or a config value. Both are "" when there is none.
	BaseKey  string `json:"base_key,omitempty"`
	BaseHost string `json:"base_host,omitempty"`

	// The fields below come from the caller's value set (spec 011); all are
	// empty for facts of extractor version 2 and for a caller extracted without
	// value sets.

	// Closed: the value set is closed, Values lists its values and Patterns
	// their sorted, deduplicated, redacted patterns. An open set has
	// OpenReason (a Reason* constant) and keeps the text-rule fields above.
	Closed     bool       `json:"closed,omitempty"`
	Values     []ValueRes `json:"values,omitempty"`
	Patterns   []string   `json:"patterns,omitempty"`
	OpenReason string     `json:"open_reason,omitempty"`
	// OwnLocal: every value comes from literals, leaves and own-function locals.
	OwnLocal bool `json:"own_local,omitempty"`
	// ValueSets: the caller was extracted with a ValueSource.
	ValueSets bool `json:"value_sets,omitempty"`
}

// ValueRes is one value of a closed value set, resolved by the text rules.
type ValueRes struct {
	Full     string   `json:"full,omitempty"`
	Host     string   `json:"host,omitempty"`
	Segments []string `json:"segments,omitempty"`
	Tail     string   `json:"tail,omitempty"`
	Pattern  string   `json:"pattern,omitempty"`
}

// Path states of a Resolution.
const (
	StateResolved   = "resolved"
	StateSeveral    = "several"
	StatePartial    = "partial"
	StateUnresolved = "unresolved"
)

// Path sources of an unresolved Resolution.
const (
	SourceParameter  = "parameter"
	SourceLocal      = "local"
	SourceField      = "field"
	SourceCallResult = "call_result"
	SourceUnknown    = "unknown"
)

// pathState derives the state of a resolution that lacks one (facts of
// extractor version 1) from Full and Segments.
func (r *Resolution) pathState() string {
	switch {
	case r.Full != "" && relativeFull(r.Full):
		return StatePartial // the base the client adds at run time is unknown
	case r.Full != "":
		return StateResolved
	case len(r.Segments) > 0:
		return StatePartial
	}
	return StateUnresolved
}

// Question asks a Decider to pick the endpoint a caller reaches.
type Question struct {
	Caller     Caller
	Config     []ConfigValue
	Candidates []Endpoint

	// resolved is the redacted path the rules decider would resolve for the
	// caller, computed from the full config before input fitting; empty when
	// the path does not resolve. resolvedMode says how: strict, host-unchecked
	// (resolvedUnchecked) or only the tail after an unresolved base
	// (resolvedTail). The rules decider ignores these fields.
	resolved     string
	resolvedMode resolvedMode
}

// LineRef is evidence cited by a decider.
type LineRef struct {
	File       string
	Start, End int
}

// Answer is a decider's response.
type Answer struct {
	Choice   string
	Probs    map[string]float64
	Evidence []LineRef
	Latency  time.Duration
	Err      error
}

// resolvedMode records how Question.resolved was obtained.
type resolvedMode int

const (
	resolvedStrict    resolvedMode = iota // the path the rules decider uses
	resolvedUnchecked                     // host check off; base URL not confirmed
	resolvedTail                          // only the part after an unresolved base
)

// relativeFull reports whether a joined path has neither a leading "/" nor a
// scheme: relative to a base the code does not show (research R1).
func relativeFull(full string) bool {
	return !strings.HasPrefix(full, "/") && !strings.Contains(full, "://")
}

// relativePattern is the pattern of a relative Full: "*/" and the path with
// each "{}" as "*", query and fragment dropped.
func relativePattern(full string) string {
	if i := strings.IndexAny(full, "?#"); i >= 0 {
		full = full[:i]
	}
	return "*/" + strings.ReplaceAll(full, "{}", "*")
}
