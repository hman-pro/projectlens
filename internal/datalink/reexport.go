package datalink

import (
	"strings"

	"github.com/hman-pro/projectlens/internal/storage"
)

// maxReexportDepth caps how many re-exports one target is rewritten
// through (research R3).
const maxReexportDepth = 8

// ref is one place a call may land: a definition named name in module, with
// receiver recv. In member mode (any) recv "" means any non-empty receiver
// and a non-empty recv means that type or a type nested in it. exported
// marks a ref reached through a wildcard re-export: the definition must be
// one its module exports (a literal __all__ decides that).
type ref struct {
	module, recv, name string
	any, exported      bool
}

// parseTarget splits a stored target "<module>:<receiver chain>" into a ref
// for the called name; "m:*" is member mode.
func parseTarget(target, name, mode string) (ref, bool) {
	module, recv, ok := strings.Cut(target, ":")
	if !ok || module == "" {
		return ref{}, false
	}
	if recv == "*" {
		return ref{module: module, name: name, any: true}, true
	}
	if mode == modeMember {
		return ref{}, false // member mode only ever names "m:*"
	}
	return ref{module: module, recv: recv, name: name}, true
}

// reexports indexes Python re-exports by the importing module.
type reexports map[string][]storage.PythonReexport

func indexReexports(rs []storage.PythonReexport) reexports {
	out := reexports{}
	for _, r := range rs {
		out[r.Module] = append(out[r.Module], r)
	}
	return out
}

// expand returns the refs and every ref they rewrite to through the
// re-exports, breadth first, with a visited set (a cycle stops) and at
// most maxReexportDepth rewrites (FR-004, research R3).
func (rx reexports) expand(start []ref) []ref {
	seen := map[ref]bool{}
	var out []ref
	frontier := make([]ref, 0, len(start))
	for _, r := range start {
		if !seen[r] {
			seen[r] = true
			out = append(out, r)
			frontier = append(frontier, r)
		}
	}
	for depth := 1; depth <= maxReexportDepth && len(frontier) > 0; depth++ {
		var next []ref
		for _, r := range frontier {
			for _, n := range rx.rewrite(r) {
				if !seen[n] {
					seen[n] = true
					out = append(out, n)
					next = append(next, n)
				}
			}
		}
		frontier = next
	}
	return out
}

// rewrite applies one level of the module's re-exports to r. The name being
// looked up in the module is the receiver's first segment, or for a
// module-level function the called name; a member-mode ref without a
// receiver looks up every name the module re-exports.
func (rx reexports) rewrite(r ref) []ref {
	rows := rx[r.module]
	if len(rows) == 0 {
		return nil
	}
	head, rest, _ := strings.Cut(r.recv, ".")
	if r.recv == "" && !r.any {
		head = r.name
	}
	var out []ref
	for _, x := range rows {
		if x.Name == "*" {
			// from tm import *: the same lookup in tm, limited to what tm exports.
			n := r
			n.module, n.exported = x.TargetModule, true
			out = append(out, n)
			continue
		}
		if head != "" && x.Name != head {
			continue
		}
		if r.exported && strings.HasPrefix(x.Name, "_") {
			continue // a wildcard never carries a private name
		}
		if r.recv == "" && !r.any {
			// A module-level function, possibly renamed.
			out = append(out, ref{module: x.TargetModule, name: x.TargetName})
			continue
		}
		// A type (tm:T.rest) or a submodule (tm.T:rest) of the target module.
		out = append(out,
			ref{module: x.TargetModule, recv: joinDot(x.TargetName, rest), name: r.name, any: r.any},
			ref{module: x.TargetModule + "." + x.TargetName, recv: rest, name: r.name, any: r.any},
		)
	}
	return out
}

func joinDot(a, b string) string {
	switch {
	case a == "":
		return b
	case b == "":
		return a
	}
	return a + "." + b
}
