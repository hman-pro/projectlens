package census

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/hman-pro/projectlens/internal/classifier"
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
