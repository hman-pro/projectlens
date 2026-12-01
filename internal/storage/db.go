package storage

import (
	"context"
	"fmt"
	"io/fs"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// DB wraps a pgxpool.Pool to provide application-level database operations.
type DB struct {
	Pool *pgxpool.Pool
}

// ConnectRoot creates an unscoped connection pool to the given database URL.
// It is the unscoped pool for migrations, sync and DDL; never for project
// tables, which are reached only through a ConnectScoped pool.
func ConnectRoot(ctx context.Context, databaseURL string) (*DB, error) {
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		return nil, fmt.Errorf("storage: connect: %w", err)
	}
	return &DB{Pool: pool}, nil
}

// PoolOptions tunes a scoped pool. Zero values keep the pgx defaults.
type PoolOptions struct {
	// MaxConns caps the pool size. Ignored when the URL sets pool_max_conns.
	MaxConns int32
	// MaxConnIdleTime closes connections idle for longer than this.
	MaxConnIdleTime time.Duration
}

// applyPoolOptions applies opts to cfg. An explicit pool_max_conns in the
// database URL takes precedence over opts.MaxConns.
func applyPoolOptions(cfg *pgxpool.Config, databaseURL string, opts PoolOptions) {
	if opts.MaxConns > 0 && !urlSetsPoolMaxConns(databaseURL) {
		cfg.MaxConns = opts.MaxConns
	}
	if opts.MaxConnIdleTime > 0 {
		cfg.MaxConnIdleTime = opts.MaxConnIdleTime
	}
}

func urlSetsPoolMaxConns(databaseURL string) bool {
	if u, err := url.Parse(databaseURL); err == nil && u.Query().Has("pool_max_conns") {
		return true
	}
	// Key/value DSN form: "host=... pool_max_conns=4".
	for _, f := range strings.Fields(databaseURL) {
		if strings.HasPrefix(f, "pool_max_conns=") {
			return true
		}
	}
	return false
}

// ConnectScoped creates a pgxpool pinned to the given storage schema. Every
// borrowed connection has search_path = "<schema>",public set in AfterConnect,
// after asserting the schema exists. Identifier safety relies on the caller
// passing a value already vetted by projects.ValidateStorageSchema.
func ConnectScoped(ctx context.Context, databaseURL, storageSchema string, opts PoolOptions) (*DB, error) {
	cfg, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("storage: parse config: %w", err)
	}
	applyPoolOptions(cfg, databaseURL, opts)
	// AfterConnect runs once per physical connection (not per checkout), which
	// is the right hook for pinning search_path: pgxpool caches the resulting
	// conn so every borrow inherits the scope without re-issuing the SET.
	cfg.AfterConnect = func(ctx context.Context, conn *pgx.Conn) error {
		if err := AssertSchemaExists(ctx, conn, storageSchema); err != nil {
			return err
		}
		return PinSearchPath(ctx, conn, storageSchema)
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("storage: connect scoped: %w", err)
	}
	// Force at least one connection so AfterConnect runs and surfaces errors now.
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("storage: ping scoped pool: %w", err)
	}
	return &DB{Pool: pool}, nil
}

// Close shuts down the connection pool.
func (db *DB) Close() {
	db.Pool.Close()
}

// Ping verifies the database connection is alive.
func (db *DB) Ping(ctx context.Context) error {
	return db.Pool.Ping(ctx)
}

// vectorExtensionLockKey is the advisory lock key ("plvector") that
// serializes CREATE EXTENSION vector across sessions.
const vectorExtensionLockKey int64 = 0x706c766563746f72

// EnsureVectorExtension creates the database-global pgvector extension if it
// is missing. Two sessions running CREATE EXTENSION IF NOT EXISTS at once on
// a database without it can both pass the existence check, and one then fails
// on pg_extension's unique index; a transaction-scoped advisory lock makes
// the check and the create one step.
func (db *DB) EnsureVectorExtension(ctx context.Context) error {
	tx, err := db.Pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: ensure vector: begin: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", vectorExtensionLockKey); err != nil {
		return fmt.Errorf("storage: ensure vector: lock: %w", err)
	}
	if _, err := tx.Exec(ctx, "CREATE EXTENSION IF NOT EXISTS vector"); err != nil {
		return fmt.Errorf("storage: create extension vector: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("storage: ensure vector: commit: %w", err)
	}
	return nil
}

// MigrateInSchema runs all .up.sql files at the root of migrations inside the given
// storage schema. The pgvector extension is database-global and is created
// in public; project tables live in the storage schema. Schema_migrations
// bookkeeping is created inside the storage schema.
//
// storageSchema MUST already be vetted by projects.ValidateStorageSchema.
func (db *DB) MigrateInSchema(ctx context.Context, migrations fs.FS, storageSchema string) error {
	if storageSchema == "" {
		return fmt.Errorf("storage: MigrateInSchema requires storage_schema")
	}
	quoted := QuoteSchema(storageSchema)

	// 1. Ensure pgvector exists at database scope (idempotent).
	if err := db.EnsureVectorExtension(ctx); err != nil {
		return err
	}
	// 2. Create the storage schema if missing.
	if _, err := db.Pool.Exec(ctx, "CREATE SCHEMA IF NOT EXISTS "+quoted); err != nil {
		return fmt.Errorf("storage: create schema %s: %w", quoted, err)
	}

	// Acquire one connection and pin its search_path for all subsequent statements.
	conn, err := db.Pool.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("storage: acquire conn: %w", err)
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, "SET search_path TO "+quoted+",public"); err != nil {
		return fmt.Errorf("storage: set search_path: %w", err)
	}

	// 3. Bookkeeping table inside the storage schema.
	const createTracker = `CREATE TABLE IF NOT EXISTS schema_migrations (
		name TEXT PRIMARY KEY,
		applied_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
	)`
	if _, err := conn.Exec(ctx, createTracker); err != nil {
		return fmt.Errorf("storage: create migration tracker in %s: %w", quoted, err)
	}

	files, err := ReadMigrationFiles(migrations)
	if err != nil {
		return fmt.Errorf("storage: migrate: %w", err)
	}

	for _, mf := range files {
		var exists bool
		if err := conn.QueryRow(ctx,
			"SELECT EXISTS(SELECT 1 FROM schema_migrations WHERE name = $1)", mf.Name,
		).Scan(&exists); err != nil {
			return fmt.Errorf("storage: check migration %s in %s: %w", mf.Name, quoted, err)
		}
		if exists {
			continue
		}
		sql := mf.SQL
		if _, err := conn.Exec(ctx, sql); err != nil {
			return fmt.Errorf("storage: migrate %s in %s: %w", mf.Name, quoted, err)
		}
		if _, err := conn.Exec(ctx,
			"INSERT INTO schema_migrations (name) VALUES ($1)", mf.Name,
		); err != nil {
			return fmt.Errorf("storage: record migration %s in %s: %w", mf.Name, quoted, err)
		}
	}
	return nil
}

// MigrationFile holds a single parsed migration.
type MigrationFile struct {
	Name string
	SQL  string
}

// ReadMigrationFiles reads all *.up.sql files at the root of fsys, sorted by
// name. Subdirectories (the catalog chain) are not descended into.
func ReadMigrationFiles(fsys fs.FS) ([]MigrationFile, error) {
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, fmt.Errorf("read migrations dir: %w", err)
	}

	var files []MigrationFile
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if !strings.HasSuffix(e.Name(), ".up.sql") {
			continue
		}
		files = append(files, MigrationFile{Name: e.Name()})
	}

	sort.Slice(files, func(i, j int) bool {
		return files[i].Name < files[j].Name
	})

	for i := range files {
		data, err := fs.ReadFile(fsys, files[i].Name)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", files[i].Name, err)
		}
		files[i].SQL = string(data)
	}

	return files, nil
}
