package syntax

import (
	"bytes"
	"encoding/xml"
	"io"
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
	// roots are the declared import roots (DeclarePython), keyed by project
	// directory; a project known from a marker has none.
	roots map[string]*importRoots
}

// Python project markers (research R9).
var pythonMarkers = map[string]bool{
	"pyproject.toml": true,
	"setup.py":       true,
	"setup.cfg":      true,
}

// managePy is Django's command-line entry point. Django puts its directory on
// the import path, so it marks a Python import root when isDjangoRoot agrees.
const managePy = "manage.py"

// testProjectIDs are the exact, lower-case package and assembly ids that mark a
// C# test project (research R10). Read-only after init.
var testProjectIDs = map[string]bool{
	"xunit":                  true,
	"xunit.core":             true,
	"xunit.v3":               true,
	"xunit.v3.core":          true,
	"nunit":                  true,
	"nunit.framework":        true,
	"mstest":                 true,
	"mstest.testframework":   true,
	"microsoft.net.test.sdk": true,
	"tunit":                  true,
	"tunit.core":             true,
	"microsoft.visualstudio.qualitytools.unittestframework": true,
	"microsoft.visualstudio.testplatform.testframework":     true,
}

const testSDKName = "mstest.sdk"

// IsProjectMarker reports whether the repo-relative path names a project
// marker file the census should collect (*.csproj, pyproject.toml, setup.py,
// setup.cfg, manage.py). Whether a manage.py counts is BuildProjectIndex's call.
func IsProjectMarker(relPath string) bool {
	base := path.Base(relPath)
	return strings.HasSuffix(base, ".csproj") || pythonMarkers[base] || base == managePy
}

// IsSourceMarker reports whether a marker file is also source to index, which
// only manage.py is.
func IsSourceMarker(relPath string) bool {
	return path.Base(relPath) == managePy
}

// BuildProjectIndex builds the project index from marker file paths
// (repo-relative, slash-separated). readFile reads a marker by that same path;
// it is used to classify .csproj files as test projects, where a read error
// leaves the project classified as non-test, and to decide whether a manage.py
// marks a project, where a read error means it does not.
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
	// After the packaging markers, and a parent before its src/ ("manage.py"
	// sorts before "src/"): isDjangoRoot looks up the project above.
	for _, m := range sorted {
		if dir := cleanDir(path.Dir(m)); path.Base(m) == managePy && idx.isDjangoRoot(m, dir, readFile) {
			idx.python[dir] = Project{Language: "python", Key: dir, Root: dir}
		}
	}
	return idx
}

// isDjangoRoot reports whether the manage.py at m, in directory dir, marks dir
// as an import root. Names never resolve across projects, so a wrong yes breaks
// code that resolves without it. It is no for a manage.py that is not Django's,
// that sits inside a package (its modules are imported through the package), or
// that sits in the src/ of the project above, which PythonModulePath already
// strips.
func (idx *ProjectIndex) isDjangoRoot(m, dir string, readFile func(string) ([]byte, error)) bool {
	if readFile == nil {
		return false
	}
	content, err := readFile(m)
	if err != nil || !bytes.Contains(content, []byte("django.core.management")) && !bytes.Contains(content, []byte("DJANGO_SETTINGS_MODULE")) {
		return false
	}
	if _, err := readFile(path.Join(dir, "__init__.py")); err == nil {
		return false
	}
	// ProjectFor(dir) is the project that owns dir's parent.
	return dir != path.Join(idx.ProjectFor("python", dir).Root, "src")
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
// without the .py extension. In a declared project it is relative to the
// outermost import root that holds the file instead. An __init__.py maps to its
// package path.
func (idx *ProjectIndex) PythonModulePath(relPath string) string {
	root := idx.ProjectFor("python", relPath).Root
	declared := idx.roots[root]
	if declared != nil {
		root = declared.base(relPath, root)
	}
	rel := relPath
	if root != "" {
		rel = strings.TrimPrefix(relPath, root+"/")
	}
	if declared == nil {
		rel = strings.TrimPrefix(rel, "src/")
	}
	rel = strings.TrimSuffix(rel, ".py")
	if rel == "__init__" {
		return ""
	}
	rel = strings.TrimSuffix(rel, "/__init__")
	return strings.ReplaceAll(rel, "/", ".")
}

// isTestCsproj applies research R10, in order: the project name ends in .Tests
// or .Test; an explicit <IsTestProject> decides (last value wins, Conditions
// ignored); otherwise a test framework id or the MSTest.Sdk is declared. Calling
// a production project "test" drops its code from the index, so anything else,
// including an unreadable file, is production.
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
	explicit, hasExplicit, hasRef := scanCsproj(content)
	if hasExplicit {
		return explicit
	}
	return hasRef
}

// scanCsproj walks the project XML and reports the last explicit IsTestProject
// value and whether a test framework reference or test SDK was declared. A
// decode error stops the walk and keeps what was parsed so far.
func scanCsproj(content []byte) (explicit, hasExplicit, hasRef bool) {
	dec := xml.NewDecoder(bytes.NewReader(content))
	dec.Strict = false
	// Every id is ASCII, so passing bytes through is safe for ASCII-compatible charsets.
	dec.CharsetReader = func(_ string, r io.Reader) (io.Reader, error) { return r, nil }
	for {
		tok, err := dec.Token()
		if err != nil {
			return explicit, hasExplicit, hasRef
		}
		start, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		switch strings.ToLower(start.Name.Local) {
		case "istestproject":
			var text string
			if dec.DecodeElement(&text, &start) != nil {
				return explicit, hasExplicit, hasRef
			}
			switch strings.ToLower(strings.TrimSpace(text)) {
			case "true":
				explicit, hasExplicit = true, true
			case "false":
				explicit, hasExplicit = false, true
			}
		case "packagereference", "reference":
			if isTestID(attrValue(start, "include")) {
				hasRef = true
			}
		case "project", "import":
			if hasTestSDK(attrValue(start, "sdk")) {
				hasRef = true
			}
		case "sdk":
			if hasTestSDK(attrValue(start, "name")) {
				hasRef = true
			}
		}
	}
}

// attrValue returns the value of the attribute with the given local name,
// compared case-insensitively.
func attrValue(el xml.StartElement, name string) string {
	for _, a := range el.Attr {
		if strings.EqualFold(a.Name.Local, name) {
			return a.Value
		}
	}
	return ""
}

// isTestID reports whether an Include value names a test framework id. The
// value may hold several ids separated by ";"; a Reference id ends at the
// first comma ("nunit.framework, Version=...").
func isTestID(include string) bool {
	for _, id := range strings.Split(include, ";") {
		id, _, _ = strings.Cut(id, ",")
		if testProjectIDs[strings.ToLower(strings.TrimSpace(id))] {
			return true
		}
	}
	return false
}

// hasTestSDK reports whether an Sdk value (";"-separated, each "Name/version")
// names the MSTest.Sdk.
func hasTestSDK(value string) bool {
	for _, sdk := range strings.Split(value, ";") {
		sdk, _, _ = strings.Cut(sdk, "/")
		if strings.ToLower(strings.TrimSpace(sdk)) == testSDKName {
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
