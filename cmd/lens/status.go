package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sort"

	"github.com/spf13/cobra"

	"github.com/hman-pro/projectlens/internal/workspace"
)

// statusReport is `lens status --json` (contracts/cli.md).
type statusReport struct {
	Workspace    string                      `json:"workspace"`
	Members      []workspace.MemberStatus    `json:"members"`
	WorkspaceRun *workspace.WorkspaceRunView `json:"workspace_run,omitempty"`
}

func newStatusCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Show index status for every member (or --repo)",
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			sc, err := loadScope(cmd)
			if err != nil {
				return err
			}
			// Always every member, even with --repo: the data block's
			// unresolved count reads every member's catalog values.
			rt, err := workspace.Open(ctx, sc.Registry, sc.Workspace)
			if err != nil {
				return err
			}
			defer rt.Close()

			slugs := rt.Order
			if sc.Repo != "" {
				slugs = []string{sc.Repo}
			}
			report, err := buildStatusReport(ctx, rt, slugs, workspace.GitHeadAndDirty)
			if err != nil {
				return err
			}
			if asJSON, _ := cmd.Flags().GetBool("json"); asJSON {
				enc := json.NewEncoder(cmd.OutOrStdout())
				enc.SetIndent("", "  ")
				return enc.Encode(report)
			}
			renderStatusReport(cmd.OutOrStdout(), report)
			return nil
		},
	}
	cmd.Flags().Bool("json", false, "print the status as JSON")
	return cmd
}

// buildStatusReport gathers the named members' status and the latest
// workspace run. Unavailable members are reported with their state, not
// skipped (FR-022).
func buildStatusReport(ctx context.Context, rt *workspace.Runtime, slugs []string, git workspace.GitFunc) (statusReport, error) {
	report := statusReport{Workspace: rt.Workspace.Slug, Members: []workspace.MemberStatus{}}
	known, err := catalogKeys(ctx, rt)
	if err != nil {
		return statusReport{}, err
	}
	for _, slug := range slugs {
		m := rt.Members[slug]
		st, err := workspace.BuildMemberStatus(ctx, slug, m.Path, m.DB, m.NotReady, git)
		if err != nil {
			return statusReport{}, err
		}
		if known != nil {
			if err := workspace.AddDataStatus(ctx, &st, m.DB, known); err != nil {
				return statusReport{}, err
			}
		}
		report.Members = append(report.Members, st)
	}
	run, err := workspace.LatestWorkspaceRunView(ctx, rt.Catalog)
	if err != nil {
		return statusReport{}, err
	}
	report.WorkspaceRun = run
	return report, nil
}

// catalogKeys collects every opened member's catalog values when the
// workspace declares data (every member's config carries the declaration);
// nil otherwise, which leaves the data block off.
func catalogKeys(ctx context.Context, rt *workspace.Runtime) (workspace.CatalogKeys, error) {
	declared := false
	for _, m := range rt.Members {
		if m.Config != nil && m.Config.Datastore.Data != nil {
			declared = true
			break
		}
	}
	if !declared {
		return nil, nil
	}
	known := workspace.CatalogKeys{}
	for _, slug := range rt.Order {
		m := rt.Members[slug]
		if m.DB == nil || m.NotReady != "" {
			continue
		}
		values, err := m.DB.CatalogValues(ctx)
		if err != nil {
			return nil, fmt.Errorf("member %s catalog values: %w", slug, err)
		}
		known.Add(values)
	}
	return known, nil
}

func shortSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

// renderStatusReport prints one block per member, then the workspace run.
func renderStatusReport(out io.Writer, r statusReport) {
	fmt.Fprintf(out, "workspace: %s\n", r.Workspace)
	for _, m := range r.Members {
		fmt.Fprintf(out, "\nrepo: %s  [%s]\n", m.Repo, m.State)
		if m.State == workspace.StateMissing || m.State == workspace.StateNotReady {
			continue
		}
		if m.State == workspace.StateReady {
			fmt.Fprintf(out, "  last indexed:  %s\n", m.LastIndexedAt)
			fmt.Fprintf(out, "  indexed commit: %s\n", shortSHA(m.IndexedCommit))
		} else {
			fmt.Fprintf(out, "  not indexed yet: run 'lens index-all --repo %s'\n", m.Repo)
		}
		fmt.Fprintf(out, "  HEAD:          %s (dirty=%v)\n", shortSHA(m.Head), m.Dirty)
		if m.Stale != nil {
			fmt.Fprintf(out, "  stale:         %v\n", *m.Stale)
		}
		if d := m.Data; d != nil {
			fmt.Fprintf(out, "  data:          accesses=%d extracted=%d inferred=%d ambiguous=%d references=%d unresolved=%d\n",
				d.Accesses, d.Extracted, d.Inferred, d.Ambiguous, d.References, d.Unresolved)
		}
		if m.LastRun != nil {
			fmt.Fprintf(out, "  last run:      %s %s", m.LastRun.Stage, m.LastRun.Status)
			if m.LastRun.Error != "" {
				fmt.Fprintf(out, " (%s)", m.LastRun.Error)
			}
			fmt.Fprintln(out)
		}
	}
	if run := r.WorkspaceRun; run != nil {
		fmt.Fprintf(out, "\nworkspace run %d: %s %s (started %s)\n", run.ID, run.Command, run.Status, run.StartedAt)
		slugs := make([]string, 0, len(run.Members))
		for slug := range run.Members {
			slugs = append(slugs, slug)
		}
		sort.Strings(slugs)
		for _, slug := range slugs {
			o := run.Members[slug]
			fmt.Fprintf(out, "  %s: %s", slug, o.Outcome)
			if o.Reason != "" {
				fmt.Fprintf(out, " (%s)", o.Reason)
			}
			fmt.Fprintln(out)
		}
	}
}
