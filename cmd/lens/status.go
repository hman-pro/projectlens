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
			var rt *workspace.Runtime
			if sc.Repo != "" {
				rt, err = workspace.OpenMember(ctx, sc.Registry, sc.Workspace, sc.Repo, workspace.CLIMemberMaxConns)
			} else {
				rt, err = workspace.Open(ctx, sc.Registry, sc.Workspace)
			}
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
	for _, slug := range slugs {
		m := rt.Members[slug]
		st, err := workspace.BuildMemberStatus(ctx, slug, m.Path, m.DB, m.NotReady, git)
		if err != nil {
			return statusReport{}, err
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
