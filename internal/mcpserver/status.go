package mcpserver

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/hman-pro/projectlens/internal/indexstate"
	"github.com/hman-pro/projectlens/internal/workspace"
)

// status builds this member's MemberStatus. The git function reads through
// the member's inspector, so it follows the same repo path as before.
func (m *member) status(ctx context.Context) (workspace.MemberStatus, error) {
	git := func(ctx context.Context, _ string) (string, bool) { return m.gitHeadAndDirty(ctx) }
	return workspace.BuildMemberStatus(ctx, m.slug, m.repoPath, m.db, m.notReady, git)
}

func short(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

// renderIndexStatus is the text form: one line per member, the workspace
// run, then providers.
func renderIndexStatus(p IndexStatusPayload) string {
	var b strings.Builder
	fmt.Fprintf(&b, "ProjectLens Index Status (workspace %s)\n", p.Workspace)
	b.WriteString("=======================\n")
	for _, m := range p.Members {
		fmt.Fprintf(&b, "%s %s", m.Repo, m.State)
		if m.State == workspace.StateReady || m.State == workspace.StateNotIndexed {
			fmt.Fprintf(&b, " indexed=%s head=%s", short(m.IndexedCommit), short(m.Head))
			if m.Stale != nil {
				fmt.Fprintf(&b, " stale=%v", *m.Stale)
			}
			if m.Dirty {
				b.WriteString(" dirty=true")
			}
			if m.LastRun != nil {
				fmt.Fprintf(&b, " last_run=%s", m.LastRun.Status)
				if m.LastRun.Error != "" {
					fmt.Fprintf(&b, " (%s)", m.LastRun.Error)
				}
			}
		}
		b.WriteString("\n")
		if m.State == workspace.StateReady {
			renderStages(&b, m.Stages)
		}
		if d := m.Data; d != nil {
			fmt.Fprintf(&b, "  data: accesses=%d extracted=%d inferred=%d ambiguous=%d references=%d unresolved=%d\n",
				d.Accesses, d.Extracted, d.Inferred, d.Ambiguous, d.References, d.Unresolved)
		}
		if line := m.ModelTables.Line(); line != "" {
			fmt.Fprintf(&b, "  %s\n", line)
		}
		if len(m.Languages) > 0 {
			renderLanguages(&b, m.Languages)
		}
	}
	if len(p.DataDeclarationsUnmatched) > 0 {
		fmt.Fprintf(&b, "\ndeclarations matching nothing: %s\n", strings.Join(p.DataDeclarationsUnmatched, "; "))
	}
	if r := p.WorkspaceRun; r != nil {
		fmt.Fprintf(&b, "\nworkspace run %d: %s %s", r.ID, r.Command, r.Status)
		var failed []string
		for slug, o := range r.Members {
			if o.Outcome != "succeeded" {
				failed = append(failed, fmt.Sprintf("%s=%s", slug, o.Outcome))
			}
		}
		if len(failed) > 0 {
			sort.Strings(failed)
			fmt.Fprintf(&b, " (%s)", strings.Join(failed, ", "))
		}
		b.WriteString("\n")
	}
	if p.HTTPLinks != nil {
		fmt.Fprintf(&b, "http links: %s\n", p.HTTPLinks.Line())
		for _, line := range p.HTTPLinks.DetailLines() {
			fmt.Fprintf(&b, "  %s\n", line)
		}
	}
	if len(p.Providers) > 0 {
		renderProviders(&b, p.Providers)
	}
	if p.Scope != nil {
		b.WriteString(scopeNote(p.Scope))
	}
	return b.String()
}

// renderStages writes a compact per-stage line and an old-stage warning.
func renderStages(b *strings.Builder, stages map[string]indexstate.StageFreshness) {
	var parts []string
	for _, stage := range []string{"code", "summarize", "embed", "history", "datastore"} {
		st, ok := stages[stage]
		if !ok {
			continue
		}
		part := fmt.Sprintf("%s=%s", stage, st.Status)
		if st.CompletedAt != "" {
			part += fmt.Sprintf("(%.0fm ago)", st.AgeMinutes)
		}
		parts = append(parts, part)
	}
	if len(parts) > 0 {
		fmt.Fprintf(b, "  stages: %s\n", strings.Join(parts, " "))
	}
	for _, stage := range []string{"code", "summarize", "embed", "history", "datastore"} {
		if st, ok := stages[stage]; ok && st.Status == "completed" && st.AgeMinutes > 24*60 {
			fmt.Fprintf(b, "  WARNING: %s stage is %.0fh old — consider reindex.\n", stage, st.AgeMinutes/60)
		}
	}
}
