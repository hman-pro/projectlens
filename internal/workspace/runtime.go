package workspace

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/hman-pro/projectlens/internal/config"
	"github.com/hman-pro/projectlens/internal/storage"
)

// Pool sizes (research R5).
const (
	catalogMaxConns = 4
	memberMaxConns  = 2
	memberIdleTime  = 60 * time.Second
)

// CLIMemberMaxConns is the member pool cap for a CLI command that opens one
// member: the write lock pins one connection for the whole run, so the
// command's own queries (some nested) need more than lens-mcp's two.
const CLIMemberMaxConns = 4

// MemberRuntime is one catalog member opened for use.
type MemberRuntime struct {
	Slug          string
	Path          string
	StorageSchema string
	Status        string // "active" or "missing"
	Config        *config.Config
	// DB is nil when the member is missing, not ready, or was not opened
	// (OpenMember for another slug).
	DB *storage.DB
	// NotReady is "missing" or "not_ready: <reason>"; empty when ready or not
	// opened.
	NotReady string
}

// Runtime is an opened workspace: the catalog pool and the member pools.
type Runtime struct {
	Registry  *Registry
	Workspace *Workspace
	Catalog   *storage.DB
	Members   map[string]*MemberRuntime
	Order     []string // member slugs, sorted
}

// Open opens the catalog pool and one pool per catalog member.
func Open(ctx context.Context, reg *Registry, ws *Workspace) (*Runtime, error) {
	return open(ctx, reg, ws, "", false, memberMaxConns)
}

// OpenMember is like Open but opens a pool only for slug, capped at maxConns
// connections (0 means the lens-mcp default of 2); the other members appear
// with DB nil and NotReady empty.
func OpenMember(ctx context.Context, reg *Registry, ws *Workspace, slug string, maxConns int32) (*Runtime, error) {
	if maxConns <= 0 {
		maxConns = memberMaxConns
	}
	return open(ctx, reg, ws, slug, true, maxConns)
}

// OpenCatalog opens only the catalog pool, for commands that read or write
// workspace knowledge and need no member (research R11).
func OpenCatalog(ctx context.Context, reg *Registry, ws *Workspace) (*storage.DB, error) {
	dbURL, err := reg.ConnectionURL()
	if err != nil {
		return nil, fmt.Errorf("open workspace %s: %w", ws.Slug, err)
	}
	return connectCatalog(ctx, dbURL, ws)
}

func connectCatalog(ctx context.Context, dbURL string, ws *Workspace) (*storage.DB, error) {
	cat, err := storage.ConnectScoped(ctx, dbURL, ws.CatalogSchema(),
		storage.PoolOptions{MaxConns: catalogMaxConns, MaxConnIdleTime: memberIdleTime})
	if err != nil {
		if errors.Is(err, storage.ErrSchemaMissing) {
			return nil, fmt.Errorf("open workspace %s catalog: run `lens migrate --workspace %s` first: %w", ws.Slug, ws.Slug, err)
		}
		return nil, fmt.Errorf("open workspace %s catalog: %w", ws.Slug, err)
	}
	return cat, nil
}

func open(ctx context.Context, reg *Registry, ws *Workspace, only string, single bool, maxConns int32) (*Runtime, error) {
	dbURL, err := reg.ConnectionURL()
	if err != nil {
		return nil, fmt.Errorf("open workspace %s: %w", ws.Slug, err)
	}
	cat, err := connectCatalog(ctx, dbURL, ws)
	if err != nil {
		return nil, err
	}
	rt := &Runtime{Registry: reg, Workspace: ws, Catalog: cat, Members: map[string]*MemberRuntime{}}
	fail := func(err error) (*Runtime, error) {
		rt.Close()
		return nil, err
	}

	rows, err := cat.ListRepos(ctx)
	if err != nil {
		return fail(fmt.Errorf("open workspace %s: %w", ws.Slug, err))
	}
	decls := map[string]RepoDecl{}
	for _, d := range ws.Repos {
		if slug, err := effectiveSlug(d); err == nil {
			decls[slug] = d
		}
	}
	for _, r := range rows {
		rt.Order = append(rt.Order, r.Slug)
	}
	sort.Strings(rt.Order)
	if single {
		if _, ok := indexOf(rt.Order, only); !ok {
			if onDisk(ws, decls, only) {
				return fail(fmt.Errorf("workspace %s has no member %q yet: the registry names it but the catalog does not list it; run `lens workspace sync --workspace %s` (members: %s)",
					ws.Slug, only, ws.Slug, strings.Join(rt.Order, ", ")))
			}
			return fail(fmt.Errorf("workspace %s has no member %q (members: %s)", ws.Slug, only, strings.Join(rt.Order, ", ")))
		}
	}

	for _, r := range rows {
		mr := &MemberRuntime{Slug: r.Slug, Path: r.Path, StorageSchema: r.StorageSchema, Status: r.Status}
		rt.Members[r.Slug] = mr
		m := Member{Slug: r.Slug, Path: r.Path, StorageSchema: r.StorageSchema, ConfigPath: decls[r.Slug].ConfigPath}
		if r.Status != "active" {
			mr.NotReady = "missing"
			// A missing member's config is best effort: its files may be gone.
			if cfg, err := LoadMemberConfig(ws, m, dbURL); err == nil {
				mr.Config = cfg
			}
			continue
		}
		cfg, err := LoadMemberConfig(ws, m, dbURL)
		if err != nil {
			mr.NotReady = "not_ready: " + err.Error()
			continue
		}
		mr.Config = cfg
		if single && r.Slug != only {
			continue
		}
		// The row is data: vet its schema before it reaches SQL or a pool
		// (constitution V).
		if err := CheckSchemaName(r.StorageSchema); err != nil {
			mr.NotReady = fmt.Sprintf("not_ready: invalid schema %q: %v", r.StorageSchema, err)
			continue
		}
		var exists bool
		if err := cat.Pool.QueryRow(ctx,
			`SELECT EXISTS(SELECT 1 FROM information_schema.schemata WHERE schema_name = $1)`,
			r.StorageSchema).Scan(&exists); err != nil {
			return fail(fmt.Errorf("open workspace %s: check schema %s: %w", ws.Slug, r.StorageSchema, err))
		}
		if !exists {
			mr.NotReady = fmt.Sprintf("not_ready: schema %s does not exist (run `lens migrate --workspace %s`)", r.StorageSchema, ws.Slug)
			continue
		}
		db, err := storage.ConnectScoped(ctx, dbURL, r.StorageSchema,
			storage.PoolOptions{MaxConns: maxConns, MaxConnIdleTime: memberIdleTime})
		if err != nil {
			mr.NotReady = "not_ready: " + err.Error()
			continue
		}
		mr.DB = db
	}
	return rt, nil
}

// onDisk reports whether slug is a member the registry names (declared, or
// discovered under root) even though the catalog does not list it yet.
func onDisk(ws *Workspace, decls map[string]RepoDecl, slug string) bool {
	if _, ok := decls[slug]; ok {
		return true
	}
	members, err := ws.Members()
	if err != nil {
		return false
	}
	for _, m := range members {
		if m.Slug == slug {
			return true
		}
	}
	return false
}

func indexOf(ss []string, s string) (int, bool) {
	for i, v := range ss {
		if v == s {
			return i, true
		}
	}
	return -1, false
}

// Member returns the runtime for slug, or an error listing the members.
func (rt *Runtime) Member(slug string) (*MemberRuntime, error) {
	if m, ok := rt.Members[slug]; ok {
		return m, nil
	}
	return nil, fmt.Errorf("unknown member %q (members: %s)", slug, strings.Join(rt.Order, ", "))
}

// Close closes every pool. It is safe on a nil Runtime.
func (rt *Runtime) Close() {
	if rt == nil {
		return
	}
	for _, m := range rt.Members {
		if m.DB != nil {
			m.DB.Close()
		}
	}
	if rt.Catalog != nil {
		rt.Catalog.Close()
	}
}
