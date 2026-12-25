package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/hman-pro/projectlens/internal/census"
	"github.com/hman-pro/projectlens/internal/classifier"
	"github.com/hman-pro/projectlens/internal/config"
	"github.com/hman-pro/projectlens/internal/dataaccess"
	"github.com/hman-pro/projectlens/internal/datastore"
	"github.com/hman-pro/projectlens/internal/embed"
	"github.com/hman-pro/projectlens/internal/embeddings"
	"github.com/hman-pro/projectlens/internal/gitenv"
	"github.com/hman-pro/projectlens/internal/history"
	"github.com/hman-pro/projectlens/internal/indexer"
	"github.com/hman-pro/projectlens/internal/logger"
	"github.com/hman-pro/projectlens/internal/providers/ollama"
	"github.com/hman-pro/projectlens/internal/retrieval"
	"github.com/hman-pro/projectlens/internal/storage"
	"github.com/hman-pro/projectlens/internal/summaries"
	"github.com/hman-pro/projectlens/internal/summarize"
	"github.com/hman-pro/projectlens/internal/workspace"
	_ "github.com/joho/godotenv/autoload"
	"github.com/spf13/cobra"
)

func main() {
	ctx, stop := interruptContext(context.Background())
	err := newRootCmd().ExecuteContext(ctx)
	stop()
	if err != nil {
		if msg := err.Error(); msg != "" {
			fmt.Fprintln(os.Stderr, msg)
		}
		code := 1
		var ee *exitError
		if errors.As(err, &ee) {
			code = ee.code
		}
		os.Exit(code)
	}
}

// interruptContext returns a context cancelled by the first SIGINT or
// SIGTERM, so a run stops and records itself (an interrupted workspace run
// ends failed, its remaining members skipped). Once the context is done the
// default signal handling is restored, so a second Ctrl+C kills the process
// even if cleanup hangs. Call stop when the command returns.
func interruptContext(parent context.Context) (context.Context, context.CancelFunc) {
	ctx, stop := signal.NotifyContext(parent, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-ctx.Done()
		stop()
	}()
	return ctx, stop
}

// cmdContext is the command's context (cancelled on Ctrl+C under main), or
// Background when the command runs outside Execute.
func cmdContext(cmd *cobra.Command) context.Context {
	if ctx := cmd.Context(); ctx != nil {
		return ctx
	}
	return context.Background()
}

// newRootCmd builds the lens command tree. The root persistent flags are
// exactly --registry, --workspace, --repo and --db (contracts/cli.md).
func newRootCmd() *cobra.Command {
	rootCmd := &cobra.Command{
		Use:   "lens",
		Short: "Codebase intelligence for a workspace of repositories",
		// main prints the error once; usage is for flag and argument errors
		// only, not for a failed run.
		SilenceErrors: true,
		PersistentPreRun: func(cmd *cobra.Command, _ []string) {
			cmd.SilenceUsage = true
		},
	}

	rootCmd.PersistentFlags().String("registry", "", "workspace registry file (default: $PROJECTLENS_REGISTRY, ./configs/workspaces.yaml, then the build checkout's)")
	rootCmd.PersistentFlags().String("workspace", "", "workspace slug (default: default_workspace, or the only workspace)")
	rootCmd.PersistentFlags().String("repo", "", "member repository slug (default depends on the command)")
	rootCmd.PersistentFlags().String("db", "", "database URL override (else $PROJECTLENS_DATABASE_URL, else the registry's database_url)")

	rootCmd.AddCommand(
		newCensusCmd(),
		newBootstrapCmd(),
		newReindexCmd(),
		newStatusCmd(),
		newInspectSymbolCmd(),
		newInspectPackageCmd(),
		newReportCmd(),
		newExportCmd(),
		newKnowledgeCmd(),
		newIndexDatastoreCmd(),
		newIndexHistoryCmd(),
		newIndexEmbedCmd(),
		newIndexSummarizeCmd(),
		newIndexAllCmd(),
		newIndexBackfillProvenanceCmd(),
		newUnlockCmd(),
		newMigrateCmd(),
		newWorkspaceCmd(),
		newAgentCmd(),
		newEvalHTTPCmd(),
		newIndexLinksCmd(),
	)

	if os.Getenv("PROJECTLENS_DEBUG_HOLD_LOCK") == "1" {
		rootCmd.AddCommand(newDebugHoldLockCmd())
	}
	return rootCmd
}

func newCensusCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "census",
		Short: "Run a census of every member repository (or --repo)",
		RunE: func(cmd *cobra.Command, args []string) error {
			sc, err := loadScope(cmd)
			if err != nil {
				return err
			}
			members, err := sc.Workspace.Members()
			if err != nil {
				return err
			}
			if sc.Repo != "" {
				slug, err := pickMember(members, sc.Repo, "")
				if err != nil {
					return fmt.Errorf("workspace %s: %w", sc.Workspace.Slug, err)
				}
				for _, m := range members {
					if m.Slug == slug {
						members = []workspace.Member{m}
						break
					}
				}
			}
			out, warn := cmd.OutOrStdout(), cmd.ErrOrStderr()
			if sc.Repo == "" {
				// Declared members whose directory is gone (FR-006).
				for _, slug := range sc.Workspace.AbsentDeclared() {
					fmt.Fprintf(warn, "%s: skipped (directory does not exist)\n", slug)
				}
			}
			printed := 0
			for _, m := range members {
				cfg, err := workspace.LoadMemberConfig(sc.Workspace, m, sc.Registry.DatabaseURL)
				if err != nil {
					return err
				}
				if _, err := os.Stat(m.Path); errors.Is(err, fs.ErrNotExist) && sc.Repo == "" {
					fmt.Fprintf(warn, "%s: skipped (directory does not exist)\n", m.Slug)
					continue
				}
				result, err := census.WalkProjects(m.Path, classifier.FromIndexConfig(cfg.Index), cfg.Python.Projects)
				if err != nil {
					return fmt.Errorf("census of %s: %w", m.Slug, err)
				}
				if printed > 0 {
					fmt.Fprintln(out)
				}
				printed++
				for _, s := range result.Skipped {
					logger.Warn("skipping source file", "repo", m.Slug, "path", s.RelPath, "reason", s.Reason)
				}
				for _, w := range result.Warnings {
					logger.Warn(w, "repo", m.Slug)
				}

				fmt.Fprintf(out, "repo: %s\n", m.Slug)
				fmt.Fprintf(out, "Repository Census: %s\n", m.Path)
				fmt.Fprintln(out, "─────────────────────────────────")
				fmt.Fprintf(out, "Total source files: %4d\n", result.Total)
				fmt.Fprintf(out, "Handwritten:      %6d\n", result.Handwritten)
				fmt.Fprintf(out, "Test:             %6d\n", result.Test)
				fmt.Fprintf(out, "Generated:        %6d\n", result.Generated)
				fmt.Fprintf(out, "Excluded:         %6d\n", result.Excluded)
			}
			return nil
		},
	}
}

func newBootstrapCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "bootstrap",
		Short: "Bootstrap the database schema and run a full index",
	}
	cmd.RunE = withWriteLockAfterMigrate("bootstrap",
		func(ctx context.Context, _ *cobra.Command, db *storage.DB, cfg *config.Config, repoPath string) error {
			logger.Info("migrations applied successfully")

			embedder, summarizer, err := buildProviders(cfg)
			if err != nil {
				return fmt.Errorf("initializing providers: %w", err)
			}

			opts, err := indexerOptions(cfg)
			if err != nil {
				return err
			}
			idx := indexer.New(db, embedder, summarizer, repoPath, classifier.FromIndexConfig(cfg.Index), opts)
			stats, err := idx.Run(ctx, true)
			if err != nil {
				return fmt.Errorf("bootstrap indexing: %w", err)
			}

			printStats(stats)
			return nil
		})
	addLinkStep(cmd, "bootstrap")
	return cmd
}

func newReindexCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "reindex",
		Short: "Reindex the repository",
	}
	cmd.Flags().Bool("full", false, "perform a full reindex")
	cmd.Flags().Bool("dry-run", false, "show what would be reindexed without making changes")
	cmd.RunE = withWriteLock("reindex",
		func(ctx context.Context, c *cobra.Command, db *storage.DB, cfg *config.Config, repoPath string) error {
			embedder, summarizer, err := buildProviders(cfg)
			if err != nil {
				return fmt.Errorf("initializing providers: %w", err)
			}

			opts, err := indexerOptions(cfg)
			if err != nil {
				return err
			}
			idx := indexer.New(db, embedder, summarizer, repoPath, classifier.FromIndexConfig(cfg.Index), opts)

			dryRun, _ := c.Flags().GetBool("dry-run")
			if dryRun {
				return idx.DryRun(ctx)
			}

			full, _ := c.Flags().GetBool("full")
			stats, err := idx.Run(ctx, full)
			if err != nil {
				return fmt.Errorf("reindex: %w", err)
			}

			printStats(stats)
			return nil
		})
	addLinkStep(cmd, "reindex")
	return cmd
}

// newMigrateCmd runs the workspace sync and applies pending migrations to
// the catalog and every active member schema (only --repo's when set).
// Bootstrap and the other index commands migrate implicitly; this catches
// up a database without indexing.
func newMigrateCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "migrate",
		Short: "Sync the workspace and apply pending SQL migrations (catalog and member schemas)",
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			sc, err := loadScope(cmd)
			if err != nil {
				return err
			}
			rep, err := migrateWorkspace(ctx, sc, sc.Repo)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			printSyncReport(out, rep)
			fmt.Fprintf(out, "migrations up to date (workspace %s)\n", sc.Workspace.Slug)
			return nil
		},
	}
}

func newInspectSymbolCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "inspect-symbol [symbol]",
		Short: "Inspect a symbol in the index",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmdContext(cmd)
			symbolName := args[0]

			cs, err := openMember(ctx, cmd)
			if err != nil {
				return err
			}
			defer cs.Close()
			db := cs.DB()

			results, err := retrieval.LexicalSearch(ctx, db, symbolName, "", 10)
			if err != nil {
				return fmt.Errorf("searching for symbol: %w", err)
			}

			if len(results) == 0 {
				fmt.Printf("No symbol found matching %q.\n", symbolName)
				return nil
			}

			top := results[0]

			fmt.Printf("Symbol: %s\n", top.SymbolName)
			fmt.Printf("Kind:   %s\n", top.Kind)
			fmt.Printf("File:   %s:%d-%d\n", top.FilePath, top.LineStart, top.LineEnd)
			fmt.Printf("Package: %s\n", top.PackageName)
			fmt.Printf("Signature: %s\n", top.Signature)
			if top.DocComment != "" {
				fmt.Printf("Doc: %s\n", top.DocComment)
			}

			// Look up SCIP symbol.
			symRecords, _ := db.GetSymbolByName(ctx, top.Language, top.SymbolName)
			for _, sr := range symRecords {
				if sr.ID == top.SymbolID {
					if sr.ScipSymbol != nil {
						fmt.Printf("SCIP:     %s\n", *sr.ScipSymbol)
					}
					break
				}
			}

			// Get callers.
			callers, err := retrieval.GetCallers(ctx, db, top.SymbolID, 2)
			if err != nil {
				return fmt.Errorf("getting callers: %w", err)
			}
			fmt.Printf("\nCallers (%d):\n", len(callers))
			if len(callers) == 0 {
				fmt.Println("  (none)")
			} else {
				for _, c := range callers {
					fmt.Printf("  - %s (%s:%d)\n", c.SymbolName, c.FilePath, c.LineStart)
				}
			}

			// Get callees.
			callees, err := retrieval.GetCallees(ctx, db, top.SymbolID, 2)
			if err != nil {
				return fmt.Errorf("getting callees: %w", err)
			}
			fmt.Printf("\nCallees (%d):\n", len(callees))
			if len(callees) == 0 {
				fmt.Println("  (none)")
			} else {
				for _, c := range callees {
					fmt.Printf("  - %s (%s:%d)\n", c.SymbolName, c.FilePath, c.LineStart)
				}
			}

			// Get implementors.
			implementors, err := retrieval.GetImplementors(ctx, db, top.SymbolID)
			if err != nil {
				return fmt.Errorf("getting implementors: %w", err)
			}
			fmt.Printf("\nImplements: ")
			if len(implementors) == 0 {
				fmt.Println("(none)")
			} else {
				fmt.Println()
				for _, impl := range implementors {
					fmt.Printf("  - %s (%s:%d)\n", impl.SymbolName, impl.FilePath, impl.LineStart)
				}
			}

			return nil
		},
	}
}

// exportedSymbolRecords keeps the symbols stored as exported.
func exportedSymbolRecords(symbols []storage.SymbolRecord) []storage.SymbolRecord {
	var exported []storage.SymbolRecord
	for _, s := range symbols {
		if s.Exported {
			exported = append(exported, s)
		}
	}
	return exported
}

func newInspectPackageCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "inspect-package [package]",
		Short: "Inspect a package in the index",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmdContext(cmd)
			packageName := args[0]

			cs, err := openMember(ctx, cmd)
			if err != nil {
				return err
			}
			defer cs.Close()
			db := cs.DB()

			summary, err := db.GetSummaryByPackage(ctx, "", packageName)
			if err != nil {
				return fmt.Errorf("getting package summary: %w", err)
			}

			symbols, err := db.GetSymbolsByPackage(ctx, "", packageName)
			if err != nil {
				return fmt.Errorf("getting package symbols: %w", err)
			}

			fmt.Printf("Package: %s\n", packageName)
			if summary != nil {
				fmt.Printf("Summary: %s\n", summary.SummaryText)
			} else {
				fmt.Println("Summary: (no summary available)")
			}

			exported := exportedSymbolRecords(symbols)

			fmt.Printf("\nExported Symbols (%d):\n", len(exported))
			if len(exported) == 0 {
				fmt.Println("  (none)")
			} else {
				for _, s := range exported {
					fmt.Printf("  %s %s\n", s.Kind, s.Signature)
				}
			}

			return nil
		},
	}
}

// repoCommitSHA returns the HEAD commit of repoPath, or "" if it can't
// be resolved (no git repo, etc.). Used to stamp index_runs rows for
// stages run by standalone CLI commands.
func repoCommitSHA(repoPath string) string {
	if repoPath == "" {
		return ""
	}
	out, err := gitenv.Command(context.Background(), repoPath, "rev-parse", "HEAD").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// stageOutcome is what each stage callback returns to recordStageRun: the
// stage's metrics, with its primary count under storage.StageItemsKey.
type stageOutcome struct {
	Metrics map[string]any
}

// recordStageRun runs fn and writes an index_runs row for the given
// stage capturing start/end, completed/failed status, provider identity,
// metrics, and (on failure) the error message. The fn's error is
// propagated unchanged; recording failures are logged only.
func recordStageRun(_ context.Context, db *storage.DB, repoPath, stage string,
	providers storage.RunProviders,
	fn func() (stageOutcome, error)) error {
	start := time.Now()
	commit := repoCommitSHA(repoPath)
	out, runErr := fn()
	status := "completed"
	errText := ""
	if runErr != nil {
		status = "failed"
		errText = runErr.Error()
	}
	// Use a background context for the bookkeeping write: if fn was
	// cancelled by Ctrl+C or a parent timeout, ctx is already done
	// and a "failed" row would never reach the database.
	bg, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := db.RecordStageRun(bg, commit, stage, status, start, time.Now(),
		providers, out.Metrics, errText); err != nil {
		logger.Warn("record stage run failed", "stage", stage, "err", err)
	}
	return runErr
}

func newIndexDatastoreCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "index-datastore",
		Short: "Index database schemas and SQL queries",
	}
	cmd.RunE = withWriteLock("index-datastore",
		func(ctx context.Context, _ *cobra.Command, db *storage.DB, cfg *config.Config, repoPath string) error {
			dsCfg := datastore.Config{
				SQLScanPaths: cfg.Datastore.SQLScanPaths,
			}
			for _, e := range cfg.Datastore.Engines {
				dsCfg.Engines = append(dsCfg.Engines, datastore.EngineConfig{
					Name:           e.Name,
					MigrationPaths: e.MigrationPaths,
				})
			}

			return recordStageRun(ctx, db, repoPath, "datastore", storage.RunProviders{},
				func() (stageOutcome, error) {
					s, err := datastore.IndexDatastore(ctx, db, repoPath, dsCfg)
					return stageOutcome{
						Metrics: map[string]any{
							"migrations": s.Migrations,
							"tables":     s.Tables,
							"sql_files":  s.SQLFiles,
							"table_refs": s.TableRefs,
						},
					}, err
				})
		})
	return cmd
}

func newIndexHistoryCmd() *cobra.Command {
	var full bool
	cmd := &cobra.Command{
		Use:   "index-history",
		Short: "Index git change history and compute co-change coupling (incremental by default)",
	}
	cmd.Flags().BoolVar(&full, "full", false, "Reparse the entire history window instead of incremental since last run")
	cmd.RunE = withWriteLock("index-history",
		func(ctx context.Context, _ *cobra.Command, db *storage.DB, cfg *config.Config, repoPath string) error {
			return recordStageRun(ctx, db, repoPath, "history", storage.RunProviders{},
				func() (stageOutcome, error) {
					s, err := history.IndexHistory(ctx, db, repoPath, history.Config{
						WindowMonths:         cfg.History.WindowMonths,
						MinCommitsPerFile:    cfg.History.MinCommitsPerFile,
						CouplingMinCoChanges: cfg.History.CouplingMinCoChanges,
						CouplingMaxFiles:     cfg.History.CouplingMaxFiles,
						FullReindex:          full,
					})
					return stageOutcome{
						Metrics: map[string]any{
							"commits":           s.Commits,
							"file_history_rows": s.FileHistoryRows,
							"coupling_pairs":    s.CouplingPairs,
						},
					}, err
				})
		})
	return cmd
}

func newIndexEmbedCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "index-embed",
		Short: "Embed all chunks that are missing embeddings",
	}
	cmd.RunE = withWriteLock("index-embed",
		func(ctx context.Context, _ *cobra.Command, db *storage.DB, cfg *config.Config, repoPath string) error {
			embedder, _, err := buildProviders(cfg)
			if err != nil {
				return fmt.Errorf("initializing providers: %w", err)
			}
			providers := storage.RunProviders{Embed: embedder.EmbedIdentity().String()}
			return recordStageRun(ctx, db, repoPath, "embed", providers,
				func() (stageOutcome, error) {
					s, err := embed.EmbedMissing(ctx, db, embedder)
					m := map[string]any{"chunks": s.Chunks}
					// Omit tokens/batches until the embed pipeline measures
					// them — recording zero would imply a measured 0 rather
					// than "not measured".
					if s.Tokens > 0 {
						m["tokens"] = s.Tokens
					}
					if s.Batches > 0 {
						m["batches"] = s.Batches
					}
					return stageOutcome{Metrics: m}, err
				})
		})
	return cmd
}

// indexSummarizeStage runs the summarize stage for one project. Exported
// only for testing within the package — production callers go through
// the cobra command, which wraps this with withWriteLock. When
// cfg.Summarization.Enabled is false the function returns nil without
// touching db, so a nil db is safe in that branch.
func indexSummarizeStage(ctx context.Context, db *storage.DB, cfg *config.Config, repoPath string) error {
	if !cfg.Summarization.Enabled {
		logger.Info("summarization disabled in config; skipping package summaries")
		return nil
	}
	_, summarizer, err := buildProviders(cfg)
	if err != nil {
		return fmt.Errorf("initializing providers: %w", err)
	}
	providers := storage.RunProviders{Summarize: summarizer.SummaryIdentity().String()}
	return recordStageRun(ctx, db, repoPath, "summarize", providers,
		func() (stageOutcome, error) {
			s, err := summarize.SummarizeMissing(ctx, db, summarizer)
			m := map[string]any{
				"packages":  s.Packages,
				"summaries": s.Summaries,
			}
			if s.Tokens > 0 {
				m["tokens"] = s.Tokens
			}
			return stageOutcome{Metrics: m}, err
		})
}

func newIndexSummarizeCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "index-summarize",
		Short: "Generate summaries for packages that don't have one (no-op when summarization is disabled)",
	}
	cmd.RunE = withWriteLock("index-summarize",
		func(ctx context.Context, _ *cobra.Command, db *storage.DB, cfg *config.Config, repoPath string) error {
			return indexSummarizeStage(ctx, db, cfg, repoPath)
		})
	return cmd
}

// edgeProvenanceDefaults defines the per-edge_type defaults applied by
// `lens index backfill-provenance`. Mirrors the table in
// docs/2026-05-22-confidence-and-provenance-design.md.
var edgeProvenanceDefaults = []struct {
	EdgeType   string
	Provenance string
	Class      string
}{
	{"calls", "callgraph", "inferred"},
	{"implements", "parser", "extracted"},
	{"imports", "parser", "extracted"},
	{"co_changes", "history", "inferred"},
	{"knowledge_about", "knowledge", "extracted"},
	{"reads_table", "sql_scanner", "extracted"},
	{"writes_table", "sql_scanner", "extracted"},
	// Spec 003 data-access edges are always written with their provenance
	// and a per-edge class (extracted, inferred or ambiguous), so backfill
	// never meets them; reads/writes NULL rows predate them and stay
	// sql_scanner (the rows above run first).
	{"reads_table", "data_access", "extracted"},
	{"writes_table", "data_access", "extracted"},
	{"references_table", "data_access", "extracted"},
	// Spec 013 model-table edges: likewise always written in full.
	{"reads_table", "orm", "extracted"},
	{"writes_table", "orm", "extracted"},
	{"references_table", "orm", "extracted"},
}

func newIndexBackfillProvenanceCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "index-backfill-provenance",
		Short: "Backfill provenance + confidence_class on existing edge rows",
		Long: `Backfill the provenance and confidence_class columns on rows that
were inserted before migration 006. Idempotent: only rows with NULL provenance
are touched. Each edge_type has fixed defaults defined in the design doc.`,
	}
	cmd.RunE = withWriteLock("index-backfill-provenance",
		func(ctx context.Context, _ *cobra.Command, db *storage.DB, _ *config.Config, _ string) error {
			var total int64
			for _, d := range edgeProvenanceDefaults {
				n, err := db.BackfillProvenance(ctx, d.EdgeType, d.Provenance, d.Class)
				if err != nil {
					return err
				}
				logger.Info("backfilled",
					"edge_type", d.EdgeType,
					"provenance", d.Provenance,
					"class", d.Class,
					"rows", n,
				)
				total += n
			}
			logger.Info("backfill complete", "total_rows", total)
			return nil
		})
	return cmd
}

func newIndexAllCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "index-all",
		Short: "Run all indexing stages: code, datastore, history, summarize, embed",
	}
	cmd.Flags().Bool("full", false, "perform a full code reindex (other stages are always full)")
	cmd.RunE = withWriteLock("index-all",
		func(ctx context.Context, c *cobra.Command, db *storage.DB, cfg *config.Config, repoPath string) error {
			startTime := time.Now()

			embedder, _, err := buildProviders(cfg)
			if err != nil {
				return fmt.Errorf("initializing providers: %w", err)
			}

			logger.Stage("Running all indexing stages")

			// Stage 1: Code
			logger.Stage("Stage 1: Code")
			full, _ := c.Flags().GetBool("full")
			opts, err := indexerOptions(cfg)
			if err != nil {
				return err
			}
			idx := indexer.New(db, nil, nil, repoPath, classifier.FromIndexConfig(cfg.Index), opts)
			if _, err := idx.Run(ctx, full); err != nil {
				return fmt.Errorf("code indexing: %w", err)
			}

			// Stage 2: Datastore
			logger.Stage("Stage 2: Datastore")
			dsCfg := datastore.Config{}
			for _, e := range cfg.Datastore.Engines {
				dsCfg.Engines = append(dsCfg.Engines, datastore.EngineConfig{
					Name:           e.Name,
					MigrationPaths: e.MigrationPaths,
				})
			}
			dsCfg.SQLScanPaths = cfg.Datastore.SQLScanPaths
			if err := recordStageRun(ctx, db, repoPath, "datastore", storage.RunProviders{},
				func() (stageOutcome, error) {
					s, err := datastore.IndexDatastore(ctx, db, repoPath, dsCfg)
					return stageOutcome{
						Metrics: map[string]any{
							"migrations": s.Migrations,
							"tables":     s.Tables,
							"sql_files":  s.SQLFiles,
							"table_refs": s.TableRefs,
						},
					}, err
				}); err != nil {
				logger.Warn("datastore indexing failed", "err", err)
			}

			// Stage 3: History
			logger.Stage("Stage 3: History")
			hCfg := history.Config{
				WindowMonths:         cfg.History.WindowMonths,
				MinCommitsPerFile:    cfg.History.MinCommitsPerFile,
				CouplingMinCoChanges: cfg.History.CouplingMinCoChanges,
				CouplingMaxFiles:     cfg.History.CouplingMaxFiles,
			}
			if err := recordStageRun(ctx, db, repoPath, "history", storage.RunProviders{},
				func() (stageOutcome, error) {
					s, err := history.IndexHistory(ctx, db, repoPath, hCfg)
					return stageOutcome{
						Metrics: map[string]any{
							"commits":           s.Commits,
							"file_history_rows": s.FileHistoryRows,
							"coupling_pairs":    s.CouplingPairs,
						},
					}, err
				}); err != nil {
				logger.Warn("history indexing failed", "err", err)
			}

			// Stage 4: Summarize (only missing)
			logger.Stage("Stage 4: Summarize")
			if cfg.Summarization.Enabled {
				if err := indexSummarizeStage(ctx, db, cfg, repoPath); err != nil {
					logger.Warn("summarization failed", "err", err)
				}
			} else {
				logger.Info("summarization disabled; skipping summarize stage")
			}

			// Stage 5: Embed (only missing)
			logger.Stage("Stage 5: Embed")
			embedProviders := storage.RunProviders{Embed: embedder.EmbedIdentity().String()}
			if err := recordStageRun(ctx, db, repoPath, "embed", embedProviders,
				func() (stageOutcome, error) {
					s, err := embed.EmbedMissing(ctx, db, embedder)
					m := map[string]any{"chunks": s.Chunks}
					// Omit tokens/batches until the embed pipeline measures
					// them — recording zero would imply a measured 0 rather
					// than "not measured".
					if s.Tokens > 0 {
						m["tokens"] = s.Tokens
					}
					if s.Batches > 0 {
						m["batches"] = s.Batches
					}
					return stageOutcome{Metrics: m}, err
				}); err != nil {
				logger.Warn("embedding failed", "err", err)
			}

			logger.Info("all stages complete", "total_time", time.Since(startTime).Round(time.Millisecond))
			return nil
		})
	addLinkStep(cmd, "index-all")
	return cmd
}

// buildProviders constructs the Embedder and PackageSummarizer based on
// config. Public ProjectLens only supports Ollama; summarization can be
// disabled entirely, in which case the returned summarizer is nil and
// callers must short-circuit before dereferencing it.
func buildProviders(cfg *config.Config) (embeddings.Embedder, summaries.PackageSummarizer, error) {
	embedder := ollama.NewClient(cfg.Embeddings.Endpoint, cfg.Embeddings.Model, cfg.Embeddings.Dimensions)

	if !cfg.Summarization.Enabled {
		return embedder, nil, nil
	}
	if cfg.Summarization.Provider != "ollama" {
		return nil, nil, fmt.Errorf("only ollama summarization is supported; got %q", cfg.Summarization.Provider)
	}
	return embedder, ollama.NewSummarizer(cfg.Summarization.Endpoint, cfg.Summarization.Model), nil
}

// indexerOptions maps config settings the indexer consumes. The workspace's
// data declaration (datastore.data), when present, is compiled here; a
// declaration that does not compile stops the command.
func indexerOptions(cfg *config.Config) (indexer.Options, error) {
	opts := indexer.Options{AmbiguityCap: cfg.Resolution.AmbiguityCap, Python: cfg.Python.Projects}
	if cfg.Datastore.Data != nil {
		data, err := dataaccess.Compile(cfg.Datastore.Data, cfg.Resolution.AmbiguityCap)
		if err != nil {
			return indexer.Options{}, fmt.Errorf("datastore.data: %w", err)
		}
		opts.Data = data
	}
	return opts, nil
}

// printStats formats and prints indexing statistics.
func printStats(s *indexer.Stats) {
	fmt.Println("\nIndexing Statistics")
	fmt.Println("───────────────────")
	fmt.Printf("Files processed:      %d\n", s.FilesProcessed)
	fmt.Printf("Symbols extracted:    %d\n", s.SymbolsExtracted)
	fmt.Printf("Chunks created:       %d\n", s.ChunksCreated)
	fmt.Printf("Edges created:        %d\n", s.EdgesCreated)
	fmt.Printf("Packages summarized:  %d\n", s.PackagesSummarized)
	fmt.Printf("Chunks embedded:      %d\n", s.ChunksEmbedded)
	if s.Outcome != "" {
		fmt.Printf("Outcome:              %s\n", s.Outcome)
	}
}
