package syntax

import "sort"

// CanonicalizePartials picks the canonical part of every C# partial type,
// method and property across files (data-model.md § Symbol, roles; FR-011).
// Symbols with Partial set are grouped by Scip, which already carries the
// language scheme. In each group the part whose file path sorts first keeps
// Roles=1 (within one file, the first in source order) and every other part
// gets Roles=0. The symbols are updated in place. Ordinary members are left
// alone: their Scip already names the shared type descriptor.
//
// It returns, per partial Scip, the sorted, de-duplicated paths of every
// file holding a part, so the indexer can re-store all part files when any of
// them is new, changed or deleted.
func CanonicalizePartials(files []FileResult) map[string][]string {
	type partRef struct {
		path      string
		file, sym int
	}
	groups := make(map[string][]partRef)
	for fi := range files {
		for si := range files[fi].Symbols {
			s := &files[fi].Symbols[si]
			if !s.Partial || s.Scip == "" {
				continue
			}
			groups[s.Scip] = append(groups[s.Scip], partRef{path: files[fi].Path, file: fi, sym: si})
		}
	}

	out := make(map[string][]string, len(groups))
	for scip, parts := range groups {
		sort.SliceStable(parts, func(i, j int) bool { return parts[i].path < parts[j].path })
		paths := make([]string, 0, len(parts))
		for i, p := range parts {
			role := 0
			if i == 0 {
				role = 1
			}
			files[p.file].Symbols[p.sym].Roles = role
			if len(paths) == 0 || paths[len(paths)-1] != p.path {
				paths = append(paths, p.path)
			}
		}
		out[scip] = paths
	}
	return out
}
