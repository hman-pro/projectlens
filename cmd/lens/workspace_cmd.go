package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"github.com/hman-pro/projectlens/internal/storage"
	"github.com/hman-pro/projectlens/internal/workspace"
	"github.com/hman-pro/projectlens/migrations"
)

// composeDatabaseURL is the database docker/docker-compose.yml starts; a new
// registry falls back to it when neither --db nor the env names one. Its
// password is the shipped local dev credential, so it may be written.
const composeDatabaseURL = "postgres://projectlens:projectlens@localhost:5433/projectlens?sslmode=disable"

func newWorkspaceCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "workspace",
		Short: "Declare, sync and list workspaces",
	}
	cmd.AddCommand(newWorkspaceInitCmd(), newWorkspaceSyncCmd(), newWorkspaceListCmd(), newWorkspacePruneCmd())
	return cmd
}

func newWorkspaceInitCmd() *cobra.Command {
	var root string
	var paths []string
	cmd := &cobra.Command{
		Use:   "init <slug>",
		Short: "Add a workspace to the registry (creating it if absent), then migrate and sync it",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			slug := args[0]
			if root == "" && len(paths) == 0 {
				return fmt.Errorf("workspace init needs --root DIR or at least one --path DIR")
			}
			if err := workspace.CheckWorkspaceSlug(slug); err != nil {
				return err
			}
			entry := workspace.Workspace{Slug: slug}
			if root != "" {
				abs, err := filepath.Abs(root)
				if err != nil {
					return fmt.Errorf("--root %s: %w", root, err)
				}
				entry.Root = abs
			}
			for _, p := range paths {
				abs, err := filepath.Abs(p)
				if err != nil {
					return fmt.Errorf("--path %s: %w", p, err)
				}
				entry.Repos = append(entry.Repos, workspace.RepoDecl{Path: abs})
			}

			regPath := initRegistryPath(cmd)
			dbURL, err := workspace.ResolveDatabaseURL(flagString(cmd, "db"), os.Getenv, composeDatabaseURL)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			fileURL := dbURL
			if !registryURLWritable(dbURL) {
				fileURL = ""
			}
			if err := addWorkspaceEntry(regPath, entry, fileURL); err != nil {
				return err
			}
			fmt.Fprintf(out, "added workspace %s to %s\n", slug, regPath)
			if fileURL == "" {
				if data, err := os.ReadFile(regPath); err == nil && !strings.Contains(string(data), "database_url") {
					fmt.Fprintln(cmd.ErrOrStderr(), "database_url not written (it contains a password); set PROJECTLENS_DATABASE_URL, e.g. from your OS keyring")
				}
			}

			reg, err := workspace.LoadRegistry(regPath)
			if err != nil {
				return err
			}
			reg.ApplyDatabaseURL(flagString(cmd, "db"), os.Getenv)
			ws, err := reg.Workspace(slug)
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			rep, err := migrateWorkspace(ctx, &scope{Registry: reg, Workspace: ws}, "")
			if err != nil {
				return fmt.Errorf("%w (the registry entry was written; rerun `lens migrate --workspace %s`)", err, slug)
			}
			printSyncReport(out, rep)
			fmt.Fprintf(out, "migrations up to date (workspace %s)\n", slug)
			return nil
		},
	}
	cmd.Flags().StringVar(&root, "root", "", "directory whose git repositories are the members")
	cmd.Flags().StringArrayVar(&paths, "path", nil, "an explicit member repository (repeatable)")
	return cmd
}

// registryURLWritable says whether a database URL may be stored in the
// registry file: only when it carries no password, or is the compose
// default's local dev credential (constitution II: no plaintext secrets).
func registryURLWritable(u string) bool {
	if u == composeDatabaseURL {
		return true
	}
	parsed, err := url.Parse(u)
	if err != nil || parsed.Scheme == "" {
		// A key=value DSN: writable only without a password field.
		return !strings.Contains(strings.ToLower(u), "password=")
	}
	if parsed.Query().Get("password") != "" {
		return false
	}
	pw, set := parsed.User.Password()
	return !set || pw == ""
}

// initRegistryPath is the file `workspace init` writes: --registry, else
// $PROJECTLENS_REGISTRY, else ./configs/workspaces.yaml.
func initRegistryPath(cmd *cobra.Command) string {
	if p := flagString(cmd, "registry"); p != "" {
		return p
	}
	if p := os.Getenv("PROJECTLENS_REGISTRY"); p != "" {
		return p
	}
	return filepath.Join("configs", workspace.RegistryFileName)
}

// addWorkspaceEntry appends ws to the registry at path, creating the file
// with database_url dbURL when it is absent (no key when dbURL is empty). It edits the YAML node tree so
// the other entries and comments survive, rejects a duplicate slug, and
// validates the result as a registry before replacing the file atomically.
func addWorkspaceEntry(path string, ws workspace.Workspace, dbURL string) error {
	var doc yaml.Node
	data, err := os.ReadFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return fmt.Errorf("read registry %s: %w", path, err)
	default:
		if err := yaml.Unmarshal(data, &doc); err != nil {
			return fmt.Errorf("parse registry %s: %w", path, err)
		}
	}
	if len(doc.Content) == 0 {
		doc = yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode, Tag: "!!map"}}}
		if dbURL != "" {
			top := doc.Content[0]
			top.Content = append(top.Content, scalar("database_url"), scalar(dbURL))
		}
	}
	top := doc.Content[0]
	if top.Kind != yaml.MappingNode {
		return fmt.Errorf("registry %s: the top level is not a mapping", path)
	}
	seq := mappingValue(top, "workspaces")
	if seq == nil {
		seq = &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
		top.Content = append(top.Content, scalar("workspaces"), seq)
	}
	if seq.Kind != yaml.SequenceNode {
		return fmt.Errorf("registry %s: workspaces is not a list", path)
	}
	for _, item := range seq.Content {
		if s := mappingValue(item, "slug"); s != nil && s.Value == ws.Slug {
			return fmt.Errorf("workspace %q already exists in %s", ws.Slug, path)
		}
	}
	var entry yaml.Node
	if err := entry.Encode(ws); err != nil {
		return fmt.Errorf("encode workspace %s: %w", ws.Slug, err)
	}
	seq.Content = append(seq.Content, &entry)
	seq.Style = 0 // block style, even if the list was written as []

	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return fmt.Errorf("encode registry: %w", err)
	}
	if err := enc.Close(); err != nil {
		return fmt.Errorf("encode registry: %w", err)
	}

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create %s: %w", dir, err)
	}
	// Same directory, so relative paths in the file resolve identically
	// while the candidate is validated.
	tmp, err := os.CreateTemp(dir, ".workspaces-*.yaml")
	if err != nil {
		return fmt.Errorf("write registry: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) // no-op after the rename
	if _, err := tmp.Write(buf.Bytes()); err != nil {
		tmp.Close()
		return fmt.Errorf("write registry: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("write registry: %w", err)
	}
	if _, err := workspace.LoadRegistry(tmpName); err != nil {
		return fmt.Errorf("workspace %s not added: %w", ws.Slug, err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("write registry %s: %w", path, err)
	}
	return nil
}

func scalar(v string) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: v}
}

// mappingValue returns the value node for key in a mapping node, or nil.
func mappingValue(m *yaml.Node, key string) *yaml.Node {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

func newWorkspaceSyncCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "sync",
		Short: "Discover members and update the catalog; migrate new members",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			sc, err := loadScope(cmd)
			if err != nil {
				return err
			}
			root, err := connectRoot(ctx, sc.Registry)
			if err != nil {
				return err
			}
			defer root.Close()
			if err := root.MigrateCatalog(ctx, migrations.FS, sc.Workspace.CatalogSchema()); err != nil {
				return fmt.Errorf("sync workspace %s: %w", sc.Workspace.Slug, err)
			}
			rep, err := workspace.Sync(ctx, root, sc.Registry, sc.Workspace, migrations.FS)
			if err != nil {
				return err
			}
			if asJSON {
				return writeSyncJSON(cmd.OutOrStdout(), rep)
			}
			printSyncReport(cmd.OutOrStdout(), rep)
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the report as JSON")
	return cmd
}

// syncJSON is the `workspace sync --json` contract (contracts/cli.md).
type syncJSON struct {
	Workspace   string   `json:"workspace"`
	Added       []string `json:"added"`
	Missing     []string `json:"missing"`
	Reactivated []string `json:"reactivated"`
	Unchanged   []string `json:"unchanged"`
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func writeSyncJSON(w io.Writer, rep *workspace.SyncReport) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(syncJSON{
		Workspace:   rep.Workspace,
		Added:       nonNil(rep.Added),
		Missing:     nonNil(rep.Missing),
		Reactivated: nonNil(rep.Reactivated),
		Unchanged:   nonNil(rep.Unchanged),
	})
}

// printSyncReport prints a sync report as one line per non-empty category.
func printSyncReport(w io.Writer, rep *workspace.SyncReport) {
	fmt.Fprintf(w, "workspace %s: %d added, %d reactivated, %d missing, %d unchanged\n",
		rep.Workspace, len(rep.Added), len(rep.Reactivated), len(rep.Missing), len(rep.Unchanged))
	for _, c := range []struct {
		name  string
		slugs []string
	}{{"added", rep.Added}, {"reactivated", rep.Reactivated}, {"missing", rep.Missing}} {
		if len(c.slugs) > 0 {
			fmt.Fprintf(w, "  %s: %s\n", c.name, strings.Join(c.slugs, ", "))
		}
	}
}

// Member statuses in `workspace list`.
const (
	listActive     = "active"
	listMissing    = "missing"
	listUndeclared = "undeclared" // a catalog row no longer declared or discovered
	listNotSynced  = "not_synced" // declared, but no catalog row yet
	listUnknown    = "unknown"    // the catalog could not be read
)

// errNoCatalog says a workspace's catalog schema does not exist yet.
var errNoCatalog = errors.New("catalog not migrated")

type workspaceListJSON struct {
	Workspaces []workspaceListEntry `json:"workspaces"`
}

type workspaceListEntry struct {
	Slug          string              `json:"slug"`
	CatalogSchema string              `json:"catalog_schema"`
	Members       []workspaceListItem `json:"members"`
	// Note is a human-only remark (for example why statuses are unknown).
	Note string `json:"-"`
}

type workspaceListItem struct {
	Repo          string `json:"repo"`
	Path          string `json:"path"`
	StorageSchema string `json:"storage_schema"`
	Status        string `json:"status"`
}

type catalogRowsFunc func(ctx context.Context, ws *workspace.Workspace) ([]storage.RepoRecord, error)

// buildWorkspaceList merges each workspace's declared members with its
// catalog rows. A declared member takes its catalog row's status, or
// not_synced without one; a row with no declaration is undeclared unless it
// is already missing; when the catalog cannot be read every declared member
// is unknown.
func buildWorkspaceList(ctx context.Context, reg *workspace.Registry, rows catalogRowsFunc) workspaceListJSON {
	out := workspaceListJSON{Workspaces: []workspaceListEntry{}}
	for i := range reg.Workspaces {
		ws := &reg.Workspaces[i]
		e := workspaceListEntry{Slug: ws.Slug, CatalogSchema: ws.CatalogSchema(), Members: []workspaceListItem{}}
		bySlug := map[string]*workspaceListItem{}
		declared, err := ws.Members()
		if err != nil {
			e.Note = err.Error()
		}
		catRows, catErr := rows(ctx, ws)
		declStatus := listNotSynced
		switch {
		case errors.Is(catErr, errNoCatalog):
			e.Note = "catalog not migrated: run `lens migrate --workspace " + ws.Slug + "`"
		case catErr != nil:
			declStatus = listUnknown
			e.Note = "catalog unreachable: " + catErr.Error()
		}
		for _, m := range declared {
			it := &workspaceListItem{Repo: m.Slug, Path: m.Path, StorageSchema: m.StorageSchema, Status: declStatus}
			bySlug[m.Slug] = it
		}
		// An explicit repo whose directory is gone is still declared: it
		// shows its catalog status, not undeclared.
		absent := map[string]bool{}
		for _, slug := range ws.AbsentDeclared() {
			absent[slug] = true
		}
		for _, r := range catRows {
			if it, ok := bySlug[r.Slug]; ok {
				it.Status = r.Status
				continue
			}
			st := listUndeclared
			if r.Status == listMissing || absent[r.Slug] {
				st = r.Status
			}
			bySlug[r.Slug] = &workspaceListItem{Repo: r.Slug, Path: r.Path, StorageSchema: r.StorageSchema, Status: st}
		}
		slugs := make([]string, 0, len(bySlug))
		for s := range bySlug {
			slugs = append(slugs, s)
		}
		sort.Strings(slugs)
		for _, s := range slugs {
			e.Members = append(e.Members, *bySlug[s])
		}
		out.Workspaces = append(out.Workspaces, e)
	}
	return out
}

// catalogRows reads a workspace's catalog rows from the database.
func catalogRows(reg *workspace.Registry) catalogRowsFunc {
	return func(ctx context.Context, ws *workspace.Workspace) ([]storage.RepoRecord, error) {
		dbURL, err := reg.ConnectionURL()
		if err != nil {
			return nil, err
		}
		cat, err := storage.ConnectScoped(ctx, dbURL, ws.CatalogSchema(), storage.PoolOptions{MaxConns: 1})
		if err != nil {
			if errors.Is(err, storage.ErrSchemaMissing) {
				return nil, errNoCatalog
			}
			return nil, err
		}
		defer cat.Close()
		return cat.ListRepos(ctx)
	}
}

func newWorkspaceListCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the registry's workspaces, their members, catalog status and schemas",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			reg, err := loadRegistry(cmd)
			if err != nil {
				return err
			}
			list := buildWorkspaceList(ctx, reg, catalogRows(reg))
			out := cmd.OutOrStdout()
			if asJSON {
				for _, w := range list.Workspaces {
					if w.Note != "" {
						fmt.Fprintf(cmd.ErrOrStderr(), "workspace %s: %s\n", w.Slug, w.Note)
					}
				}
				enc := json.NewEncoder(out)
				enc.SetIndent("", "  ")
				return enc.Encode(list)
			}
			for i, w := range list.Workspaces {
				if i > 0 {
					fmt.Fprintln(out)
				}
				fmt.Fprintf(out, "workspace %s (catalog %s)\n", w.Slug, w.CatalogSchema)
				if w.Note != "" {
					fmt.Fprintf(out, "  note: %s\n", w.Note)
				}
				for _, m := range w.Members {
					fmt.Fprintf(out, "  %-20s %-11s %-30s %s\n", m.Repo, m.Status, m.StorageSchema, m.Path)
				}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print as JSON")
	return cmd
}

func newWorkspacePruneCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "prune <repo>",
		Short: "Drop a missing member's schema and catalog rows (refuses active members)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			sc, err := loadScope(cmd)
			if err != nil {
				return err
			}
			schema, err := workspace.Prune(ctx, sc.Registry, sc.Workspace, args[0])
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "pruned %s (dropped schema %s)\n", args[0], schema)
			return nil
		},
	}
}
