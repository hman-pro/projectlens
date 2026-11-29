package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/hman-pro/projectlens/internal/logger"
	"github.com/hman-pro/projectlens/internal/storage"
	"github.com/hman-pro/projectlens/internal/storage/writelock"
)

// runRecorder records a workspace run in the catalog (research R12).
// *storage.DB on a catalog schema satisfies it.
type runRecorder interface {
	StartWorkspaceRun(ctx context.Context, command string) (int64, error)
	FinishWorkspaceRun(ctx context.Context, id int64, status string, members map[string]storage.MemberOutcome) error
}

// memberTarget is one member of a workspace-wide run. A non-empty Skip is
// the reason it is skipped without running.
type memberTarget struct {
	Slug string
	Skip string
}

// skipError marks a member the run body found unusable (for example, not
// ready); runMembers records it as skipped, not failed.
type skipError struct{ reason string }

func (e skipError) Error() string { return e.reason }

func skipMember(reason string) error { return skipError{reason: reason} }

// Member outcomes, as stored in workspace_runs.members.
const (
	outcomeSucceeded = "succeeded"
	outcomeFailed    = "failed"
	outcomeSkipped   = "skipped"
)

// runMembers runs body for every target in slug order, sequentially. A
// failing member is recorded and the run continues; once ctx is cancelled the
// loop stops and the remaining members are recorded skipped (interrupted). It records one
// workspace_runs row, prints `<repo>: succeeded|failed (<reason>)|skipped
// (<reason>)` per member and then `workspace run <id>: completed|failed`,
// and returns an exit-1 error when any member failed.
func runMembers(ctx context.Context, out io.Writer, rec runRecorder, command string,
	targets []memberTarget, body func(ctx context.Context, slug string) error) error {
	sorted := append([]memberTarget(nil), targets...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Slug < sorted[j].Slug })

	id, err := rec.StartWorkspaceRun(ctx, command)
	if err != nil {
		return fmt.Errorf("workspace run: %w", err)
	}
	outcomes := make(map[string]storage.MemberOutcome, len(sorted))
	failed := 0
	interrupted := false
	for _, t := range sorted {
		if t.Skip != "" {
			outcomes[t.Slug] = storage.MemberOutcome{Outcome: outcomeSkipped, Reason: t.Skip}
			continue
		}
		if interrupted || ctx.Err() != nil {
			// Cancelled (Ctrl+C): record the rest without running them.
			interrupted = true
			outcomes[t.Slug] = storage.MemberOutcome{Outcome: outcomeSkipped, Reason: "interrupted"}
			continue
		}
		start := time.Now()
		runErr := body(ctx, t.Slug)
		o := storage.MemberOutcome{Outcome: outcomeSucceeded, DurationMS: time.Since(start).Milliseconds()}
		var skip skipError
		var busy writelock.ErrBusy
		switch {
		case runErr == nil:
		case errors.As(runErr, &skip):
			o.Outcome, o.Reason = outcomeSkipped, oneLine(skip.reason)
		case errors.As(runErr, &busy):
			o.Outcome = outcomeFailed
			o.Reason = fmt.Sprintf("locked by pid=%d host=%s cmd=%q", busy.HolderPID, busy.HolderHost, busy.HolderCmd)
		default:
			o.Outcome, o.Reason = outcomeFailed, oneLine(runErr.Error())
		}
		if o.Outcome == outcomeFailed {
			failed++
			logger.Warn("member failed", "repo", t.Slug, "err", runErr)
		}
		outcomes[t.Slug] = o
	}

	status := "completed"
	if failed > 0 || interrupted {
		status = "failed"
	}
	// Record with a fresh context: an interrupted run must still be closed.
	bg, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	recErr := rec.FinishWorkspaceRun(bg, id, status, outcomes)

	for _, t := range sorted {
		o := outcomes[t.Slug]
		if o.Reason == "" {
			fmt.Fprintf(out, "%s: %s\n", t.Slug, o.Outcome)
		} else {
			fmt.Fprintf(out, "%s: %s (%s)\n", t.Slug, o.Outcome, o.Reason)
		}
	}
	fmt.Fprintf(out, "workspace run %d: %s\n", id, status)

	if recErr != nil {
		return fmt.Errorf("workspace run %d: %w", id, recErr)
	}
	if interrupted {
		return &exitError{code: 1, err: fmt.Errorf("workspace run %d: interrupted (%d member(s) failed)", id, failed)}
	}
	if failed > 0 {
		return &exitError{code: 1, err: fmt.Errorf("workspace run %d: %d of %d member(s) failed", id, failed, len(sorted))}
	}
	return nil
}

// oneLine folds a multi-line reason onto one line.
func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
