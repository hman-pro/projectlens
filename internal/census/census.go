package census

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/hman-pro/projectlens/internal/classifier"
	"github.com/hman-pro/projectlens/internal/config"
	"github.com/hman-pro/projectlens/internal/syntax"
)

// FileEntry holds metadata about a single source file (Go, C# or Python)
// discovered during the census walk.
type FileEntry struct {
	Path        string
	RelPath     string
	Language    string // "go", "csharp" or "python"
	PackageName string // Go: package clause; Python: dotted module path; C#: "" (set by the extractor)
	// Project is the file's resolution boundary (data-model.md § Project).
	Project        syntax.Project
	Checksum       string // SHA-256 hex
	Classification classifier.Classification
	LineCount      int
}

// SkippedFile is a source file the census refused to read as text.
type SkippedFile struct {
	RelPath string
	Reason  string
}

// Result aggregates the census counts and file list.
type Result struct {
	Total       int
	Handwritten int
	Test        int
	Generated   int
	Excluded    int         // files excluded individually; pruned directories are not counted
	Files       []FileEntry // only non-excluded files
	// Projects maps files to their C#/Python projects; built from the marker
	// files found during the walk.
	Projects *syntax.ProjectIndex
	// Skipped lists files with a supported extension that are not valid
	// UTF-8 or contain NUL bytes (spec Edge Cases). Callers log a warning.
	Skipped []SkippedFile
	// Warnings are declared Python import roots that have no effect.
	Warnings []string
}

// Walk scans repoPath for .go, .cs and .py files, classifies each one, and
// returns a Result. Hidden directories and directories whose whole subtree a
// global exclude pattern matches are pruned without being read. The built-in
// C# and Python excludes (bin/, obj/, venv/, ...) never prune: they apply per
// file, so Go files under such directories are still indexed (FR-026). Project markers
// (*.csproj, pyproject.toml, setup.py, setup.cfg, manage.py) are collected on
// the same walk and decide each file's project, C# test status and Python module
// path; only manage.py is also indexed.
func Walk(repoPath string, cfg classifier.Config) (*Result, error) {
	return WalkProjects(repoPath, cfg, nil)
}

// WalkProjects is Walk for a repository whose config declares Python projects
// (python.projects). It fails when a declared directory does not exist.
func WalkProjects(repoPath string, cfg classifier.Config, python []config.PythonProject) (*Result, error) {
	if err := checkPythonProjects(repoPath, python); err != nil {
		return nil, err
	}
	var sources, markers []string // repo-relative, slash-separated

	err := filepath.WalkDir(repoPath, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == repoPath {
			return nil
		}
		relPath, err := filepath.Rel(repoPath, path)
		if err != nil {
			return fmt.Errorf("computing relative path: %w", err)
		}
		rel := filepath.ToSlash(relPath)

		if d.IsDir() {
			if strings.HasPrefix(d.Name(), ".") || classifier.ExcludesDir(rel, cfg) {
				return fs.SkipDir
			}
			return nil
		}
		if syntax.IsProjectMarker(rel) {
			markers = append(markers, rel)
			if !syntax.IsSourceMarker(rel) {
				return nil
			}
		}
		if classifier.LanguageFromPath(rel) != classifier.LangUnknown {
			sources = append(sources, rel)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("walking %s: %w", repoPath, err)
	}

	res := &Result{
		Projects: syntax.BuildProjectIndex(markers, func(rel string) ([]byte, error) {
			return os.ReadFile(filepath.Join(repoPath, filepath.FromSlash(rel)))
		}),
	}

	var pyFiles []string
	for _, rel := range sources {
		if classifier.LanguageFromPath(rel) == classifier.LangPython {
			pyFiles = append(pyFiles, rel)
		}
	}
	if res.Warnings, err = res.Projects.DeclarePython(python, pyFiles, func(dir string) map[string]syntax.Offer {
		return importNames(filepath.Join(repoPath, filepath.FromSlash(dir)))
	}); err != nil {
		return nil, err
	}

	for _, rel := range sources {
		relPath := filepath.FromSlash(rel)
		path := filepath.Join(repoPath, relPath)

		cls := classifier.ClassifyPath(rel, cfg)
		if cls.Excluded {
			res.Total++
			res.Excluded++
			continue
		}

		content, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("reading %s: %w", relPath, err)
		}
		if reason := notText(content); reason != "" {
			res.Skipped = append(res.Skipped, SkippedFile{RelPath: relPath, Reason: reason})
			continue
		}

		contentStr := string(content)
		if classifier.ClassifyContent(cls.Language, contentStr, cfg).IsGenerated {
			cls.IsGenerated = true
		}

		project := res.Projects.ProjectFor(cls.Language, rel)
		var pkg string
		switch cls.Language {
		case classifier.LangGo:
			pkg = extractPackageName(contentStr)
		case classifier.LangPython:
			pkg = res.Projects.PythonModulePath(rel)
		case classifier.LangCSharp:
			if project.IsTest {
				cls.IsTest = true
			}
		}

		res.Total++
		entry := FileEntry{
			Path:           path,
			RelPath:        relPath,
			Language:       cls.Language,
			PackageName:    pkg,
			Project:        project,
			Checksum:       sha256Hex(content),
			Classification: cls,
			LineCount:      countLines(contentStr),
		}

		switch {
		case cls.IsGenerated:
			res.Generated++
		case cls.IsTest:
			res.Test++
		default:
			res.Handwritten++
		}

		res.Files = append(res.Files, entry)
	}

	return res, nil
}

// checkPythonProjects reports a declared directory the repository lacks. A
// workspace config serves every member without one of its own, so the usual
// cause is a declaration meant for another member.
func checkPythonProjects(repoPath string, projects []config.PythonProject) error {
	for i, p := range projects {
		dirs := []string{p.Path}
		for _, r := range p.ImportRoots {
			dirs = append(dirs, path.Join(p.Path, r))
		}
		for _, d := range dirs {
			if info, err := os.Stat(filepath.Join(repoPath, filepath.FromSlash(d))); err != nil || !info.IsDir() {
				return fmt.Errorf("python.projects[%d]: %q is not a directory of %s; declare python.projects in the config_path of the member it belongs to", i, d, repoPath)
			}
		}
	}
	return nil
}

// importNames lists what dir offers a Python import by name. It reads the disk
// because what is not indexed (vendored, linked) still hides a later root's
// module.
func importNames(dir string) map[string]syntax.Offer {
	entries, _ := os.ReadDir(dir) // checkPythonProjects reports a missing directory
	names := map[string]syntax.Offer{}
	for _, e := range entries {
		name, offer := e.Name(), syntax.OffersNothing
		full := filepath.Join(dir, name)
		if module, ok := strings.CutSuffix(name, ".py"); ok {
			if info, err := os.Stat(full); err == nil && info.Mode().IsRegular() {
				name, offer = module, syntax.OffersModule
			}
		} else if _, err := os.Stat(filepath.Join(full, "__init__.py")); err == nil {
			offer = syntax.OffersPackage
		} else if info, err := os.Stat(full); err == nil && info.IsDir() {
			offer = syntax.OffersFolder
		}
		names[name] = max(names[name], offer)
	}
	return names
}

// notText returns why content cannot be indexed as source text, or "".
func notText(content []byte) string {
	if bytes.IndexByte(content, 0) >= 0 {
		return "contains NUL bytes"
	}
	if !utf8.Valid(content) {
		return "not valid UTF-8"
	}
	return ""
}

// extractPackageName pulls the package name from Go source content.
func extractPackageName(content string) string {
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "package ") {
			// "package foo // comment" → take only "foo"
			rest := strings.TrimPrefix(line, "package ")
			// Split on whitespace or comment markers.
			fields := strings.Fields(rest)
			if len(fields) > 0 {
				return fields[0]
			}
		}
	}
	return ""
}

// sha256Hex returns the hex-encoded SHA-256 checksum of data.
func sha256Hex(data []byte) string {
	h := sha256.Sum256(data)
	return fmt.Sprintf("%x", h)
}

// countLines counts the number of lines in content.
// A trailing newline does not add an extra empty line.
func countLines(content string) int {
	if content == "" {
		return 0
	}
	n := strings.Count(content, "\n")
	// If the content doesn't end with a newline, the last line still counts.
	if !strings.HasSuffix(content, "\n") {
		n++
	}
	return n
}
