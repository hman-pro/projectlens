package dataaccess

import "github.com/hman-pro/projectlens/internal/syntax"

// Excluded lists the definitions that spec 003's data exclusion removes from
// recognition, keyed by SCIP id: every symbol of a file matching
// exclude.paths, every symbol in an exclude.modules module or an
// exclude.classes class, and every symbol of a file that defines a declared
// catalog. It applies the same rules as Recognise, so a definition that
// Recognise skips is exactly one that cross-repo linking must not target or
// pass access through (spec 004 R4). A SCIP id declared by several files
// (partial classes) is excluded when any declaring file excludes it.
func Excluded(files []syntax.FileResult, decl *Compiled) map[string]bool {
	r := &recogniser{decl: decl, matched: map[string]bool{}}
	out := map[string]bool{}
	for i := range files {
		f := &files[i]
		pathHit := r.pathExcluded(f.Path)
		var fc *fileCtx
		if !pathHit {
			fc = newFileCtx(f)
			fc.catalogFile = r.definesCatalog(fc)
		}
		for j, s := range f.Symbols {
			if s.Scip != "" && (pathHit || r.skip(fc, j)) {
				out[s.Scip] = true
			}
		}
	}
	return out
}

// ExcludedFiles lists, keyed by path, the files whose module-level code is
// excluded from recognition: a file matching exclude.paths, a declared
// catalog's file, or a file in an exclude.modules module. Outbound calls and
// re-exports found in such a file are dropped like the symbols Excluded lists.
func ExcludedFiles(files []syntax.FileResult, decl *Compiled) map[string]bool {
	r := &recogniser{decl: decl, matched: map[string]bool{}}
	out := map[string]bool{}
	for i := range files {
		f := &files[i]
		if r.pathExcluded(f.Path) {
			out[f.Path] = true
			continue
		}
		fc := newFileCtx(f)
		fc.catalogFile = r.definesCatalog(fc)
		if r.skip(fc, -1) {
			out[f.Path] = true
		}
	}
	return out
}
