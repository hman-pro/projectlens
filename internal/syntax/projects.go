package syntax

import (
	"path"
	"sort"
	"strings"
)

// Project bounds name resolution for one language (data-model.md § Project).
// It is derived at runtime from project marker files and never stored.
type Project struct {
	// Language is "go", "csharp" or "python".
	Language string
	// Key identifies the project: the .csproj's repo-relative path for C#, the
	// root directory for Python, and "" for Go and the implicit root project.
	Key string
	// Root is the repo-relative directory that holds the marker ("" for the
	// repo root and the implicit root project).
	Root string
	// IsTest reports a C# test project (research R10). Always false for other
	// languages, whose test rules are path-based.
	IsTest bool
}

// ProjectIndex maps directories to the projects whose marker they hold. Build
// it once per census with BuildProjectIndex.
type ProjectIndex struct {
	csharp map[string]Project // keyed by directory
	python map[string]Project // keyed by directory
}

// Python project markers (research R9).
var pythonMarkers = map[string]bool{
	"pyproject.toml": true,
	"setup.py":       true,
	"setup.cfg":      true,
}

// Substrings in a .csproj that mark a test project (research R10), lower case.
var testProjectRefs = []string{"xunit", "nunit", "mstest", "microsoft.net.test.sdk"}

// IsProjectMarker reports whether the repo-relative path names a project
// marker file the census should collect (*.csproj, pyproject.toml, setup.py,
// setup.cfg).
func IsProjectMarker(relPath string) bool {
	base := path.Base(relPath)
	return strings.HasSuffix(base, ".csproj") || pythonMarkers[base]
}

// BuildProjectIndex builds the project index from marker file paths
// (repo-relative, slash-separated). readFile reads a marker by that same path;
// it is used only to classify .csproj files as test projects, and a read error
// leaves the project classified as non-test.
func BuildProjectIndex(markers []string, readFile func(string) ([]byte, error)) *ProjectIndex {
	idx := &ProjectIndex{
		csharp: make(map[string]Project),
		python: make(map[string]Project),
	}
	sorted := append([]string(nil), markers...)
	sort.Strings(sorted)

	for _, m := range sorted {
		dir := cleanDir(path.Dir(m))
		base := path.Base(m)
		switch {
		case strings.HasSuffix(base, ".csproj"):
			if _, taken := idx.csharp[dir]; taken {
				continue // first .csproj by sort order owns the directory
			}
			idx.csharp[dir] = Project{
				Language: "csharp",
				Key:      m,
				Root:     dir,
				IsTest:   isTestCsproj(m, readFile),
			}
		case pythonMarkers[base]:
			idx.python[dir] = Project{Language: "python", Key: dir, Root: dir}
		}
	}
	return idx
}

// ProjectFor returns the project that owns relPath for lang: the nearest
// ancestor directory holding that language's marker, or the implicit root
// project when there is none. Go is always one repo-wide project.
func (idx *ProjectIndex) ProjectFor(lang, relPath string) Project {
	var byDir map[string]Project
	switch lang {
	case "csharp":
		byDir = idx.csharp
	case "python":
		byDir = idx.python
	}
	if byDir != nil {
		dir := cleanDir(path.Dir(relPath))
		for {
			if p, ok := byDir[dir]; ok {
				return p
			}
			if dir == "" {
				break
			}
			dir = cleanDir(path.Dir(dir))
		}
	}
	return Project{Language: lang}
}

// PythonModulePath returns the dotted module path of a Python file: its path
// relative to its project root (or to <root>/src when the file is under it),
// without the .py extension. An __init__.py maps to its package path.
func (idx *ProjectIndex) PythonModulePath(relPath string) string {
	root := idx.ProjectFor("python", relPath).Root
	rel := relPath
	if root != "" {
		rel = strings.TrimPrefix(relPath, root+"/")
	}
	if strings.HasPrefix(rel, "src/") {
		rel = strings.TrimPrefix(rel, "src/")
	}
	rel = strings.TrimSuffix(rel, ".py")
	if rel == "__init__" {
		return ""
	}
	rel = strings.TrimSuffix(rel, "/__init__")
	return strings.ReplaceAll(rel, "/", ".")
}

// isTestCsproj applies research R10: the project name ends in .Tests or .Test,
// or the file references a test framework (case-insensitive).
func isTestCsproj(csproj string, readFile func(string) ([]byte, error)) bool {
	name := strings.ToLower(strings.TrimSuffix(path.Base(csproj), ".csproj"))
	if strings.HasSuffix(name, ".tests") || strings.HasSuffix(name, ".test") {
		return true
	}
	if readFile == nil {
		return false
	}
	content, err := readFile(csproj)
	if err != nil {
		return false
	}
	lower := strings.ToLower(string(content))
	for _, ref := range testProjectRefs {
		if strings.Contains(lower, ref) {
			return true
		}
	}
	return false
}

// cleanDir normalises path.Dir output so the repo root is "".
func cleanDir(d string) string {
	if d == "." || d == "/" {
		return ""
	}
	return d
}

// ScipManager returns the manager slot of a C#/Python SCIP identifier
// (contracts/scip-ids.md): the project key with spaces escaped as %20, or
// "." for the implicit root project (Key ""). It keeps identifiers unique
// across projects that reuse a namespace or module path (FR-011).
func ScipManager(p Project) string {
	if p.Key == "" {
		return "."
	}
	return strings.ReplaceAll(p.Key, " ", "%20")
}
