package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/hman-pro/projectlens/internal/config"
	"github.com/hman-pro/projectlens/internal/logger"
	"github.com/hman-pro/projectlens/internal/storage"
	"github.com/hman-pro/projectlens/internal/workspace"
)

// scope is the registry, workspace and --repo slug one command runs against
// (research R14).
type scope struct {
	Registry  *workspace.Registry
	Workspace *workspace.Workspace
	Repo      string // --repo member slug; empty when not passed
}

// resolveDatabaseURL applies the database URL precedence: --db, then
// $PROJECTLENS_DATABASE_URL, then the registry's database_url.
func resolveDatabaseURL(flag string, getenv func(string) string, registry string) string {
	if flag != "" {
		return flag
	}
	if v := getenv("PROJECTLENS_DATABASE_URL"); v != "" {
		return v
	}
	return registry
}

// flagString reads a string flag, returning "" when the command lacks it.
func flagString(cmd *cobra.Command, name string) string {
	if f := cmd.Flags().Lookup(name); f != nil {
		return f.Value.String()
	}
	return ""
}

// loadRegistry finds and loads the registry (research R1) and applies the
// database URL precedence.
func loadRegistry(cmd *cobra.Command) (*workspace.Registry, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return nil, fmt.Errorf("get working directory: %w", err)
	}
	path, err := workspace.FindRegistry(flagString(cmd, "registry"), os.Getenv, cwd, bakedCheckout)
	if err != nil {
		return nil, err
	}
	reg, err := workspace.LoadRegistry(path)
	if err != nil {
		return nil, err
	}
	reg.DatabaseURL = resolveDatabaseURL(flagString(cmd, "db"), os.Getenv, reg.DatabaseURL)
	return reg, nil
}

// loadScope loads the registry and selects the workspace: --workspace, else
// default_workspace, else the only workspace, else an error listing them.
func loadScope(cmd *cobra.Command) (*scope, error) {
	reg, err := loadRegistry(cmd)
	if err != nil {
		return nil, err
	}
	ws, err := reg.Workspace(flagString(cmd, "workspace"))
	if err != nil {
		return nil, err
	}
	return &scope{Registry: reg, Workspace: ws, Repo: flagString(cmd, "repo")}, nil
}

// memberSlug picks the member a single-member command targets: --repo, else
// the member containing the current directory, else the only member.
func (sc *scope) memberSlug() (string, error) {
	members, err := sc.Workspace.Members()
	if err != nil {
		return "", err
	}
	cwd, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("get working directory: %w", err)
	}
	slug, err := pickMember(members, sc.Repo, cwd)
	if err != nil {
		return "", fmt.Errorf("workspace %s: %w", sc.Workspace.Slug, err)
	}
	return slug, nil
}

// pickMember implements the member selection rule of research R14: repo when
// set (it must be a member); else the member whose path contains cwd (the
// deepest one, comparing symlink-resolved paths on a path boundary); else the
// only member; else an error listing the members.
func pickMember(members []workspace.Member, repo, cwd string) (string, error) {
	slugs := make([]string, 0, len(members))
	for _, m := range members {
		slugs = append(slugs, m.Slug)
	}
	sort.Strings(slugs)
	list := strings.Join(slugs, ", ")
	if repo != "" {
		for _, m := range members {
			if m.Slug == repo {
				return repo, nil
			}
		}
		return "", fmt.Errorf("unknown member %q (members: %s)", repo, list)
	}
	if len(members) == 0 {
		return "", fmt.Errorf("the workspace has no members")
	}
	if dir, err := filepath.EvalSymlinks(cwd); err == nil {
		best, bestLen := "", -1
		for _, m := range members {
			p := m.Path
			if rp, err := filepath.EvalSymlinks(p); err == nil {
				p = rp
			}
			if dir == p || strings.HasPrefix(dir, strings.TrimSuffix(p, string(filepath.Separator))+string(filepath.Separator)) {
				if len(p) > bestLen {
					best, bestLen = m.Slug, len(p)
				}
			}
		}
		if best != "" {
			return best, nil
		}
	}
	if len(members) == 1 {
		return members[0].Slug, nil
	}
	return "", fmt.Errorf("several members and the current directory is in none of them: pass --repo (members: %s)", list)
}

// connectRoot opens an unscoped pool for migrations and sync.
func connectRoot(ctx context.Context, reg *workspace.Registry) (*storage.DB, error) {
	db, err := storage.Connect(ctx, reg.DatabaseURL)
	if err != nil {
		return nil, fmt.Errorf("connecting to database: %w", err)
	}
	return db, nil
}

// CmdStorage is one opened workspace member for a single-member command.
type CmdStorage struct {
	rt      *workspace.Runtime
	m       *workspace.MemberRuntime
	restore func()
}

// DB returns the member's scoped pool.
func (c *CmdStorage) DB() *storage.DB { return c.m.DB }

// Config returns the member's index config.
func (c *CmdStorage) Config() *config.Config { return c.m.Config }

// RepoPath returns the member's repository path.
func (c *CmdStorage) RepoPath() string { return c.m.Path }

// Slug returns the member slug.
func (c *CmdStorage) Slug() string { return c.m.Slug }

// StorageSchema returns the member's storage schema.
func (c *CmdStorage) StorageSchema() string { return c.m.StorageSchema }

// Workspace returns the workspace slug.
func (c *CmdStorage) Workspace() string { return c.rt.Workspace.Slug }

// Catalog returns the workspace catalog pool.
func (c *CmdStorage) Catalog() *storage.DB { return c.rt.Catalog }

// Close restores the logger and closes the pools. It is safe on nil.
func (c *CmdStorage) Close() {
	if c == nil {
		return
	}
	if c.restore != nil {
		c.restore()
	}
	c.rt.Close()
}

// openMember opens the member a single-member read command targets (see
// pickMember).
func openMember(ctx context.Context, cmd *cobra.Command) (*CmdStorage, error) {
	sc, err := loadScope(cmd)
	if err != nil {
		return nil, err
	}
	slug, err := sc.memberSlug()
	if err != nil {
		return nil, err
	}
	return openNamedMember(ctx, sc, slug)
}

// openNamedMember opens slug's pool. A member that is missing or not ready
// is an error.
func openNamedMember(ctx context.Context, sc *scope, slug string) (*CmdStorage, error) {
	rt, err := workspace.OpenMember(ctx, sc.Registry, sc.Workspace, slug)
	if err != nil {
		return nil, err
	}
	m := rt.Members[slug]
	if m.DB == nil {
		rt.Close()
		return nil, fmt.Errorf("member %s of workspace %s is not usable: %s", slug, sc.Workspace.Slug, m.NotReady)
	}
	return &CmdStorage{rt: rt, m: m, restore: logger.Bind(slug, m.StorageSchema)}, nil
}

// openWorkspace opens the selected workspace with every member's pool.
func openWorkspace(ctx context.Context, cmd *cobra.Command) (*workspace.Runtime, error) {
	sc, err := loadScope(cmd)
	if err != nil {
		return nil, err
	}
	return workspace.Open(ctx, sc.Registry, sc.Workspace)
}
