// Package workspace loads and validates the workspace registry
// (configs/workspaces.yaml), discovers workspace members, and derives their
// storage schema names. It replaces the old projects registry.
package workspace

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/hman-pro/projectlens/internal/config"
)

// RegistryFileName is the registry's file name under configs/.
const RegistryFileName = "workspaces.yaml"

// Registry is the parsed workspaces.yaml.
type Registry struct {
	// DatabaseURL is optional; the effective URL is --db, else
	// $PROJECTLENS_DATABASE_URL, else this (ResolveDatabaseURL). Keep a URL
	// with a password out of the file and in the environment instead.
	DatabaseURL      string      `yaml:"database_url,omitempty"`
	DefaultWorkspace string      `yaml:"default_workspace,omitempty"`
	Workspaces       []Workspace `yaml:"workspaces"`

	// Path is the file the registry was loaded from; relative paths in it
	// resolve against its directory.
	Path string `yaml:"-"`
}

// Workspace is one workspace declaration.
type Workspace struct {
	Slug          string     `yaml:"slug"`
	Root          string     `yaml:"root,omitempty"`
	Discover      Discover   `yaml:"discover,omitempty"`
	ConfigPath    string     `yaml:"config_path,omitempty"`
	StorageSchema string     `yaml:"storage_schema,omitempty"` // catalog schema override
	Repos         []RepoDecl `yaml:"repos,omitempty"`
}

// Discover controls repository discovery below a workspace root.
type Discover struct {
	MaxDepth int      `yaml:"max_depth,omitempty"` // 0 means the default, 3; range 1-10
	Include  []string `yaml:"include,omitempty"`
	Exclude  []string `yaml:"exclude,omitempty"`
}

// RepoDecl is an explicit repos entry: an extra member or an override of a
// discovered one.
type RepoDecl struct {
	Slug          string `yaml:"slug,omitempty"`
	Path          string `yaml:"path"`
	ConfigPath    string `yaml:"config_path,omitempty"`
	StorageSchema string `yaml:"storage_schema,omitempty"`
}

// LoadRegistry reads, resolves and validates the registry at path. Validation
// includes discovery, so slug and path clashes surface here.
func LoadRegistry(path string) (*Registry, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("registry %s: %w", path, err)
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		return nil, fmt.Errorf("read registry %s: %w", abs, err)
	}
	if err := rejectOldFormat(abs, data); err != nil {
		return nil, err
	}
	var reg Registry
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&reg); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("parse registry %s: %w", abs, err)
	}
	reg.Path = abs
	reg.resolvePaths()
	if err := reg.Validate(); err != nil {
		return nil, fmt.Errorf("registry %s: %w", abs, err)
	}
	return &reg, nil
}

// resolvePaths makes root, path and config_path values absolute against the
// registry file's directory (research R1).
func (r *Registry) resolvePaths() {
	dir := filepath.Dir(r.Path)
	res := func(p string) string {
		if p == "" {
			return ""
		}
		if !filepath.IsAbs(p) {
			p = filepath.Join(dir, p)
		}
		return filepath.Clean(p)
	}
	for i := range r.Workspaces {
		w := &r.Workspaces[i]
		w.Root = res(w.Root)
		w.ConfigPath = res(w.ConfigPath)
		for j := range w.Repos {
			w.Repos[j].Path = res(w.Repos[j].Path)
			w.Repos[j].ConfigPath = res(w.Repos[j].ConfigPath)
		}
	}
}

// Validate runs the registry-wide invariants, including discovery.
func (r *Registry) Validate() error {
	if len(r.Workspaces) == 0 {
		return fmt.Errorf("at least one workspace is required")
	}
	wsSlugs := map[string]bool{}
	schemaOwner := map[string]string{}
	pathOwner := map[string]string{}
	claim := func(schema, owner string) error {
		if err := CheckSchemaName(schema); err != nil {
			return fmt.Errorf("%s: %w", owner, err)
		}
		if prev, dup := schemaOwner[schema]; dup {
			return fmt.Errorf("storage schema %q is used by both %s and %s: set `storage_schema:` on one of them",
				schema, prev, owner)
		}
		schemaOwner[schema] = owner
		return nil
	}

	for i := range r.Workspaces {
		w := &r.Workspaces[i]
		if err := CheckWorkspaceSlug(w.Slug); err != nil {
			return fmt.Errorf("workspaces[%d]: %w", i, err)
		}
		if wsSlugs[w.Slug] {
			return fmt.Errorf("duplicate workspace slug %q", w.Slug)
		}
		wsSlugs[w.Slug] = true
		if err := claim(w.CatalogSchema(), "workspace "+w.Slug+" catalog"); err != nil {
			return err
		}
		wsCfg, err := loadWorkspaceConfig(w)
		if err != nil {
			return err
		}
		members, err := w.Members()
		if err != nil {
			return err
		}
		slugs := make(map[string]bool, len(members))
		for _, m := range members {
			slugs[m.Slug] = true
		}
		for i, e := range wsCfg.HTTPLinks.Members {
			if !slugs[e.Member] {
				return fmt.Errorf("http_links.members[%d].member %q is not a member of workspace %s", i, e.Member, w.Slug)
			}
		}
		for _, m := range members {
			if prev, dup := pathOwner[m.Path]; dup {
				return fmt.Errorf("repository %s is in workspaces %s and %s; a repository belongs to one workspace",
					m.Path, prev, w.Slug)
			}
			pathOwner[m.Path] = w.Slug
			if err := claim(m.StorageSchema, "member "+m.Slug+" of workspace "+w.Slug); err != nil {
				return err
			}
			if m.ConfigPath == "" {
				continue
			}
			mc, err := config.Load(m.ConfigPath)
			if err != nil {
				return fmt.Errorf("member %s of workspace %s: config_path %s: %w", m.Slug, w.Slug, m.ConfigPath, err)
			}
			if mc.Datastore.Data != nil {
				return fmt.Errorf("member %s of workspace %s: datastore.data belongs in the workspace config_path", m.Slug, w.Slug)
			}
			if len(mc.HTTPLinks.Members) > 0 {
				return fmt.Errorf("member %s of workspace %s: http_links.members belongs in the workspace config_path", m.Slug, w.Slug)
			}
			if mc.Embeddings.Model != wsCfg.Embeddings.Model || mc.Embeddings.Dimensions != wsCfg.Embeddings.Dimensions {
				return fmt.Errorf("member %s uses embedding %s/%d; workspace %s uses %s/%d (FR-005)",
					m.Slug, mc.Embeddings.Model, mc.Embeddings.Dimensions,
					w.Slug, wsCfg.Embeddings.Model, wsCfg.Embeddings.Dimensions)
			}
		}
	}
	if r.DefaultWorkspace != "" && !wsSlugs[r.DefaultWorkspace] {
		return fmt.Errorf("default_workspace %q is not a configured workspace", r.DefaultWorkspace)
	}
	return nil
}

// LoadConfig loads the workspace's own config (defaults when it has no
// config_path). It never validates datastore.data.
func (w *Workspace) LoadConfig() (*config.Config, error) { return loadWorkspaceConfig(w) }

func loadWorkspaceConfig(w *Workspace) (*config.Config, error) {
	if w.ConfigPath == "" {
		return config.NewWithDefaults(), nil
	}
	cfg, err := config.Load(w.ConfigPath)
	if err != nil {
		return nil, fmt.Errorf("workspace %s: config_path %s: %w", w.Slug, w.ConfigPath, err)
	}
	return cfg, nil
}

// ErrNoDatabaseURL says none of the database URL sources is set.
var ErrNoDatabaseURL = errors.New("no database URL: pass --db, set PROJECTLENS_DATABASE_URL, or set database_url in the registry")

// ResolveDatabaseURL returns the effective database URL: flag (--db), else
// $PROJECTLENS_DATABASE_URL, else the registry's database_url. It returns
// ErrNoDatabaseURL when all three are empty.
func ResolveDatabaseURL(flag string, getenv func(string) string, registry string) (string, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	switch {
	case flag != "":
		return flag, nil
	case getenv("PROJECTLENS_DATABASE_URL") != "":
		return getenv("PROJECTLENS_DATABASE_URL"), nil
	case registry != "":
		return registry, nil
	}
	return "", ErrNoDatabaseURL
}

// ApplyDatabaseURL replaces DatabaseURL with the effective URL for flag and
// the environment. It leaves DatabaseURL empty when no source is set;
// ConnectionURL then reports that.
func (r *Registry) ApplyDatabaseURL(flag string, getenv func(string) string) {
	if u, err := ResolveDatabaseURL(flag, getenv, r.DatabaseURL); err == nil {
		r.DatabaseURL = u
	}
}

// ConnectionURL is the URL to connect with: DatabaseURL (already resolved by
// ApplyDatabaseURL, or as read from the file), else
// $PROJECTLENS_DATABASE_URL. Without either it returns ErrNoDatabaseURL,
// naming the registry file.
func (r *Registry) ConnectionURL() (string, error) {
	if r.DatabaseURL != "" {
		return r.DatabaseURL, nil
	}
	u, err := ResolveDatabaseURL("", os.Getenv, "")
	if err != nil {
		return "", fmt.Errorf("%w (registry %s)", err, r.Path)
	}
	return u, nil
}

// Workspace selects a workspace: slug when given; else default_workspace;
// else the only workspace; else an error listing the slugs.
func (r *Registry) Workspace(slug string) (*Workspace, error) {
	if slug == "" {
		slug = r.DefaultWorkspace
	}
	if slug == "" {
		if len(r.Workspaces) == 1 {
			return &r.Workspaces[0], nil
		}
		return nil, fmt.Errorf("no workspace selected: pass a workspace slug (one of: %s)", strings.Join(r.slugs(), ", "))
	}
	for i := range r.Workspaces {
		if r.Workspaces[i].Slug == slug {
			return &r.Workspaces[i], nil
		}
	}
	return nil, fmt.Errorf("unknown workspace %q (one of: %s)", slug, strings.Join(r.slugs(), ", "))
}

func (r *Registry) slugs() []string {
	out := make([]string, 0, len(r.Workspaces))
	for _, w := range r.Workspaces {
		out = append(out, w.Slug)
	}
	sort.Strings(out)
	return out
}

// LoadMemberConfig returns the index config for a member: its own config_path
// if set, else the workspace's, else the built-in defaults. RepoPath and
// DatabaseURL are always set from the member and databaseURL. Datastore.Data
// always comes from the workspace config (nil when it has none), even for a
// member with its own config_path.
func LoadMemberConfig(ws *Workspace, m Member, databaseURL string) (*config.Config, error) {
	var (
		cfg *config.Config
		err error
	)
	switch {
	case m.ConfigPath != "":
		cfg, err = config.Load(m.ConfigPath)
	case ws != nil && ws.ConfigPath != "":
		cfg, err = config.Load(ws.ConfigPath)
	default:
		cfg = config.NewWithDefaults()
	}
	if err != nil {
		return nil, fmt.Errorf("load config for member %s: %w", m.Slug, err)
	}
	if m.ConfigPath != "" {
		cfg.Datastore.Data = nil
		if ws != nil && ws.ConfigPath != "" {
			wsCfg, err := config.Load(ws.ConfigPath)
			if err != nil {
				return nil, fmt.Errorf("load workspace config for member %s: %w", m.Slug, err)
			}
			cfg.Datastore.Data = wsCfg.Datastore.Data
		}
	}
	cfg.RepoPath = m.Path
	cfg.DatabaseURL = databaseURL
	return cfg, nil
}

// FindRegistry locates the registry file (research R1): explicit, then
// $PROJECTLENS_REGISTRY, then <cwd>/configs/workspaces.yaml, then
// <bakedCheckout>/configs/workspaces.yaml. When none exists but a
// configs/projects.yaml sits in the cwd or baked checkout, it returns the
// old-format error (research R15).
func FindRegistry(explicit string, getenv func(string) string, cwd, bakedCheckout string) (string, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	if explicit != "" {
		return statRegistry(explicit)
	}
	if v := getenv("PROJECTLENS_REGISTRY"); v != "" {
		return statRegistry(v)
	}
	var roots []string
	for _, r := range []string{cwd, bakedCheckout} {
		if r != "" {
			roots = append(roots, r)
		}
	}
	for _, r := range roots {
		p := filepath.Join(r, "configs", RegistryFileName)
		if isFile(p) {
			return p, nil
		}
	}
	for _, r := range roots {
		if old := filepath.Join(r, "configs", "projects.yaml"); isFile(old) {
			return "", oldFormatError(old, nil)
		}
	}
	var tried []string
	for _, r := range roots {
		tried = append(tried, filepath.Join(r, "configs", RegistryFileName))
	}
	return "", fmt.Errorf("no %s found (pass --registry, set PROJECTLENS_REGISTRY, or create one from configs/workspaces.example.yaml); looked in: %s",
		RegistryFileName, strings.Join(tried, ", "))
}

func statRegistry(p string) (string, error) {
	if !isFile(p) {
		return "", fmt.Errorf("registry %s: no such file", p)
	}
	return p, nil
}

func isFile(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

// rejectOldFormat decodes loosely and rejects the projects.yaml format.
func rejectOldFormat(path string, data []byte) error {
	var loose map[string]any
	if err := yaml.Unmarshal(data, &loose); err != nil {
		return fmt.Errorf("parse registry %s: %w", path, err)
	}
	_, hasProjects := loose["projects"]
	_, hasWorkspaces := loose["workspaces"]
	_, hasDefaultProject := loose["default_project"]
	if hasProjects || (!hasWorkspaces && hasDefaultProject) {
		return oldFormatError(path, loose)
	}
	return nil
}

func oldFormatError(path string, loose map[string]any) error {
	if loose == nil {
		if data, err := os.ReadFile(path); err == nil {
			_ = yaml.Unmarshal(data, &loose)
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s is the old projects.yaml format; ProjectLens 0.1 uses workspaces: see docs/operations.md#workspaces\n", path)
	b.WriteString("Converted example (save as configs/workspaces.yaml):\n\n")
	// Never echo the old URL: it may carry a password.
	b.WriteString("database_url: <copy from your projects.yaml, or omit and set PROJECTLENS_DATABASE_URL; keep passwords out of this file>\n")
	b.WriteString("workspaces:\n  - slug: default\n    repos:\n")
	projects, _ := loose["projects"].([]any)
	if len(projects) == 0 {
		b.WriteString("      - slug: myrepo\n        path: /path/to/repo\n")
	}
	for _, p := range projects {
		m, _ := p.(map[string]any)
		slug, _ := m["slug"].(string)
		repo, _ := m["repo_path"].(string)
		if slug == "" {
			slug = "myrepo"
		}
		if repo == "" {
			repo = "/path/to/repo"
		}
		fmt.Fprintf(&b, "      - slug: %s\n        path: %s\n", slug, repo)
		if cp, _ := m["config_path"].(string); cp != "" {
			fmt.Fprintf(&b, "        config_path: %s\n", cp)
		}
	}
	return errors.New(strings.TrimRight(b.String(), "\n"))
}
