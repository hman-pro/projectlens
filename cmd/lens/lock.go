package main

import (
	"context"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/hman-pro/projectlens/internal/config"
	"github.com/hman-pro/projectlens/internal/logger"
	"github.com/hman-pro/projectlens/internal/storage"
	"github.com/hman-pro/projectlens/internal/storage/writelock"
	"github.com/hman-pro/projectlens/internal/workspace"
	"github.com/hman-pro/projectlens/migrations"
)

// LockedCmd is the body shape for write-locked subcommands. It receives
// the already-loaded config, the resolved repo path, the open DB, and
// the cobra command — everything the original RunE had access to.
type LockedCmd func(ctx context.Context, cmd *cobra.Command, db *storage.DB, cfg *config.Config, repoPath string) error

// acquireOrExit takes the writer lock or, on ErrBusy, prints the
// holder's identity to stderr and exits with code 75 (sysexits
// EX_TEMPFAIL).
func acquireOrExit(ctx context.Context, db *storage.DB, cmdName, schema string) (*writelock.Lock, error) {
	lock, err := writelock.Acquire(ctx, db, cmdName, schema)
	if err != nil {
		if be, ok := err.(writelock.ErrBusy); ok {
			fmt.Fprintln(os.Stderr, be.Error())
			os.Exit(75)
		}
		return nil, err
	}
	return lock, nil
}

// withWriteLock wraps an index command's RunE. With --repo it runs that
// member under its write lock, exiting 75 when the lock is busy. Without
// --repo it syncs the workspace and runs every active member (runIndexAll).
func withWriteLock(cmdName string, run LockedCmd) func(*cobra.Command, []string) error {
	return indexRunE(cmdName, false, run)
}

// withWriteLockAfterMigrate is the bootstrap variant: with --repo it
// migrates the catalog and that member's schema first, unlocked
// (migrations are idempotent and create the lock table), then takes the
// lock. Without --repo it behaves like withWriteLock, whose implicit sync
// migrates every member.
func withWriteLockAfterMigrate(cmdName string, run LockedCmd) func(*cobra.Command, []string) error {
	return indexRunE(cmdName, true, run)
}

func indexRunE(cmdName string, migrateFirst bool, run LockedCmd) func(*cobra.Command, []string) error {
	return func(cmd *cobra.Command, _ []string) error {
		ctx := cmd.Context()
		if ctx == nil {
			ctx = context.Background()
		}
		sc, err := loadScope(cmd)
		if err != nil {
			return err
		}
		if err := validateDataDeclaration(sc); err != nil {
			return err
		}
		if sc.Repo == "" {
			return runIndexAll(ctx, cmd, sc, cmdName, run)
		}
		slug, err := sc.memberSlug()
		if err != nil {
			return err
		}
		if migrateFirst {
			if err := implicitSync(ctx, cmd, sc, slug); err != nil {
				return err
			}
		}
		cs, err := openNamedMember(ctx, sc, slug)
		if err != nil {
			return err
		}
		defer cs.Close()
		lock, err := acquireOrExit(ctx, cs.DB(), cmdName, cs.StorageSchema())
		if err != nil {
			return err
		}
		defer func() { _ = lock.Release(context.Background()) }()
		return run(ctx, cmd, cs.DB(), cs.Config(), cs.RepoPath())
	}
}

// runIndexAll is a workspace-wide index run: the implicit sync (research
// R4), then every catalog member in slug order through runMembers. Each
// member is opened on its own (one member pool at a time) and run under its
// own write lock; a busy lock fails that member instead of exiting.
func runIndexAll(ctx context.Context, cmd *cobra.Command, sc *scope, cmdName string, run LockedCmd) error {
	if err := implicitSync(ctx, cmd, sc, ""); err != nil {
		return err
	}
	dbURL, err := sc.Registry.ConnectionURL()
	if err != nil {
		return err
	}
	cat, err := storage.ConnectScoped(ctx, dbURL, sc.Workspace.CatalogSchema(),
		storage.PoolOptions{MaxConns: 2})
	if err != nil {
		return fmt.Errorf("open workspace %s catalog: %w", sc.Workspace.Slug, err)
	}
	defer cat.Close()
	rows, err := cat.ListRepos(ctx)
	if err != nil {
		return fmt.Errorf("workspace %s: %w", sc.Workspace.Slug, err)
	}
	targets := make([]memberTarget, 0, len(rows))
	for _, r := range rows {
		t := memberTarget{Slug: r.Slug}
		if r.Status != "active" {
			t.Skip = r.Status
		}
		targets = append(targets, t)
	}
	return runMembers(ctx, cmd.OutOrStdout(), cat, cmdName, targets,
		func(ctx context.Context, slug string) error {
			rt, err := workspace.OpenMember(ctx, sc.Registry, sc.Workspace, slug, workspace.CLIMemberMaxConns)
			if err != nil {
				return err
			}
			defer rt.Close()
			m := rt.Members[slug]
			if m.DB == nil {
				return skipMember(m.NotReady)
			}
			restore := logger.Bind(slug, m.StorageSchema)
			defer restore()
			logger.Stage(fmt.Sprintf("%s: %s", slug, cmdName))
			lock, err := writelock.Acquire(ctx, m.DB, cmdName, m.StorageSchema)
			if err != nil {
				return err
			}
			defer func() { _ = lock.Release(context.Background()) }()
			return run(ctx, cmd, m.DB, m.Config, m.Path)
		})
}

// migrateWorkspace runs workspace.Migrate: the catalog, the sync, then the
// member schemas (only onlyRepo's when set).
func migrateWorkspace(ctx context.Context, sc *scope, onlyRepo string) (*workspace.SyncReport, error) {
	root, err := connectRoot(ctx, sc.Registry)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return workspace.Migrate(ctx, root, sc.Registry, sc.Workspace, migrations.FS, onlyRepo)
}

// implicitSync is migrateWorkspace for index commands: it reports the sync
// on stderr only when membership changed.
func implicitSync(ctx context.Context, cmd *cobra.Command, sc *scope, onlyRepo string) error {
	rep, err := migrateWorkspace(ctx, sc, onlyRepo)
	if err != nil {
		return err
	}
	if len(rep.Added)+len(rep.Reactivated)+len(rep.Missing) > 0 {
		printSyncReport(cmd.ErrOrStderr(), rep)
	}
	return nil
}

// newUnlockCmd is the operator escape hatch. Drops the bookkeeping row
// and terminates the holder's Postgres backend so the advisory lock
// auto-releases.
func newUnlockCmd() *cobra.Command {
	var force bool
	cmd := &cobra.Command{
		Use:   "unlock",
		Short: "Release the indexer write lock (use --force to override)",
		Long: `Releases the writer lock and deletes its bookkeeping row.

Auto-recovery handles crashed processes; use --force only when
auto-recovery has failed (e.g. a recycled client PID makes the row
look live).`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if !force {
				return fmt.Errorf("refusing to unlock without --force")
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			cs, err := openMember(ctx, cmd)
			if err != nil {
				return err
			}
			defer cs.Close()
			return writelock.ForceUnlock(ctx, cs.DB(), cs.StorageSchema())
		},
	}
	cmd.Flags().BoolVar(&force, "force", false, "required acknowledgement")
	return cmd
}

// validateDataDeclaration checks the workspace config's datastore.data once,
// before any member or stage runs (spec 003 FR-019). The workspace owns the
// declaration, so a malformed one fails the whole command (exit 1) instead of
// failing every member alike. config.Load never validates it, so status and
// lens-mcp still start.
func validateDataDeclaration(sc *scope) error {
	cfg, err := sc.Workspace.LoadConfig()
	if err != nil {
		return err
	}
	if cfg.Datastore.Data == nil {
		return nil
	}
	if err := cfg.Datastore.Data.Validate(); err != nil {
		return fmt.Errorf("workspace %s: %w", sc.Workspace.Slug, err)
	}
	return nil
}
