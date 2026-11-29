package agentsetup

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/hman-pro/projectlens/internal/workspace"
)

const defaultMCPPort = 8484

// ErrInvalidFlag reports a --url or --port value that cannot be written into
// agent config.
var ErrInvalidFlag = errors.New("invalid flag")

// ResolveOpts carries the flags that influence target, URL, and asset resolution.
type ResolveOpts struct {
	Workspace    string // --workspace
	Repo         string // --repo (member slug)
	RegistryPath string // --registry; empty means search (research R1)
	URL          string // --url
	Port         int    // --port; 0 means unset
	Assets       string // --assets
}

// loadRegistry finds and loads the workspace registry. The old projects.yaml
// format surfaces workspace.FindRegistry's conversion error.
func loadRegistry(env Env, o ResolveOpts) (*workspace.Registry, error) {
	path, err := workspace.FindRegistry(o.RegistryPath, env.Getenv, env.Cwd, env.BakedCheckout)
	if err != nil {
		return nil, err
	}
	reg, err := workspace.LoadRegistry(path)
	if err != nil {
		return nil, fmt.Errorf("load registry: %w", err)
	}
	return reg, nil
}

// findMember returns the workspace slug and member named by --workspace and --repo.
func findMember(reg *workspace.Registry, o ResolveOpts) (string, workspace.Member, error) {
	ws, err := reg.Workspace(o.Workspace)
	if err != nil {
		return "", workspace.Member{}, fmt.Errorf("registry %s: %w", reg.Path, err)
	}
	members, err := ws.Members()
	if err != nil {
		return "", workspace.Member{}, fmt.Errorf("registry %s: %w", reg.Path, err)
	}
	var slugs []string
	for _, m := range members {
		if m.Slug == o.Repo {
			return ws.Slug, m, nil
		}
		slugs = append(slugs, m.Slug)
	}
	return "", workspace.Member{}, fmt.Errorf("registry %s: workspace %s has no repository %q (members: %s)",
		reg.Path, ws.Slug, o.Repo, strings.Join(slugs, ", "))
}

// ResolveTarget picks the git work tree to install into: the --repo member's
// path, else the git root of the current directory.
func ResolveTarget(env Env, o ResolveOpts) (Target, error) {
	if o.Repo != "" {
		reg, err := loadRegistry(env, o)
		if err != nil {
			return Target{}, err
		}
		_, m, err := findMember(reg, o)
		if err != nil {
			return Target{}, err
		}
		return OpenTarget(m.Path)
	}
	root, err := GitRoot(env.Cwd)
	if err != nil {
		return Target{}, fmt.Errorf("not inside a git repository; run from the target repo or pass --repo <slug>: %w", err)
	}
	return OpenTarget(root)
}

func samePath(a, b string) bool {
	ra, err := filepath.EvalSymlinks(a)
	if err != nil {
		return false
	}
	rb, err := filepath.EvalSymlinks(b)
	if err != nil {
		return false
	}
	return ra == rb
}

// checkPortFlag rejects a --port outside 1-65535; 0 means unset.
func (o ResolveOpts) checkPortFlag() error {
	if o.Port < 0 || o.Port > 65535 {
		return fmt.Errorf("%w: --port %d is not a port number (1-65535)", ErrInvalidFlag, o.Port)
	}
	return nil
}

func (o ResolveOpts) port(env Env) (int, error) {
	if err := o.checkPortFlag(); err != nil {
		return 0, err
	}
	if o.Port != 0 {
		return o.Port, nil
	}
	if env.Getenv != nil {
		if s := env.Getenv("PROJECTLENS_MCP_PORT"); s != "" {
			n, err := strconv.Atoi(s)
			if err != nil || n <= 0 || n > 65535 {
				return 0, fmt.Errorf("invalid PROJECTLENS_MCP_PORT %q", s)
			}
			return n, nil
		}
	}
	return defaultMCPPort, nil
}

// checkURL accepts an http or https URL with a host that can be written into a
// JSON string or a TOML basic string as is.
func checkURL(s string) error {
	bad := func(why string) error {
		return fmt.Errorf("%w: --url %q %s", ErrInvalidFlag, s, why)
	}
	if strings.ContainsAny(s, `"\`) {
		return bad(`contains a quote or backslash`)
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return bad("contains a control character")
		}
	}
	u, err := url.Parse(s)
	if err != nil {
		return bad("is not a URL")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return bad("must start with http:// or https://")
	}
	if u.Hostname() == "" {
		return bad("has no host")
	}
	if p := u.Port(); p != "" {
		if n, err := strconv.Atoi(p); err != nil || n < 1 || n > 65535 {
			return bad("has a port outside 1-65535")
		}
	}
	return nil
}

// ResolveURL decides the MCP URL written into agent config. A bad --url or
// --port is an ErrInvalidFlag error.
func ResolveURL(env Env, o ResolveOpts, t Target) (string, error) {
	if err := o.checkPortFlag(); err != nil {
		return "", err
	}
	if o.URL != "" {
		if err := checkURL(o.URL); err != nil {
			return "", err
		}
		return o.URL, nil
	}
	port, err := o.port(env)
	if err != nil {
		return "", err
	}
	memberURL := func(ws, repo string) string {
		return fmt.Sprintf("http://localhost:%d/%s/%s/mcp", port, ws, repo)
	}
	reg, err := loadRegistry(env, o)
	if err != nil {
		return "", err
	}
	if o.Repo != "" {
		wsSlug, m, err := findMember(reg, o)
		if err != nil {
			return "", err
		}
		return memberURL(wsSlug, m.Slug), nil
	}
	ws, repo, err := matchMember(reg, o.Workspace, t.Root)
	if err != nil {
		return "", err
	}
	return memberURL(ws, repo), nil
}

// matchMember finds the one workspace member whose path is root, across all
// workspaces or only within workspace when given.
func matchMember(reg *workspace.Registry, workspaceSlug, root string) (wsSlug, repoSlug string, err error) {
	var scope []workspace.Workspace
	if workspaceSlug != "" {
		ws, err := reg.Workspace(workspaceSlug)
		if err != nil {
			return "", "", fmt.Errorf("registry %s: %w", reg.Path, err)
		}
		scope = []workspace.Workspace{*ws}
	} else {
		scope = reg.Workspaces
	}
	var matches []string
	for i := range scope {
		members, err := scope[i].Members()
		if err != nil {
			if workspaceSlug != "" {
				return "", "", fmt.Errorf("registry %s: %w", reg.Path, err)
			}
			continue // an unreadable workspace cannot match; the others still can
		}
		for _, m := range members {
			if samePath(m.Path, root) {
				matches = append(matches, scope[i].Slug+"/"+m.Slug)
			}
		}
	}
	switch len(matches) {
	case 1:
		ws, repo, _ := strings.Cut(matches[0], "/")
		return ws, repo, nil
	case 0:
		return "", "", fmt.Errorf("repository %s is not a member of any workspace in %s; add it to a workspace (root: or repos:) and run lens workspace sync, or pass --url",
			root, reg.Path)
	}
	return "", "", fmt.Errorf("registry %s has several members for %s (%s): pass --workspace <slug> and --repo <slug>, or --url <url>",
		reg.Path, root, strings.Join(matches, ", "))
}

// ResolveAssets locates the canonical agent assets directory.
func ResolveAssets(env Env, o ResolveOpts) (string, error) {
	dir := o.Assets
	if dir == "" && env.BakedCheckout != "" {
		dir = filepath.Join(env.BakedCheckout, "agent")
	}
	if dir != "" {
		if fi, err := os.Stat(filepath.Join(dir, "skills")); err == nil && fi.IsDir() {
			return dir, nil
		}
	}
	return "", errors.New("canonical agent assets not found; pass --assets <path-to-projectlens>/agent")
}
