package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/jackc/pgx/v5"
)

// CatalogMigrationsSubdir is the directory, under the repository migrations
// directory, that holds the catalog-only migration chain.
const CatalogMigrationsSubdir = "catalog"

// MigrateCatalog migrates a workspace catalog schema: the full repository
// migration chain first, then the catalog-only chain in migrationsDir/catalog.
// Both run inside schema, which MUST already be vetted by
// projects.ValidateStorageSchema. Call it on the root (unscoped) DB.
func (db *DB) MigrateCatalog(ctx context.Context, migrationsDir, schema string) error {
	if err := db.MigrateInSchema(ctx, migrationsDir, schema); err != nil {
		return fmt.Errorf("storage: migrate catalog repo chain: %w", err)
	}
	if err := db.MigrateInSchema(ctx, filepath.Join(migrationsDir, CatalogMigrationsSubdir), schema); err != nil {
		return fmt.Errorf("storage: migrate catalog chain: %w", err)
	}
	return nil
}

// RepoRecord is one row of the catalog's repos table: the observed membership
// of a workspace.
type RepoRecord struct {
	Slug          string
	Path          string
	StorageSchema string
	Status        string // "active" or "missing"
	DiscoveredAt  time.Time
	LastSeenAt    time.Time
	MissingSince  *time.Time
}

// RepoChange says what UpsertRepoSeen did.
type RepoChange string

const (
	RepoUnchanged   RepoChange = "unchanged"
	RepoAdded       RepoChange = "added"
	RepoReactivated RepoChange = "reactivated"
)

// ListRepos returns every catalog repo, ordered by slug.
func (db *DB) ListRepos(ctx context.Context) ([]RepoRecord, error) {
	rows, err := db.Pool.Query(ctx, `
		SELECT slug, path, storage_schema, status, discovered_at, last_seen_at, missing_since
		FROM repos ORDER BY slug`)
	if err != nil {
		return nil, fmt.Errorf("storage: list repos: %w", err)
	}
	defer rows.Close()
	var out []RepoRecord
	for rows.Next() {
		var r RepoRecord
		if err := rows.Scan(&r.Slug, &r.Path, &r.StorageSchema, &r.Status,
			&r.DiscoveredAt, &r.LastSeenAt, &r.MissingSince); err != nil {
			return nil, fmt.Errorf("storage: scan repo: %w", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: list repos: %w", err)
	}
	return out, nil
}

// UpsertRepoSeen records that sync saw the member: it inserts an active row,
// or refreshes last_seen_at (and path) on an existing one, reactivating it if
// it was missing. The result says whether the row was added, reactivated or
// merely refreshed.
func (db *DB) UpsertRepoSeen(ctx context.Context, slug, path, schema string) (RepoChange, error) {
	tx, err := db.Pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return "", fmt.Errorf("storage: upsert repo: begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var prev string
	err = tx.QueryRow(ctx, `SELECT status FROM repos WHERE slug = $1 FOR UPDATE`, slug).Scan(&prev)
	change := RepoUnchanged
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		change = RepoAdded
		if _, err := tx.Exec(ctx, `
			INSERT INTO repos (slug, path, storage_schema, status) VALUES ($1, $2, $3, 'active')`,
			slug, path, schema); err != nil {
			return "", fmt.Errorf("storage: insert repo %s: %w", slug, err)
		}
	case err != nil:
		return "", fmt.Errorf("storage: lookup repo %s: %w", slug, err)
	default:
		if prev == "missing" {
			change = RepoReactivated
		}
		if _, err := tx.Exec(ctx, `
			UPDATE repos SET path = $2, storage_schema = $3, status = 'active',
			       last_seen_at = now(), missing_since = NULL
			WHERE slug = $1`, slug, path, schema); err != nil {
			return "", fmt.Errorf("storage: update repo %s: %w", slug, err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return "", fmt.Errorf("storage: upsert repo %s: commit: %w", slug, err)
	}
	return change, nil
}

// MarkRepoMissing sets an active repo to missing. An already-missing repo
// keeps its original missing_since.
func (db *DB) MarkRepoMissing(ctx context.Context, slug string) error {
	if _, err := db.Pool.Exec(ctx, `
		UPDATE repos SET status = 'missing', missing_since = now()
		WHERE slug = $1 AND status = 'active'`, slug); err != nil {
		return fmt.Errorf("storage: mark repo %s missing: %w", slug, err)
	}
	return nil
}

// DeleteRepo removes a repo row. Callers prune only missing repos.
func (db *DB) DeleteRepo(ctx context.Context, slug string) error {
	if _, err := db.Pool.Exec(ctx, `DELETE FROM repos WHERE slug = $1`, slug); err != nil {
		return fmt.Errorf("storage: delete repo %s: %w", slug, err)
	}
	return nil
}

// MemberOutcome is one member's result inside a workspace run.
type MemberOutcome struct {
	Outcome    string `json:"outcome"` // succeeded, failed or skipped
	Reason     string `json:"reason,omitempty"`
	DurationMS int64  `json:"duration_ms"`
}

// WorkspaceRun is one row of the catalog's workspace_runs table.
type WorkspaceRun struct {
	ID          int64
	Command     string
	StartedAt   time.Time
	CompletedAt *time.Time
	Status      string // running, completed or failed
	Members     map[string]MemberOutcome
}

// StartWorkspaceRun inserts a running workspace run and returns its id.
func (db *DB) StartWorkspaceRun(ctx context.Context, command string) (int64, error) {
	var id int64
	if err := db.Pool.QueryRow(ctx,
		`INSERT INTO workspace_runs (command, status) VALUES ($1, 'running') RETURNING id`,
		command).Scan(&id); err != nil {
		return 0, fmt.Errorf("storage: start workspace run: %w", err)
	}
	return id, nil
}

// FinishWorkspaceRun records the final status and per-member outcomes.
// status must be "completed" or "failed".
func (db *DB) FinishWorkspaceRun(ctx context.Context, id int64, status string, members map[string]MemberOutcome) error {
	if members == nil {
		members = map[string]MemberOutcome{}
	}
	raw, err := json.Marshal(members)
	if err != nil {
		return fmt.Errorf("storage: marshal workspace run members: %w", err)
	}
	tag, err := db.Pool.Exec(ctx, `
		UPDATE workspace_runs SET status = $2, completed_at = now(), members = $3
		WHERE id = $1`, id, status, raw)
	if err != nil {
		return fmt.Errorf("storage: finish workspace run %d: %w", id, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("storage: finish workspace run %d: no such run", id)
	}
	return nil
}

// LatestWorkspaceRun returns the most recently started run, or nil, nil when
// the catalog has none.
func (db *DB) LatestWorkspaceRun(ctx context.Context) (*WorkspaceRun, error) {
	return db.scanWorkspaceRun(ctx, `
		SELECT id, command, started_at, completed_at, status, members
		FROM workspace_runs ORDER BY id DESC LIMIT 1`)
}

// WorkspaceRun returns the run with the given id, or nil, nil when absent.
func (db *DB) WorkspaceRun(ctx context.Context, id int64) (*WorkspaceRun, error) {
	return db.scanWorkspaceRun(ctx, `
		SELECT id, command, started_at, completed_at, status, members
		FROM workspace_runs WHERE id = $1`, id)
}

func (db *DB) scanWorkspaceRun(ctx context.Context, query string, args ...any) (*WorkspaceRun, error) {
	var (
		r   WorkspaceRun
		raw []byte
	)
	err := db.Pool.QueryRow(ctx, query, args...).Scan(
		&r.ID, &r.Command, &r.StartedAt, &r.CompletedAt, &r.Status, &raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("storage: workspace run: %w", err)
	}
	if err := json.Unmarshal(raw, &r.Members); err != nil {
		return nil, fmt.Errorf("storage: decode workspace run members: %w", err)
	}
	return &r, nil
}

// MemberAnchor ties a catalog knowledge entry to a symbol, file, package or
// table in a member schema. Repo is the member slug and is deliberately not a
// foreign key, so anchors survive until the member is pruned.
type MemberAnchor struct {
	KnowledgeID int64
	Repo        string
	AnchorType  string // symbol, file, package or table
	Ref         string // canonical ref from the member resolver
	RawRef      string // the ref as given
}

// InsertMemberAnchor stores a member anchor. Inserting an existing key is a
// no-op.
func (db *DB) InsertMemberAnchor(ctx context.Context, a MemberAnchor) error {
	if _, err := db.Pool.Exec(ctx, `
		INSERT INTO knowledge_member_anchors (knowledge_id, repo, anchor_type, ref, raw_ref)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT DO NOTHING`,
		a.KnowledgeID, a.Repo, a.AnchorType, a.Ref, a.RawRef); err != nil {
		return fmt.Errorf("storage: insert member anchor: %w", err)
	}
	return nil
}

// KnowledgeIDsForMemberAnchor returns the ids of knowledge entries anchored to
// (repo, anchorType) where ref matches the canonical ref or the raw ref,
// ordered by id and capped at limit.
func (db *DB) KnowledgeIDsForMemberAnchor(ctx context.Context, repo, anchorType, ref string, limit int) ([]int64, error) {
	rows, err := db.Pool.Query(ctx, `
		SELECT DISTINCT knowledge_id FROM knowledge_member_anchors
		WHERE repo = $1 AND anchor_type = $2 AND (ref = $3 OR raw_ref = $3)
		ORDER BY knowledge_id LIMIT $4`, repo, anchorType, ref, limit)
	if err != nil {
		return nil, fmt.Errorf("storage: member anchor lookup: %w", err)
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("storage: scan member anchor: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: member anchor lookup: %w", err)
	}
	return ids, nil
}

// DeleteMemberAnchorsForRepo removes every anchor for a member slug.
func (db *DB) DeleteMemberAnchorsForRepo(ctx context.Context, repo string) error {
	if _, err := db.Pool.Exec(ctx,
		`DELETE FROM knowledge_member_anchors WHERE repo = $1`, repo); err != nil {
		return fmt.Errorf("storage: delete member anchors for %s: %w", repo, err)
	}
	return nil
}
