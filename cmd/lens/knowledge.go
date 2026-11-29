package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/hman-pro/projectlens/internal/storage"
	"github.com/hman-pro/projectlens/internal/workspace"
)

// Knowledge scopes of --scope (contracts/cli.md).
const (
	knowledgeScopeRepo      = "repo"
	knowledgeScopeWorkspace = "workspace"
)

func newKnowledgeCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "knowledge",
		Short: "Query the captured knowledge layer (read-only; capture is MCP-only)",
	}
	cmd.AddCommand(newKnowledgeListCmd(), newKnowledgeShowCmd(),
		newKnowledgeDeleteCmd(), newKnowledgeSearchCmd())
	return cmd
}

// addScopeFlag adds --scope to a knowledge subcommand.
func addScopeFlag(cmd *cobra.Command, scope *string) {
	cmd.Flags().StringVar(scope, "scope", knowledgeScopeRepo,
		`"repo": the member's entries (--repo, else the member containing the current directory); "workspace": the workspace-wide entries in the catalog`)
}

// checkKnowledgeScope rejects a bad --scope value before any I/O, and an
// explicit --repo under --scope workspace unless the command uses it
// (search --anchor narrows to one member's anchors).
func checkKnowledgeScope(cmd *cobra.Command, scope string, repoApplies bool) error {
	if scope != knowledgeScopeRepo && scope != knowledgeScopeWorkspace {
		return fmt.Errorf("--scope must be %q or %q, got %q", knowledgeScopeRepo, knowledgeScopeWorkspace, scope)
	}
	if scope == knowledgeScopeWorkspace && !repoApplies {
		if f := cmd.Flag("repo"); f != nil && f.Changed {
			return fmt.Errorf("--repo does not apply to --scope workspace: workspace entries belong to no member")
		}
	}
	return nil
}

// knowledgeTarget is the knowledge store a command reads: a member's schema,
// or the catalog for workspace entries.
type knowledgeTarget struct {
	db    *storage.DB
	sc    *scope // set for the workspace scope
	close func()
}

// openKnowledge opens the store --scope selects. The repo scope opens the
// member (see pickMember); the workspace scope opens only the catalog.
// The caller has run checkKnowledgeScope.
func openKnowledge(ctx context.Context, cmd *cobra.Command, scopeFlag string) (*knowledgeTarget, error) {
	if scopeFlag == knowledgeScopeRepo {
		cs, err := openMember(ctx, cmd)
		if err != nil {
			return nil, err
		}
		return &knowledgeTarget{db: cs.DB(), close: cs.Close}, nil
	}
	sc, err := loadScope(cmd)
	if err != nil {
		return nil, err
	}
	cat, err := workspace.OpenCatalog(ctx, sc.Registry, sc.Workspace)
	if err != nil {
		return nil, err
	}
	return &knowledgeTarget{db: cat, sc: sc, close: cat.Close}, nil
}

func newKnowledgeListCmd() *cobra.Command {
	var category, tag, scopeFlag string
	var limit int
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List knowledge entries (most recent first)",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkKnowledgeScope(cmd, scopeFlag, false); err != nil {
				return err
			}
			ctx := context.Background()
			kt, err := openKnowledge(ctx, cmd, scopeFlag)
			if err != nil {
				return err
			}
			defer kt.close()

			entries, err := kt.db.ListKnowledgeEntries(ctx, storage.KnowledgeListFilters{
				Category: category, Tag: tag, Limit: limit,
			})
			if err != nil {
				return err
			}

			out := cmd.OutOrStdout()
			for _, e := range entries {
				fmt.Fprintf(out, "#%d [%s] %s\n", e.ID, e.Category, e.Title)
				if len(e.Tags) > 0 {
					fmt.Fprintf(out, "    tags: %s\n", strings.Join(e.Tags, ", "))
				}
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&category, "category", "", "filter by category")
	cmd.Flags().StringVar(&tag, "tag", "", "filter by tag")
	cmd.Flags().IntVar(&limit, "limit", 50, "max entries")
	addScopeFlag(cmd, &scopeFlag)
	return cmd
}

func newKnowledgeShowCmd() *cobra.Command {
	var scopeFlag string
	cmd := &cobra.Command{
		Use:   "show <id>",
		Short: "Print a knowledge entry as JSON",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkKnowledgeScope(cmd, scopeFlag, false); err != nil {
				return err
			}
			id, err := strconv.ParseInt(args[0], 10, 64)
			if err != nil {
				return fmt.Errorf("invalid id: %w", err)
			}

			ctx := context.Background()
			kt, err := openKnowledge(ctx, cmd, scopeFlag)
			if err != nil {
				return err
			}
			defer kt.close()

			e, err := kt.db.GetKnowledgeEntry(ctx, id)
			if err != nil {
				return err
			}
			if e == nil {
				return fmt.Errorf("no entry with id %d", id)
			}
			out, _ := json.MarshalIndent(e, "", "  ")
			fmt.Fprintln(cmd.OutOrStdout(), string(out))
			return nil
		},
	}
	addScopeFlag(cmd, &scopeFlag)
	return cmd
}

func newKnowledgeDeleteCmd() *cobra.Command {
	var scopeFlag string
	cmd := &cobra.Command{
		Use:   "delete <id>",
		Short: "Delete a knowledge entry (and its chunk + anchors)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkKnowledgeScope(cmd, scopeFlag, false); err != nil {
				return err
			}
			id, err := strconv.ParseInt(args[0], 10, 64)
			if err != nil {
				return fmt.Errorf("invalid id: %w", err)
			}

			ctx := context.Background()
			kt, err := openKnowledge(ctx, cmd, scopeFlag)
			if err != nil {
				return err
			}
			defer kt.close()

			// A workspace entry's member anchors go with it (ON DELETE CASCADE).
			n, err := kt.db.DeleteKnowledgeEntry(ctx, id)
			if err != nil {
				return err
			}
			if n == 0 {
				return fmt.Errorf("no entry with id %d", id)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "deleted entry %d\n", id)
			return nil
		},
	}
	addScopeFlag(cmd, &scopeFlag)
	return cmd
}

func newKnowledgeSearchCmd() *cobra.Command {
	var category, anchor, scopeFlag string
	var limit int
	cmd := &cobra.Command{
		Use:   "search <query>",
		Short: "Search knowledge by query and/or anchor",
		Args:  cobra.MinimumNArgs(0),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkKnowledgeScope(cmd, scopeFlag, true); err != nil {
				return err
			}
			query := strings.Join(args, " ")
			if query == "" && anchor == "" {
				return fmt.Errorf("provide a query or --anchor")
			}
			if anchor == "" {
				return fmt.Errorf("vector search is MCP-only; use --anchor here, or call search_knowledge via MCP")
			}
			parts := strings.SplitN(anchor, ":", 2)
			if len(parts) != 2 {
				return fmt.Errorf("--anchor must be type:ref")
			}
			a := storage.AnchorRequest{Type: parts[0], Ref: parts[1]}

			ctx := context.Background()
			kt, err := openKnowledge(ctx, cmd, scopeFlag)
			if err != nil {
				return err
			}
			defer kt.close()

			var hits []storage.KnowledgeEntry
			if kt.sc == nil {
				hits, err = kt.db.KnowledgeForAnchor(ctx, a, limit)
			} else {
				hits, err = workspaceAnchorEntries(ctx, kt.db, kt.sc.Repo, a, limit)
			}
			if err != nil {
				return err
			}
			for _, e := range hits {
				fmt.Fprintf(cmd.OutOrStdout(), "#%d [%s] %s\n", e.ID, e.Category, e.Title)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&category, "category", "", "filter by category")
	cmd.Flags().StringVar(&anchor, "anchor", "", "anchor in form type:ref (e.g., symbol:Foo)")
	cmd.Flags().IntVar(&limit, "limit", 10, "max results")
	addScopeFlag(cmd, &scopeFlag)
	return cmd
}

// workspaceAnchorEntries finds workspace entries anchored to a in repo, or
// in any catalog member when repo is empty. repo is the explicit --repo only
// (loadScope never fills it from the current directory), so a search from
// inside a member still covers every member. The ref matches the canonical
// ref stored at save time (the SCIP id for symbols) or the ref as given
// then; unlike search_knowledge, the CLI does not resolve it in the member.
func workspaceAnchorEntries(ctx context.Context, cat *storage.DB, repo string, a storage.AnchorRequest, limit int) ([]storage.KnowledgeEntry, error) {
	repos := []string{repo}
	if repo == "" {
		rows, err := cat.ListRepos(ctx)
		if err != nil {
			return nil, err
		}
		repos = repos[:0]
		for _, r := range rows {
			repos = append(repos, r.Slug)
		}
	}
	seen := map[int64]bool{}
	var out []storage.KnowledgeEntry
	for _, r := range repos {
		ids, err := cat.KnowledgeIDsForMemberAnchor(ctx, r, a.Type, a.Ref, limit)
		if err != nil {
			return nil, err
		}
		for _, id := range ids {
			if seen[id] || len(out) >= limit {
				continue
			}
			seen[id] = true
			e, err := cat.GetKnowledgeEntry(ctx, id)
			if err != nil {
				return nil, err
			}
			if e != nil {
				out = append(out, *e)
			}
		}
	}
	return out, nil
}
