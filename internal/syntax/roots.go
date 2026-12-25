package syntax

import (
	"path"
	"strings"

	"github.com/hman-pro/projectlens/internal/config"
)

// importRoots are the declared import roots of one Python project
// (python.projects in the config).
type importRoots struct {
	dirs []string // repo-relative ("" for the repository root), in search order
	// regular holds, per root, the names a module file or a package with an
	// __init__.py gives; Python takes one of these before a plain folder.
	regular map[string]map[string]bool
	modules map[string]bool // the project's modules and packages, as repo-relative paths without .py
}

// DeclarePython adds the declared projects to the index. A declaration takes
// the place of a marker in the same directory. pyFiles are the repository's
// Python files (repo-relative, slash-separated); what an import can reach is
// read from them.
func (idx *ProjectIndex) DeclarePython(projects []config.PythonProject, pyFiles []string) {
	if len(projects) == 0 {
		return
	}
	idx.roots = make(map[string]*importRoots, len(projects))
	for _, p := range projects {
		dir := cleanDir(path.Clean(p.Path))
		r := &importRoots{regular: map[string]map[string]bool{}, modules: map[string]bool{}}
		for _, root := range p.ImportRoots {
			d := cleanDir(path.Join(dir, root))
			r.dirs = append(r.dirs, d)
			r.regular[d] = map[string]bool{}
		}
		idx.python[dir] = Project{Language: "python", Key: dir, Root: dir}
		idx.roots[dir] = r
	}
	for _, f := range pyFiles {
		if r := idx.roots[idx.ProjectFor("python", f).Root]; r != nil && strings.HasSuffix(f, ".py") {
			r.add(f)
		}
	}
}

// add records what file f gives the imports of its project.
func (r *importRoots) add(f string) {
	module := strings.TrimSuffix(strings.TrimSuffix(f, ".py"), "/__init__")
	r.modules[module] = true
	for _, d := range r.dirs {
		if rest, ok := under(module, d); ok && !strings.Contains(rest, "/") && rest != "__init__" {
			r.regular[d][rest] = true
		}
	}
}

// under returns p relative to directory dir ("" is the repository root), and
// whether p lies below it.
func under(p, dir string) (string, bool) {
	if dir == "" {
		return p, p != ""
	}
	return strings.CutPrefix(p, dir+"/")
}

// base returns the directory the names of p start from: the outermost root
// above p, so a name never depends on the order of the roots, else the
// project's directory.
func (r *importRoots) base(p, projectDir string) string {
	base, found := projectDir, false
	for _, d := range r.dirs {
		if _, ok := under(p, d); ok && (!found || len(d) < len(base)) {
			base, found = d, true
		}
	}
	return base
}

// PythonImport returns the module name of what an absolute import in relPath
// names: module, or in `from module import member` maybe the module member of
// it ("" for none). The first segment is looked up in the import roots of the
// file's project, in order, as Python does. What no root holds is a library's
// and comes back as written, as every import of an undeclared project does.
func (idx *ProjectIndex) PythonImport(relPath, module, member string) string {
	project := idx.ProjectFor("python", relPath)
	r := idx.roots[project.Root]
	if r == nil || module == "" {
		return module
	}
	first, _, _ := strings.Cut(module, ".")
	file := strings.ReplaceAll(module, ".", "/")
	named := func(d string) string {
		p := path.Join(d, file)
		rel, _ := under(p, r.base(p, project.Root))
		return strings.ReplaceAll(rel, "/", ".")
	}
	for _, d := range r.dirs {
		if r.regular[d][first] {
			return named(d)
		}
	}
	// A plain folder counts only when the import reaches a module in it: a
	// folder of scripts named docker/ is not the docker library.
	for _, d := range r.dirs {
		if p := path.Join(d, file); r.modules[p] || member != "" && r.modules[path.Join(p, member)] {
			return named(d)
		}
	}
	return module
}
