package syntax

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"path"
	"slices"
	"sort"
	"strings"

	"github.com/hman-pro/projectlens/internal/config"
)

// Offer is what a name at the top of a directory on disk gives a Python import.
type Offer int

const (
	OffersNothing Offer = iota
	OffersFolder        // a plain folder, taken only when nothing else has the name
	OffersModule        // a module file
	OffersPackage       // a folder with an __init__.py, taken before a module file
)

// importRoots are the declared import roots of one Python project
// (python.projects in the config).
type importRoots struct {
	dirs []string // repo-relative ("" for the repository root), in search order
	// offers holds what directories on disk offer an import by name, indexed or
	// not. It has the roots, every directory with a module of the project below
	// it, and those that share a name with one of these in another root
	// (listShared).
	offers   map[string]map[string]Offer
	modules  map[string]bool // the project's modules and packages, as repo-relative paths without .py
	packages map[string]bool // those of modules that are an __init__.py
}

// startupModules are the standard library modules Python finds before it
// searches any import root: built in, or frozen into the interpreter. A local
// file of the same name at the top of a root is never imported.
var startupModules = map[string]bool{
	"_abc": true, "_ast": true, "_codecs": true, "_collections": true, "_collections_abc": true,
	"_functools": true, "_imp": true, "_io": true, "_locale": true, "_operator": true, "_signal": true, "_sitebuiltins": true, "_sre": true,
	"_stat": true, "_string": true, "_symtable": true, "_thread": true, "_tracemalloc": true,
	"_warnings": true, "_weakref": true, "abc": true, "atexit": true, "builtins": true, "codecs": true,
	"errno": true, "faulthandler": true, "gc": true, "genericpath": true, "io": true, "itertools": true,
	"marshal": true, "ntpath": true, "os": true, "posix": true, "posixpath": true, "pwd": true, "runpy": true, "site": true,
	"stat": true, "sys": true, "time": true, "zipimport": true,
}

// DeclarePython adds the declared projects to the index. A declaration takes
// the place of a marker in the project's directory or in an import root.
// pyFiles are the repository's Python files (repo-relative, slash-separated).
// list reads what a directory on disk offers an import by name.
//
// The warnings name declared roots that hold no file of their project, which
// have no effect; a project none of whose roots holds one is an error.
func (idx *ProjectIndex) DeclarePython(projects []config.PythonProject, pyFiles []string, list func(dir string) map[string]Offer) (warnings []string, err error) {
	if len(projects) == 0 {
		return nil, nil
	}
	idx.roots = make(map[string]*importRoots, len(projects))
	for _, p := range projects {
		dir := cleanDir(path.Clean(p.Path))
		r := &importRoots{offers: map[string]map[string]Offer{}, modules: map[string]bool{}, packages: map[string]bool{}}
		for _, root := range p.ImportRoots {
			d := cleanDir(path.Join(dir, root))
			r.dirs = append(r.dirs, d)
			r.offers[d] = list(d)
			delete(idx.python, d)
		}
		idx.roots[dir] = r
	}
	for dir := range idx.roots {
		idx.python[dir] = Project{Language: "python", Key: dir, Root: dir}
	}
	for _, f := range pyFiles {
		project := idx.ProjectFor("python", f).Root
		r := idx.roots[project]
		if r == nil || !strings.HasSuffix(f, ".py") {
			continue
		}
		module, isPackage := strings.CutSuffix(strings.TrimSuffix(f, ".py"), "/__init__")
		r.modules[module] = true
		if isPackage {
			r.packages[module] = true
		}
		for d := cleanDir(path.Dir(f)); ; d = cleanDir(path.Dir(d)) {
			if r.offers[d] == nil {
				r.offers[d] = list(d)
			}
			if d == project || d == "" {
				break
			}
		}
	}
	for i, p := range projects {
		r := idx.roots[cleanDir(path.Clean(p.Path))]
		r.listShared(r.dirs, list)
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

// listShared lists the plain folders below dirs that Python searches together
// with a listed one of the same name: what they hold can hide its modules.
func (r *importRoots) listShared(dirs []string, list func(string) map[string]Offer) {
	if len(dirs) < 2 {
		return
	}
	folders := map[string][]string{}
	for _, d := range dirs {
		for name, o := range r.offers[d] {
			if o == OffersFolder {
				folders[name] = append(folders[name], path.Join(d, name))
			}
		}
	}
	names := slices.Sorted(maps.Keys(folders)) // nested roots: one listing can decide another
	for _, name := range names {
		same := folders[name]
		if !slices.ContainsFunc(same, func(d string) bool { return r.offers[d] != nil }) {
			continue
		}
		for _, d := range same {
			if r.offers[d] == nil {
				r.offers[d] = list(d)
			}
		}
		r.listShared(same, list)
	}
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

// find looks an absolute import up as Python does: segment by segment, where a
// module file or a package wins over plain folders, and plain folders of one
// name in several roots are searched together. module is slash-separated. It
// returns the path the import stands for, and false for one that reaches no
// module of the project: a library's, or a local one the index does not hold.
// member is the name in `from module import member` ("" for none), which may be
// a module too.
func (r *importRoots) find(module, member string) (string, bool) {
	segs := strings.Split(module, "/")
	if startupModules[segs[0]] {
		return "", false
	}
	dirs, inPackage := r.dirs, false
	for i, seg := range segs {
		at, plain := r.step(dirs, seg)
		switch {
		case at != "":
			if !r.holdsAt(at) || !r.packages[at] && i < len(segs)-1 {
				return "", false // not the project's, or a module file, which holds no module
			}
			dirs, inPackage = []string{at}, true
		case len(plain) > 0:
			dirs = plain
		case inPackage: // a module the package does not have
			return path.Join(append([]string{dirs[0]}, segs[i:]...)...), true
		default:
			return "", false
		}
	}
	if r.modules[dirs[0]] {
		return dirs[0], true
	}
	if member != "" { // from folder import member
		if at, _ := r.step(dirs, member); at != "" {
			return path.Dir(at), r.holdsAt(at)
		}
	}
	// A plain folder counts only when the import reaches a module in it: a
	// folder of scripts named docker/ is not the docker library.
	return dirs[0], inPackage
}

// step looks one name up in dirs: the module file or package that has it, else
// the plain folders of that name.
func (r *importRoots) step(dirs []string, name string) (at string, plain []string) {
	for _, d := range dirs {
		if r.offers[d][name] > OffersFolder {
			return path.Join(d, name), nil
		}
		if p := path.Join(d, name); r.offers[p] != nil {
			plain = append(plain, p)
		}
	}
	return "", plain
}

// holdsAt reports whether what Python takes at path p is a module of the
// project, and not a package the index does not hold beside a module file.
func (r *importRoots) holdsAt(p string) bool {
	if r.offers[cleanDir(path.Dir(p))][path.Base(p)] == OffersPackage {
		return r.packages[p]
	}
	return r.modules[p]
}

// Unreached starts the name of a module no import reaches. It is a segment of
// its own, so what reads the segments of a name (a Django app label) still can.
const Unreached = "/"

// name is the module name of the module at path p: the longest name an import
// reaches it by, so that every other one is a suffix of it and the order of the
// roots does not matter. A module no import reaches (it lies under no root, or
// something else has the name) gets its path in the project behind the Unreached
// segment.
func (r *importRoots) name(p, projectDir string) string {
	best := ""
	for _, d := range r.dirs {
		rest, ok := under(p, d)
		if !ok || len(rest) <= len(best) || strings.Contains(rest, ".") {
			continue
		}
		if q, ok := r.find(rest, ""); ok && q == p {
			best = rest
		}
	}
	if best == "" {
		return r.pathName(p, projectDir)
	}
	return strings.ReplaceAll(best, "/", ".")
}

// pathName is the name of a module no import reaches. A folder beside a module
// file of its name is marked, for x.y is then a name in x.py and not x/y.py.
func (r *importRoots) pathName(p, projectDir string) string {
	rest, ok := under(p, projectDir)
	if !ok || p == projectDir || rest == "." {
		return Unreached // the project's own __init__.py
	}
	name, dir := Unreached, projectDir
	segs := strings.Split(rest, "/")
	for i, seg := range segs {
		dir = path.Join(dir, seg)
		if name += "."; i < len(segs)-1 && r.modules[dir] && !r.packages[dir] {
			name += "/"
		}
		name += seg
	}
	return name
}

// fileName is the module name of file rel, relative to the project's directory.
func (r *importRoots) fileName(rel, projectDir string) string {
	module := strings.TrimSuffix(rel, ".py")
	if module == "__init__" {
		return Unreached
	}
	module = strings.TrimSuffix(module, "/__init__")
	p := path.Join(projectDir, module)
	if module+".py" == rel && r.offers[cleanDir(path.Dir(p))][path.Base(p)] == OffersPackage {
		// x.py beside the package x/, which has the name.
		return r.pathName(path.Dir(p), projectDir) + "./" + path.Base(p)
	}
	return r.name(p, projectDir)
}

// importName is the module name of what is at path p, or with member of the
// package at p from which member is imported: "" when member is a module at the
// top of a root. ok is false when p leads to no module of the project.
func (r *importRoots) importName(p, member, projectDir string) (name string, ok bool) {
	if m := path.Join(p, member); member != "" && r.holdsAt(m) && (r.packages[p] || !r.modules[p]) {
		if n := r.name(m, projectDir); n != member {
			return strings.TrimSuffix(n, "."+member), true
		}
		return "", true
	}
	// A module the package does not have is named after the package.
	rest := ""
	for !r.modules[p] {
		if p == projectDir || p == "." {
			return "", false
		}
		rest = "." + path.Base(p) + rest
		p = path.Dir(p)
	}
	return r.name(p, projectDir) + rest, true
}

// PythonImports returns how the imports of file relPath are named (see
// FileContext.Import), or nil when its project is not declared.
func (idx *ProjectIndex) PythonImports(relPath string) func(module, member string) string {
	project := idx.ProjectFor("python", relPath).Root
	r := idx.roots[project]
	if r == nil {
		return nil
	}
	return func(module, member string) string {
		if strings.HasPrefix(module, ".") {
			return r.relative(relPath, module, member, project)
		}
		if p, ok := r.find(strings.ReplaceAll(module, ".", "/"), member); ok {
			if n, ok := r.importName(p, member, project); ok {
				return n
			}
		}
		return module
	}
}

// relative names a relative import (".a", "..", "...a.b") of file relPath. It
// starts at the package the file is imported as, whose modules may lie in
// another root; for a file no import reaches, or one that climbs above its
// root, at the file's own directory.
func (r *importRoots) relative(relPath, module, member, project string) string {
	sub := strings.TrimLeft(module, ".")
	up := len(module) - len(sub) - 1
	sub = strings.ReplaceAll(sub, ".", "/")

	rel, _ := under(relPath, project)
	own := strings.Split(r.fileName(rel, project), ".")
	if path.Base(relPath) != "__init__.py" {
		own = own[:len(own)-1]
	}
	if len(own) > up && own[0] != Unreached {
		full := path.Join(path.Join(own[:len(own)-up]...), sub)
		if p, ok := r.find(full, member); ok {
			if n, ok := r.importName(p, member, project); ok {
				return n
			}
		}
		// Python takes a module the index does not hold, or none: the one in
		// the file's own directory may be hidden.
		return strings.ReplaceAll(full, "/", ".")
	}
	dir := path.Dir(relPath)
	for ; up > 0 && cleanDir(dir) != project; up-- {
		dir = path.Dir(dir)
	}
	p := cleanDir(path.Join(dir, sub))
	if n, ok := r.importName(p, member, project); ok {
		return n
	}
	return r.pathName(p, project)
}

// PythonLayout is a digest of what decides the imports of the declared
// projects: it changes with a file that hides a module even when that file is
// not indexed. It is empty when nothing is declared.
func (idx *ProjectIndex) PythonLayout() string {
	if len(idx.roots) == 0 {
		return ""
	}
	var lines []string
	for project, r := range idx.roots {
		for dir, names := range r.offers {
			for n, o := range names {
				if o > OffersFolder {
					lines = append(lines, fmt.Sprintf("%s\x00%s\x00%s\x00%d", project, dir, n, o))
				}
			}
		}
		for m := range r.modules {
			lines = append(lines, project+"\x00"+m)
		}
	}
	sort.Strings(lines)
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return hex.EncodeToString(sum[:8])
}
