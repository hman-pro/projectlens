package config

import (
	"fmt"
	"path"
	"strings"
)

// PythonConfig describes a repository's Python layout where marker files
// (pyproject.toml, setup.py, ...) do not.
type PythonConfig struct {
	Projects []PythonProject `yaml:"projects"`
}

// PythonProject is one Python project and the directories its imports start
// from. Load cleans both: slash-separated, "." for the directory itself.
type PythonProject struct {
	// Path is the project's directory, relative to the repository.
	Path string `yaml:"path"`
	// ImportRoots are relative to Path, in the order Python searches them
	// (the project's PYTHONPATH).
	ImportRoots []string `yaml:"import_roots"`
}

// validate checks the declared projects and cleans their paths in place.
// Whether the directories exist is the census's to check.
func (c *PythonConfig) validate() error {
	paths := map[string]bool{}
	for i := range c.Projects {
		p := &c.Projects[i]
		at := fmt.Sprintf("python.projects[%d]", i)
		if p.Path == "" {
			return fmt.Errorf("%s.path is required (\".\" is the repository root)", at)
		}
		clean, err := relativeDir(p.Path)
		if err != nil {
			return fmt.Errorf("%s.path %w", at, err)
		}
		if paths[clean] {
			return fmt.Errorf("%s.path %q is declared twice", at, clean)
		}
		paths[clean], p.Path = true, clean
		if len(p.ImportRoots) == 0 {
			return fmt.Errorf("%s.import_roots is required (\".\" is the project's own directory)", at)
		}
		roots := map[string]bool{}
		for j, r := range p.ImportRoots {
			clean, err := relativeDir(r)
			if err != nil {
				return fmt.Errorf("%s.import_roots[%d] %w", at, j, err)
			}
			if roots[clean] {
				return fmt.Errorf("%s.import_roots[%d] %q is listed twice", at, j, clean)
			}
			roots[clean], p.ImportRoots[j] = true, clean
		}
	}
	return nil
}

// relativeDir cleans a directory that must stay inside its base.
func relativeDir(dir string) (string, error) {
	clean := path.Clean(dir)
	switch {
	case dir == "":
		return "", fmt.Errorf("is empty (use \".\" for the directory itself)")
	case path.IsAbs(clean):
		return "", fmt.Errorf("%q must be relative", dir)
	case clean == ".." || strings.HasPrefix(clean, "../"):
		return "", fmt.Errorf("%q leaves the directory it is relative to", dir)
	}
	return clean, nil
}
