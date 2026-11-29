package main

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/hman-pro/projectlens/internal/workspace"
)

// pickMember chooses the member the TUI shows (research R21): the REPO env
// slug, else the member whose path contains cwd, else the first member.
func pickMember(members []workspace.Member, envRepo, cwd string) (workspace.Member, error) {
	if len(members) == 0 {
		return workspace.Member{}, fmt.Errorf("workspace has no member repositories")
	}
	if envRepo != "" {
		slugs := make([]string, 0, len(members))
		for _, m := range members {
			if m.Slug == envRepo {
				return m, nil
			}
			slugs = append(slugs, m.Slug)
		}
		return workspace.Member{}, fmt.Errorf("REPO %q is not a member of the workspace (members: %s)", envRepo, strings.Join(slugs, ", "))
	}
	if real, err := filepath.EvalSymlinks(cwd); err == nil {
		best := -1
		for i, m := range members {
			rel, err := filepath.Rel(m.Path, real)
			if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				continue
			}
			// The deepest containing member wins when members nest.
			if best < 0 || len(m.Path) > len(members[best].Path) {
				best = i
			}
		}
		if best >= 0 {
			return members[best], nil
		}
	}
	return members[0], nil
}

// loadRegistry finds and loads the registry ($PROJECTLENS_REGISTRY, then
// ./configs/workspaces.yaml, then the build checkout's) and applies the
// database URL precedence of contracts/registry.md:
// $PROJECTLENS_DATABASE_URL, then the registry's database_url (lens-tui has
// no --db).
func loadRegistry(getenv func(string) string, cwd string) (*workspace.Registry, error) {
	path, err := workspace.FindRegistry("", getenv, cwd, bakedCheckout)
	if err != nil {
		return nil, fmt.Errorf("%w\n(lens-tui needs a workspace registry: run from the checkout, or set PROJECTLENS_REGISTRY)", err)
	}
	reg, err := workspace.LoadRegistry(path)
	if err != nil {
		return nil, fmt.Errorf("load registry: %w", err)
	}
	reg.ApplyDatabaseURL("", getenv)
	return reg, nil
}
