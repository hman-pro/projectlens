package datalink

import (
	"encoding/json"
	"sort"
	"strings"

	"github.com/hman-pro/projectlens/internal/dataaccess"
	"github.com/hman-pro/projectlens/internal/storage"
)

const (
	classExtracted = dataaccess.ClassExtracted
	classInferred  = dataaccess.ClassInferred
	edgeReads      = "reads_table"
	edgeWrites     = "writes_table"
)

// Helper is one stored read or write of a container by a C#/Python symbol
// that may pass across a project boundary (FR-007, FR-008, FR-010).
type Helper struct {
	Repo, Language, Package, Receiver, Name, Scip string
	SymbolID                                      int64
	NodeID                                        int64 // the node's id in Repo's schema
	Node                                          storage.DataNode
	Direction                                     string // dataaccess.DirRead | DirWrite
	Class                                         string // extracted | inferred
	Hops                                          int    // 0 when extracted
	Via, ViaScip                                  string // inferred: the method that touches the container
}

// display is the helper's display name: "Receiver.Name" or "Name".
func (h Helper) display() string { return displayName(h.Receiver, h.Name) }

// touch is the method that touches the container: the helper line's own via
// when it is inferred, else the helper itself (research R6).
func (h Helper) touch() (via, viaScip string) {
	if h.Class == classInferred && h.Via != "" {
		return h.Via, h.ViaScip
	}
	return h.display(), h.Scip
}

func displayName(recv, name string) string {
	if recv != "" {
		return recv + "." + name
	}
	return name
}

// Helpers keeps the lines of one member that pass across (research R5
// step 2): a C#/Python symbol source, a read or write (never a reference),
// class extracted or inferred (never ambiguous), and fewer than MaxHops
// hops so the boundary hop still fits. An orm line never passes: only the
// code that makes the access is a reader or writer (spec 013 FR-013).
func Helpers(repo string, lines []storage.DataAccessLine) []Helper {
	var out []Helper
	for _, l := range lines {
		if l.Provenance == "orm" || l.SourceType != "symbol" || (l.Language != "python" && l.Language != "csharp") {
			continue
		}
		var dir string
		switch l.EdgeType {
		case edgeReads:
			dir = dataaccess.DirRead
		case edgeWrites:
			dir = dataaccess.DirWrite
		default:
			continue
		}
		if l.ConfidenceClass != classExtracted && l.ConfidenceClass != classInferred {
			continue
		}
		h := Helper{
			Repo: repo, Language: l.Language, Package: l.Package, Receiver: l.Receiver, Name: l.SymbolName,
			Scip: l.Scip, SymbolID: l.SourceID, NodeID: l.NodeID, Node: l.Node, Direction: dir, Class: l.ConfidenceClass,
		}
		if h.Class == classInferred {
			h.Hops = intProp(l.Properties["hops"])
			h.Via, _ = l.Properties["via"].(string)
			h.ViaScip, _ = l.Properties["via_scip"].(string)
		}
		if h.Hops >= dataaccess.MaxHops {
			continue
		}
		out = append(out, h)
	}
	return out
}

// intProp reads an integer edge property: float64 after a JSON round trip,
// an int when built in memory.
func intProp(v any) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case int64:
		return int(n)
	case json.Number:
		i, _ := n.Int64()
		return int(i)
	}
	return 0
}

// Names returns, per language, the names to fetch outbound calls and
// definitions for: the helpers' names plus every Python name a re-export
// chain connects to one of them (an alias a consumer may call it by).
func Names(helpers []Helper, reexports []storage.PythonReexport) map[string][]string {
	seed := map[string][]string{}
	for _, h := range helpers {
		seed[h.Language] = append(seed[h.Language], h.Name)
	}
	return ExpandNames(seed, reexports)
}

// ExpandNames closes the Python names over the re-exports (a renaming
// `from m import a as b` connects a and b, in both directions) and returns
// every language's names sorted and unique. The forward walk (research R8)
// calls it with the outbound calls' names.
func ExpandNames(names map[string][]string, reexports []storage.PythonReexport) map[string][]string {
	out := map[string][]string{}
	for lang, ns := range names {
		set := map[string]bool{}
		for _, n := range ns {
			set[n] = true
		}
		if lang == "python" {
			for changed := true; changed; {
				changed = false
				for _, r := range reexports {
					if r.Name == "*" || r.Name == r.TargetName {
						continue
					}
					if set[r.Name] != set[r.TargetName] {
						set[r.Name], set[r.TargetName], changed = true, true, true
					}
				}
			}
		}
		list := make([]string, 0, len(set))
		for n := range set {
			list = append(list, n)
		}
		sort.Strings(list)
		out[lang] = list
	}
	return out
}

// CallNames returns, per language, the names to fetch definitions for when
// counting the calls that match no definition (research R7): each call's
// name, and for a qualified call the type its targets name (the last
// segment of the receiver chain), so the count can tell a type the
// workspace defines from one that only shares its namespace. Closed over
// the re-exports like ExpandNames.
func CallNames(calls []storage.OutboundCallRow, reexports []storage.PythonReexport) map[string][]string {
	names := map[string][]string{}
	for _, c := range calls {
		names[c.Language] = append(names[c.Language], c.Name)
		if c.Mode != modeQualified {
			continue
		}
		for _, t := range c.Targets {
			_, recv, ok := strings.Cut(t, ":")
			if !ok || recv == "" || recv == "*" {
				continue
			}
			if i := strings.LastIndex(recv, "."); i >= 0 {
				recv = recv[i+1:]
			}
			names[c.Language] = append(names[c.Language], recv)
		}
	}
	return ExpandNames(names, reexports)
}

// PinNames returns, per language, the names to fetch definitions for so
// Link can tell whether a qualified call pins the member-mode fallback
// recorded at its call site (T026 I-1): CallNames of those qualified calls
// only. Empty when no call has a fallback.
func PinNames(calls []storage.OutboundCallRow, reexports []storage.PythonReexport) map[string][]string {
	fallback := map[site]bool{}
	for _, c := range calls {
		if c.Mode == modeMember {
			fallback[siteOf(c)] = true
		}
	}
	var pinning []storage.OutboundCallRow
	for _, c := range calls {
		if c.Mode == modeQualified && fallback[siteOf(c)] {
			pinning = append(pinning, c)
		}
	}
	if len(pinning) == 0 {
		return nil
	}
	return CallNames(pinning, reexports)
}

// site is one call site: a qualified call and its member-mode fallback
// share it.
type site struct {
	sourceType string
	sourceID   int64
	line       int
	name       string
}

func siteOf(c storage.OutboundCallRow) site {
	return site{c.SourceType, c.SourceID, c.Line, c.Name}
}
