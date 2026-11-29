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
	return open(ctx, reg, ws, "", false)
}

// OpenMember is like Open but opens a pool only for slug; the other members
// appear with DB nil and NotReady empty.
func OpenMember(ctx context.Context, reg *Registry, ws *Workspace, slug string) (*Runtime, error) {
	return open(ctx, reg, ws, slug, true)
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

func open(ctx context.Context, reg *Registry, ws *Workspace, only string, single bool) (*Runtime, error) {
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
			storage.PoolOptions{MaxConns: memberMaxConns, MaxConnIdleTime: memberIdleTime})
		if err != nil {
			mr.NotReady = "not_ready: " + err.Error()
			continue
		}
		mr.DB = db
	}
	return rt, nil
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
