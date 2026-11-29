package workspace

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"

	"github.com/bmatcuk/doublestar/v4"
)

// Member sources.
const (
	SourceDiscovered = "discovered"
	SourceExplicit   = "explicit"
)

const (
	DefaultMaxDepth = 3
	maxMaxDepth     = 10
)

// Member is one repository in a workspace after discovery and overrides.
type Member struct {
	Slug          string
	Path          string // absolute, cleaned, symlinks evaluated
	ConfigPath    string // the member's own config_path; empty means the workspace's
	StorageSchema string
	Source        string // SourceDiscovered or SourceExplicit
}

// Members returns the workspace's members, sorted by slug: repositories found
// below Root plus the explicit repos entries. An explicit entry whose path is
// a discovered repository overrides it (research R3).
func (w *Workspace) Members() ([]Member, error) {
	if w.Root == "" && len(w.Repos) == 0 {
		return nil, fmt.Errorf("workspace %s needs `root` or `repos`", w.Slug)
	}
	byPath := map[string]Member{}
	if w.Root != "" {
		found, err := w.discover()
		if err != nil {
			return nil, err
		}
		for _, m := range found {
			byPath[m.Path] = m
		}
	}
	explicitSeen := map[string]bool{}
	for i, d := range w.Repos {
		if _, absent := absentDecl(d); absent {
			continue // reported by AbsentDeclared; sync marks it missing
		}
		m, err := w.explicitMember(d)
		if err != nil {
			return nil, fmt.Errorf("workspace %s repos[%d]: %w", w.Slug, i, err)
		}
		if explicitSeen[m.Path] {
			return nil, fmt.Errorf("workspace %s repos[%d]: repository %s is listed more than once", w.Slug, i, m.Path)
		}
		explicitSeen[m.Path] = true
		byPath[m.Path] = m
	}

	out := make([]Member, 0, len(byPath))
	bySlug := map[string]string{}
	for _, m := range byPath {
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Slug != out[j].Slug {
			return out[i].Slug < out[j].Slug
		}
		return out[i].Path < out[j].Path
	})
	for _, m := range out {
		if other, dup := bySlug[m.Slug]; dup {
			return nil, fmt.Errorf("duplicate repo slug %q in workspace %s (paths %s, %s): set `slug:` on one of them",
				m.Slug, w.Slug, other, m.Path)
		}
		bySlug[m.Slug] = m.Path
	}
	absentSeen := map[string]bool{}
	for _, slug := range w.AbsentDeclared() {
		if other, dup := bySlug[slug]; dup {
			return nil, fmt.Errorf("duplicate repo slug %q in workspace %s (absent repos entry and %s): set `slug:` on one of them",
				slug, w.Slug, other)
		}
		if absentSeen[slug] {
			return nil, fmt.Errorf("duplicate repo slug %q in workspace %s (two absent repos entries): set `slug:` on one of them",
				slug, w.Slug)
		}
		absentSeen[slug] = true
	}
	return out, nil
}

// AbsentDeclared returns the slugs of explicit repos entries whose directory
// does not exist (FR-006). Members leaves them out, so callers can report them
// as missing instead of failing. The default slug is the directory basename.
func (w *Workspace) AbsentDeclared() []string {
	var out []string
	for _, d := range w.Repos {
		if slug, absent := absentDecl(d); absent {
			out = append(out, slug)
		}
	}
	sort.Strings(out)
	return out
}

// absentDecl reports whether the entry's path does not exist, and its slug.
func absentDecl(d RepoDecl) (string, bool) {
	if d.Path == "" {
		return "", false
	}
	p, err := filepath.Abs(d.Path)
	if err != nil {
		return "", false
	}
	if _, err := filepath.EvalSymlinks(p); err == nil || !errors.Is(err, fs.ErrNotExist) {
		return "", false
	}
	slug, err := effectiveSlug(d)
	if err != nil {
		return "", false
	}
	return slug, true
}

// effectiveSlug is the entry's slug: d.Slug, else the sanitized base name of
// its resolved path.
func effectiveSlug(d RepoDecl) (string, error) {
	if d.Slug != "" {
		return d.Slug, nil
	}
	p, err := filepath.Abs(d.Path)
	if err != nil {
		return "", fmt.Errorf("path %s: %w", d.Path, err)
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		p = r
	}
	return SanitizeSlug(filepath.Base(p))
}

func (w *Workspace) explicitMember(d RepoDecl) (Member, error) {
	if d.Path == "" {
		return Member{}, fmt.Errorf("path is required")
	}
	p, err := filepath.Abs(d.Path)
	if err != nil {
		return Member{}, fmt.Errorf("path %s: %w", d.Path, err)
	}
	p, err = filepath.EvalSymlinks(p)
	if err != nil {
		return Member{}, fmt.Errorf("path %s: %w", d.Path, err)
	}
	if !hasGit(p) {
		return Member{}, fmt.Errorf("path %s is not a git repository (no .git)", p)
	}
	slug, err := effectiveSlug(d)
	if err != nil {
		return Member{}, err
	}
	return w.newMember(slug, p, d.ConfigPath, d.StorageSchema, SourceExplicit)
}

func (w *Workspace) newMember(slug, path, configPath, schema, source string) (Member, error) {
	if err := CheckRepoSlug(slug); err != nil {
		return Member{}, err
	}
	if schema == "" {
		schema = MemberSchemaName(w.Slug, slug)
	}
	return Member{Slug: slug, Path: path, ConfigPath: configPath, StorageSchema: schema, Source: source}, nil
}

// hasGit reports whether dir holds .git, as a directory or a file (worktrees).
func hasGit(dir string) bool {
	_, err := os.Lstat(filepath.Join(dir, ".git"))
	return err == nil
}

func skipDir(name string) bool {
	return name == "node_modules" || name == "vendor" || (len(name) > 0 && name[0] == '.')
}

func (w *Workspace) discover() ([]Member, error) {
	depth := w.Discover.MaxDepth
	if depth == 0 {
		depth = DefaultMaxDepth
	}
	if depth < 1 || depth > maxMaxDepth {
		return nil, fmt.Errorf("workspace %s: discover.max_depth %d out of range 1-%d", w.Slug, depth, maxMaxDepth)
	}
	include := w.Discover.Include
	if len(include) == 0 {
		include = []string{"**"}
	}
	for _, g := range append(append([]string{}, include...), w.Discover.Exclude...) {
		if !doublestar.ValidatePattern(g) {
			return nil, fmt.Errorf("workspace %s: invalid discover glob %q", w.Slug, g)
		}
	}
	info, err := os.Stat(w.Root)
	if err != nil || !info.IsDir() {
		return nil, fmt.Errorf("workspace %s: root %s must be an existing directory", w.Slug, w.Root)
	}
	root, err := filepath.EvalSymlinks(w.Root)
	if err != nil {
		return nil, fmt.Errorf("workspace %s: root %s: %w", w.Slug, w.Root, err)
	}

	matches := func(globs []string, rel string) bool {
		for _, g := range globs {
			if ok, _ := doublestar.Match(g, rel); ok {
				return true
			}
		}
		return false
	}

	type item struct {
		dir   string
		depth int
	}
	var out []Member
	queue := []item{{root, 0}}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		rel, _ := filepath.Rel(root, cur.dir)
		rel = filepath.ToSlash(rel)
		if cur.depth > 0 && matches(w.Discover.Exclude, rel) {
			continue
		}
		if hasGit(cur.dir) {
			if cur.depth == 0 {
				rel = "."
			}
			if matches(include, rel) && !matches(w.Discover.Exclude, rel) {
				slug, err := SanitizeSlug(filepath.Base(cur.dir))
				if err != nil {
					return nil, fmt.Errorf("workspace %s: repository %s: %w", w.Slug, cur.dir, err)
				}
				m, err := w.newMember(slug, cur.dir, "", "", SourceDiscovered)
				if err != nil {
					return nil, fmt.Errorf("workspace %s: repository %s: %w", w.Slug, cur.dir, err)
				}
				out = append(out, m)
			}
			continue // never descend below a repository
		}
		if cur.depth >= depth {
			continue
		}
		entries, err := os.ReadDir(cur.dir)
		if err != nil {
			return nil, fmt.Errorf("workspace %s: read %s: %w", w.Slug, cur.dir, err)
		}
		for _, e := range entries {
			// DirEntry.Type does not follow symlinks, so a symlinked
			// directory is neither a directory here nor ever walked.
			if !e.IsDir() || skipDir(e.Name()) {
				continue
			}
			queue = append(queue, item{filepath.Join(cur.dir, e.Name()), cur.depth + 1})
		}
	}
	return out, nil
}
