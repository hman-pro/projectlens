package storage

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// querier runs SQL. *pgxpool.Pool and pgx.Tx both satisfy it, so a query
// function can run on the pool or inside a caller's transaction.
type querier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// KnowledgeTx is one save_knowledge write unit: a transaction on a single
// pooled connection that holds a transaction-scoped advisory lock. Every
// statement of the unit (dedup check, insert, anchor writes) runs on that
// connection, so concurrent saves never wait on a second connection from the
// same pool while holding the first. The lock is released at commit or
// rollback.
type KnowledgeTx struct {
	tx pgx.Tx
}

// BeginKnowledgeTx begins a transaction and takes pg_advisory_xact_lock(lockKey)
// inside it. The caller must Commit or Rollback.
func (db *DB) BeginKnowledgeTx(ctx context.Context, lockKey int64) (*KnowledgeTx, error) {
	tx, err := db.Pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return nil, fmt.Errorf("storage: knowledge tx: begin: %w", err)
	}
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", lockKey); err != nil {
		_ = tx.Rollback(context.WithoutCancel(ctx))
		return nil, fmt.Errorf("storage: knowledge tx: lock: %w", err)
	}
	return &KnowledgeTx{tx: tx}, nil
}

// FindRecentDuplicate is FindRecentDuplicateKnowledge inside the
// transaction. It runs in a savepoint, so a failed lookup leaves the
// transaction usable and the caller can still insert.
func (k *KnowledgeTx) FindRecentDuplicate(ctx context.Context, source, title, body, category string, window time.Duration) (int64, error) {
	sp, err := k.tx.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("storage: dedup savepoint: %w", err)
	}
	id, err := findRecentDuplicateKnowledge(ctx, sp, source, title, body, category, window)
	if err != nil {
		_ = sp.Rollback(ctx)
		return 0, err
	}
	if err := sp.Commit(ctx); err != nil {
		return 0, fmt.Errorf("storage: dedup release savepoint: %w", err)
	}
	return id, nil
}

// InsertEntry inserts the entry and its paired chunk inside the transaction.
func (k *KnowledgeTx) InsertEntry(ctx context.Context, e *KnowledgeEntry) (entryID, chunkID int64, err error) {
	entryID, chunkID, err = insertKnowledgeEntry(ctx, k.tx, e)
	if err != nil {
		return 0, 0, err
	}
	e.ID = entryID
	return entryID, chunkID, nil
}

// InsertAnchorEdges writes a knowledge_about edge for each resolved anchor
// (from ResolveKnowledgeAnchors on the same schema).
func (k *KnowledgeTx) InsertAnchorEdges(ctx context.Context, knowledgeID int64, resolutions []AnchorResolution) error {
	return insertKnowledgeAnchorEdges(ctx, k.tx, knowledgeID, resolutions)
}

// InsertMemberAnchor stores a catalog member anchor inside a savepoint, so a
// failed write is reported to the caller without aborting the transaction.
func (k *KnowledgeTx) InsertMemberAnchor(ctx context.Context, a MemberAnchor) error {
	sp, err := k.tx.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: member anchor savepoint: %w", err)
	}
	if err := insertMemberAnchor(ctx, sp, a); err != nil {
		_ = sp.Rollback(ctx)
		return err
	}
	if err := sp.Commit(ctx); err != nil {
		return fmt.Errorf("storage: member anchor release savepoint: %w", err)
	}
	return nil
}

// Commit commits the unit and releases the advisory lock.
func (k *KnowledgeTx) Commit(ctx context.Context) error {
	if err := k.tx.Commit(ctx); err != nil {
		return fmt.Errorf("storage: knowledge tx: commit: %w", err)
	}
	return nil
}

// Rollback rolls the unit back and releases the advisory lock. It is a no-op
// after Commit, and runs even when ctx is cancelled.
func (k *KnowledgeTx) Rollback(ctx context.Context) {
	_ = k.tx.Rollback(context.WithoutCancel(ctx))
}
