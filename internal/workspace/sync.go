package workspace

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/hman-pro/projectlens/internal/storage"
)

// SyncReport says what Sync did. Every list is sorted by slug.
type SyncReport struct {
	Workspace   string
	Added       []string
	Reactivated []string
	Unchanged   []string
	// Missing lists the catalog rows that are missing after the sync, whether
	// newly marked or already missing.
	Missing []string
}

// Sync reconciles the catalog's observed membership with discovery and the
// registry's declarations (research R4). It inserts new members, reactivates
// members that reappeared, marks members that are no longer discovered or
// declared as missing, and migrates the schemas of added and reactivated
// members. It never deletes anything. The catalog must already be migrated.
func Sync(ctx context.Context, root *storage.DB, reg *Registry, ws *Workspace, migrationsDir string) (*SyncReport, error) {
	rep, _, err := syncMembers(ctx, root, reg, ws, migrationsDir)
	return rep, err
}

// syncMembers is Sync that also returns the member list it discovered.
func syncMembers(ctx context.Context, root *storage.DB, reg *Registry, ws *Workspace, migrationsDir string) (*SyncReport, []Member, error) {
	members, err := ws.Members()
	if err != nil {
		return nil, nil, fmt.Errorf("sync workspace %s: discover: %w", ws.Slug, err)
	}
	dbURL, err := reg.ConnectionURL()
	if err != nil {
		return nil, nil, fmt.Errorf("sync workspace %s: %w", ws.Slug, err)
	}
	cat, err := storage.ConnectScoped(ctx, dbURL, ws.CatalogSchema(), storage.PoolOptions{MaxConns: 2})
	if err != nil {
		return nil, nil, fmt.Errorf("sync workspace %s: open catalog (run `lens migrate --workspace %s` first): %w", ws.Slug, ws.Slug, err)
	}
	defer cat.Close()

	rep := &SyncReport{Workspace: ws.Slug}
	seen := make(map[string]bool, len(members))
	for _, m := range members {
		seen[m.Slug] = true
		change, err := cat.UpsertRepoSeen(ctx, m.Slug, m.Path, m.StorageSchema)
		if err != nil {
			return nil, nil, fmt.Errorf("sync workspace %s: %w", ws.Slug, err)
		}
		switch change {
		case storage.RepoAdded:
			rep.Added = append(rep.Added, m.Slug)
		case storage.RepoReactivated:
			rep.Reactivated = append(rep.Reactivated, m.Slug)
		default:
			rep.Unchanged = append(rep.Unchanged, m.Slug)
		}
		if change == storage.RepoAdded || change == storage.RepoReactivated {
			if err := root.MigrateInSchema(ctx, migrationsDir, m.StorageSchema); err != nil {
				return nil, nil, fmt.Errorf("sync workspace %s: migrate member %s: %w", ws.Slug, m.Slug, err)
			}
		}
	}

	rows, err := cat.ListRepos(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("sync workspace %s: %w", ws.Slug, err)
	}
	for _, r := range rows {
		if seen[r.Slug] {
			continue
		}
		if err := cat.MarkRepoMissing(ctx, r.Slug); err != nil {
			return nil, nil, fmt.Errorf("sync workspace %s: %w", ws.Slug, err)
		}
		rep.Missing = append(rep.Missing, r.Slug)
	}
	sort.Strings(rep.Added)
	sort.Strings(rep.Reactivated)
	sort.Strings(rep.Unchanged)
	sort.Strings(rep.Missing)
	return rep, members, nil
}

// Migrate migrates the workspace catalog, runs Sync, then migrates every
// active member's schema, or only onlyRepo when it is set (it must be a
// member of the workspace).
func Migrate(ctx context.Context, root *storage.DB, reg *Registry, ws *Workspace, migrationsDir, onlyRepo string) (*SyncReport, error) {
	members, err := ws.Members()
	if err != nil {
		return nil, fmt.Errorf("migrate workspace %s: discover: %w", ws.Slug, err)
	}
	bySlug := make(map[string]Member, len(members))
	slugs := make([]string, 0, len(members))
	for _, m := range members {
		bySlug[m.Slug] = m
		slugs = append(slugs, m.Slug)
	}
	if onlyRepo != "" {
		if _, ok := bySlug[onlyRepo]; !ok {
			return nil, fmt.Errorf("migrate workspace %s: %q is not a member (members: %s)",
				ws.Slug, onlyRepo, strings.Join(slugs, ", "))
		}
	}
	if err := root.MigrateCatalog(ctx, migrationsDir, ws.CatalogSchema()); err != nil {
		return nil, fmt.Errorf("migrate workspace %s: %w", ws.Slug, err)
	}
	rep, synced, err := syncMembers(ctx, root, reg, ws, migrationsDir)
	if err != nil {
		return nil, err
	}
	// Migrate from the list Sync used, not a second discovery.
	bySlug = make(map[string]Member, len(synced))
	slugs = slugs[:0]
	for _, m := range synced {
		bySlug[m.Slug] = m
		slugs = append(slugs, m.Slug)
	}
	fresh := map[string]bool{} // Sync just migrated these
	for _, slug := range append(append([]string{}, rep.Added...), rep.Reactivated...) {
		fresh[slug] = true
	}
	for _, slug := range slugs {
		if (onlyRepo != "" && slug != onlyRepo) || fresh[slug] {
			continue
		}
		m := bySlug[slug]
		if err := root.MigrateInSchema(ctx, migrationsDir, m.StorageSchema); err != nil {
			return nil, fmt.Errorf("migrate workspace %s: member %s: %w", ws.Slug, slug, err)
		}
	}
	return rep, nil
}

// Prune removes a missing member: it drops the member's schema, then deletes
// its member anchors and its catalog row in one transaction. An active member
// and an unknown slug are refused. The schema named by the catalog row is
// re-validated and must belong to this workspace's member prefix before the
// DROP, so a tampered row cannot drop an unrelated schema (constitution V).
func Prune(ctx context.Context, root *storage.DB, reg *Registry, ws *Workspace, repo string) error {
	dbURL, err := reg.ConnectionURL()
	if err != nil {
		return fmt.Errorf("prune %s: %w", repo, err)
	}
	cat, err := storage.ConnectScoped(ctx, dbURL, ws.CatalogSchema(), storage.PoolOptions{MaxConns: 2})
	if err != nil {
		return fmt.Errorf("prune %s: open catalog of workspace %s: %w", repo, ws.Slug, err)
	}
	defer cat.Close()

	rows, err := cat.ListRepos(ctx)
	if err != nil {
		return fmt.Errorf("prune %s: %w", repo, err)
	}
	var row *storage.RepoRecord
	slugs := make([]string, 0, len(rows))
	for i := range rows {
		slugs = append(slugs, rows[i].Slug)
		if rows[i].Slug == repo {
			row = &rows[i]
		}
	}
	if row == nil {
		return fmt.Errorf("prune: %q is not a member of workspace %s (members: %s)", repo, ws.Slug, strings.Join(slugs, ", "))
	}
	if row.Status != "missing" {
		return fmt.Errorf("repo %q is %s; prune only removes missing members (run lens workspace sync first)", repo, row.Status)
	}

	schema := row.StorageSchema
	if err := CheckSchemaName(schema); err != nil {
		return fmt.Errorf("prune %s: catalog schema %q is invalid: %w", repo, schema, err)
	}
	if schema != MemberSchemaName(ws.Slug, repo) && !strings.HasPrefix(schema, CatalogSchemaName(ws.Slug)+"__") {
		return fmt.Errorf("prune %s: schema %q is outside workspace %s's member schemas; refusing to drop it", repo, schema, ws.Slug)
	}

	if _, err := root.Pool.Exec(ctx, "DROP SCHEMA IF EXISTS "+storage.QuoteSchema(schema)+" CASCADE"); err != nil {
		return fmt.Errorf("prune %s: drop schema %s: %w", repo, schema, err)
	}
	tx, err := cat.Pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("prune %s: begin: %w", repo, err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after commit
	if _, err := tx.Exec(ctx, `DELETE FROM knowledge_member_anchors WHERE repo = $1`, repo); err != nil {
		return fmt.Errorf("prune %s: delete member anchors: %w", repo, err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM repos WHERE slug = $1`, repo); err != nil {
		return fmt.Errorf("prune %s: delete repo row: %w", repo, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("prune %s: commit: %w", repo, err)
	}
	return nil
}
