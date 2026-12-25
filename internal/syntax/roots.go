package syntax

import (
	"fmt"
	"path"
	"strings"

	"github.com/hman-pro/projectlens/internal/config"
)

// importRoots are the declared import roots of one Python project
// (python.projects in the config).
type importRoots struct {
	dirs []string // repo-relative ("" for the repository root), in search order
	// regular holds, per root, the names a module file or a package with an
	// __init__.py on disk gives, indexed or not; Python takes one of these
	// before a plain folder.
	regular map[string]map[string]bool
	modules map[string]bool // the project's modules and packages, as repo-relative paths without .py
}

// startupModules are the standard library modules Python finds before it
// searches any import root: built in, or frozen into the interpreter. A local
// file of the same name at the top of a root is never imported.
var startupModules = map[string]bool{
	"_abc": true, "_codecs": true, "_collections": true, "_collections_abc": true, "_functools": true,
	"_imp": true, "_io": true, "_operator": true, "_signal": true, "_sitebuiltins": true, "_sre": true,
	"_stat": true, "_string": true, "_symtable": true, "_thread": true, "_tracemalloc": true,
	"_warnings": true, "_weakref": true, "abc": true, "atexit": true, "builtins": true, "codecs": true,
	"errno": true, "faulthandler": true, "gc": true, "genericpath": true, "io": true, "itertools": true,
	"marshal": true, "ntpath": true, "os": true, "posixpath": true, "runpy": true, "site": true,
	"stat": true, "sys": true, "time": true, "zipimport": true,
}

// DeclarePython adds the declared projects to the index. A declaration takes
// the place of a marker in the project's directory or in an import root.
// pyFiles are the repository's Python files (repo-relative, slash-separated).
// regular lists what a directory on disk offers an import ahead of a plain
// folder: its module files and its packages with an __init__.py, by name.
//
// The warnings name declared roots that hold no file of their project, which
// have no effect; a project none of whose roots holds one is an error.
func (idx *ProjectIndex) DeclarePython(projects []config.PythonProject, pyFiles []string, regular func(dir string) []string) (warnings []string, err error) {
	if len(projects) == 0 {
		return nil, nil
	}
	idx.roots = make(map[string]*importRoots, len(projects))
	for _, p := range projects {
		dir := cleanDir(path.Clean(p.Path))
		r := &importRoots{regular: map[string]map[string]bool{}, modules: map[string]bool{}}
		for _, root := range p.ImportRoots {
			d := cleanDir(path.Join(dir, root))
			r.dirs = append(r.dirs, d)
			r.regular[d] = map[string]bool{}
			for _, name := range regular(d) {
				r.regular[d][name] = true
			}
			delete(idx.python, d)
		}
		idx.roots[dir] = r
	}
	for dir := range idx.roots {
		idx.python[dir] = Project{Language: "python", Key: dir, Root: dir}
	}
	for _, f := range pyFiles {
		if r := idx.roots[idx.ProjectFor("python", f).Root]; r != nil && strings.HasSuffix(f, ".py") {
			r.modules[strings.TrimSuffix(strings.TrimSuffix(f, ".py"), "/__init__")] = true
		}
	}
	for i, p := range projects {
		r := idx.roots[cleanDir(path.Clean(p.Path))]
		empty := 0
		for j, d := range r.dirs {
			if !r.holds(d) {
				empty++
				warnings = append(warnings, fmt.Sprintf("python.projects[%d]: import root %q of %q holds no Python file of the project, so it has no effect: check its letter case, whether it is a symlink or skipped by the index patterns, and whether a packaging file or another declared path starts a project there", i, p.ImportRoots[j], p.Path))
			}
		}
		if empty == len(r.dirs) {
			return nil, fmt.Errorf("%s", warnings[len(warnings)-1])
		}
	}
	return warnings, nil
}

// holds reports whether a module of the project lies in directory d.
func (r *importRoots) holds(d string) bool {
	for m := range r.modules {
		if _, ok := under(m, d); ok {
			return true
		}
	}
	return false
}

// under returns p relative to directory dir ("" is the repository root), and
// whether p lies below it.
func under(p, dir string) (string, bool) {
	if dir == "" {
		return p, p != ""
	}
	return strings.CutPrefix(p, dir+"/")
}

// find looks an absolute import up as Python does: module (slash-separated)
// by its first segment in each root, in order. It returns the path the import
// stands for, and false for one that reaches no module of the project: a
// library's, or a local one the index does not hold. member is the name in
// `from module import member` ("" for none), which may be a module too.
func (r *importRoots) find(module, member string) (string, bool) {
	first, _, _ := strings.Cut(module, "/")
	if startupModules[first] {
		return "", false
	}
	for _, d := range r.dirs {
		if r.regular[d][first] {
			return path.Join(d, module), r.modules[path.Join(d, first)]
		}
	}
	// A plain folder counts only when the import reaches a module in it: a
	// folder of scripts named docker/ is not the docker library.
	for _, d := range r.dirs {
		if p := path.Join(d, module); r.modules[p] || member != "" && r.modules[path.Join(p, member)] {
			return p, true
		}
	}
	return "", false
}

// name is the module name of the module at path p: the longest dotted name an
// import reaches it by, so it does not depend on the order of the roots. A
// module no import reaches (it lies under no root, or an earlier root has the
// name) gets its path in the project behind a slash, which no import matches
// and no other module has.
func (r *importRoots) name(p, projectDir string) string {
	best := ""
	for _, d := range r.dirs {
		if rest, ok := under(p, d); ok && len(rest) > len(best) {
			if q, ok := r.find(rest, ""); ok && q == p {
				best = rest
			}
		}
	}
	if best == "" {
		rest, _ := under(p, projectDir)
		return "/" + strings.ReplaceAll(rest, "/", ".")
	}
	return strings.ReplaceAll(best, "/", ".")
}

// PythonImport returns the module name of what an absolute import in relPath
// names: module, or in `from module import member` maybe the module member of
// it ("" for none). What the project's import roots do not hold is a library's
// and comes back as written, as every import of an undeclared project does.
func (idx *ProjectIndex) PythonImport(relPath, module, member string) string {
	project := idx.ProjectFor("python", relPath)
	r := idx.roots[project.Root]
	if r == nil || module == "" {
		return module
	}
	p, ok := r.find(strings.ReplaceAll(module, ".", "/"), member)
	if !ok {
		return module
	}
	if !r.modules[p] && r.modules[path.Join(p, member)] {
		return strings.TrimSuffix(r.name(path.Join(p, member), project.Root), "."+member)
	}
	// A module the package does not have is named after the package.
	rest := ""
	for !r.modules[p] {
		rest = "." + path.Base(p) + rest
		p = path.Dir(p)
	}
	return r.name(p, project.Root) + rest
}
