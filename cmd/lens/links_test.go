package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/hman-pro/projectlens/internal/httplink"
	"github.com/hman-pro/projectlens/internal/storage"
	"github.com/hman-pro/projectlens/internal/workspace"
)

// hookRun runs withLinkStepUsing around run on a command with a --dry-run flag
// and returns the error and stderr.
func hookRun(t *testing.T, d linkDeps, dryRun bool, run func(*cobra.Command, []string) error) (error, string, int) {
	t.Helper()
	cmd := &cobra.Command{Use: "x"}
	cmd.Flags().Bool("dry-run", false, "")
	if dryRun {
		_ = cmd.Flags().Set("dry-run", "true")
	}
	var errBuf bytes.Buffer
	cmd.SetErr(&errBuf)
	cmd.SetContext(context.Background())
	steps := 0
	step := d.step
	d.step = func(ctx context.Context, c *cobra.Command, trigger string) (httplink.Summary, error) {
		steps++
		if step == nil {
			return httplink.Summary{Trigger: trigger}, nil
		}
		return step(ctx, c, trigger)
	}
	err := withLinkStepUsing(d, "reindex", run)(cmd, nil)
	return err, errBuf.String(), steps
}

func okDeps() linkDeps {
	return linkDeps{validate: func(*cobra.Command) error { return nil }}
}

func TestWithLinkStep_RunsAfterSuccessAndMemberFailures(t *testing.T) {
	for name, runErr := range map[string]error{"nil": nil, "exit1": &exitError{code: 1, err: errors.New("2 of 3 member(s) failed")}} {
		err, stderr, steps := hookRun(t, okDeps(), false, func(*cobra.Command, []string) error { return runErr })
		if steps != 1 {
			t.Errorf("%s: link step ran %d times, want 1", name, steps)
		}
		if err != runErr {
			t.Errorf("%s: err = %v, want run's error unchanged", name, err)
		}
		if !strings.Contains(stderr, "http links: matched 0, model_linked 0, possible 0, unresolved 0, external 0 (model off)") {
			t.Errorf("%s: stderr = %q", name, stderr)
		}
	}
}

func TestWithLinkStep_SkippedOnOtherErrorsDryRunAndCancel(t *testing.T) {
	boom := errors.New("boom")
	if err, _, steps := hookRun(t, okDeps(), false, func(*cobra.Command, []string) error { return boom }); steps != 0 || err != boom {
		t.Errorf("other error: steps %d err %v", steps, err)
	}
	if _, _, steps := hookRun(t, okDeps(), true, func(*cobra.Command, []string) error { return nil }); steps != 0 {
		t.Errorf("dry-run: link step ran")
	}
	cmd := &cobra.Command{Use: "x"}
	ctx, cancel := context.WithCancel(context.Background())
	cmd.SetContext(ctx)
	ran := false
	d := okDeps()
	d.step = func(context.Context, *cobra.Command, string) (httplink.Summary, error) {
		ran = true
		return httplink.Summary{}, nil
	}
	err := withLinkStepUsing(d, "reindex", func(*cobra.Command, []string) error {
		cancel()
		return &exitError{code: 1}
	})(cmd, nil)
	if ran || err == nil {
		t.Errorf("cancelled: ran=%v err=%v", ran, err)
	}
}

func TestWithLinkStep_FailedStepKeepsExitStatus(t *testing.T) {
	d := okDeps()
	d.step = func(context.Context, *cobra.Command, string) (httplink.Summary, error) {
		return httplink.Summary{}, fmt.Errorf("catalog down")
	}
	err, stderr, _ := hookRun(t, d, false, func(*cobra.Command, []string) error { return nil })
	if err != nil {
		t.Errorf("err = %v, want nil", err)
	}
	if !strings.Contains(stderr, "http links: failed: catalog down") {
		t.Errorf("stderr = %q", stderr)
	}
}

func TestWithLinkStep_ModelTextInLine(t *testing.T) {
	d := okDeps()
	d.step = func(context.Context, *cobra.Command, string) (httplink.Summary, error) {
		s := httplink.Summary{}
		s.Counts.Matched = 4
		s.Model.Enabled = true
		s.Model.Reason = "cannot connect"
		return s, nil
	}
	_, stderr, _ := hookRun(t, d, false, func(*cobra.Command, []string) error { return nil })
	want := "http links: matched 4, model_linked 0, possible 0, unresolved 0, external 0 (model unavailable: cannot connect)"
	if !strings.Contains(stderr, want) {
		t.Errorf("stderr = %q, want %q", stderr, want)
	}
}

func TestWithLinkStep_InvalidConfigFailsBeforeRun(t *testing.T) {
	d := linkDeps{validate: func(*cobra.Command) error { return errors.New("http_links.decider.timeout_seconds must be > 0") }}
	ran := false
	err, _, steps := hookRun(t, d, false, func(*cobra.Command, []string) error { ran = true; return nil })
	if err == nil || ran || steps != 0 {
		t.Errorf("err=%v ran=%v steps=%d", err, ran, steps)
	}
}

// Only bootstrap, reindex and index-all run the link step.
func TestLinkHookWiring(t *testing.T) {
	root := newRootCmd()
	for _, c := range root.Commands() {
		if c.RunE == nil {
			continue
		}
		want := c.Name() == "bootstrap" || c.Name() == "reindex" || c.Name() == "index-all"
		if got := linkWrapped(c); got != want {
			t.Errorf("%s: link step wired = %v, want %v", c.Name(), got, want)
		}
	}
}

func TestIndexLinksRefusesRepo(t *testing.T) {
	root := newRootCmd()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs([]string{"index-links", "--repo", "x"})
	err := root.Execute()
	if err == nil || err.Error() != "index-links is workspace-wide; drop --repo" {
		t.Fatalf("err = %v", err)
	}
}

// T032: an unreachable database makes index-links fail (exit 1).
func TestIndexLinksUnreachableDatabase(t *testing.T) {
	dir := t.TempDir()
	mkGitDir(t, filepath.Join(dir, "w", "a"))
	reg := writeRegistry(t, dir, "workspaces:\n  - slug: w\n    root: w\n")
	root := newRootCmd()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs([]string{"index-links", "--registry", reg, "--workspace", "w", "--db", "postgres://u:p@127.0.0.1:1/x?sslmode=disable&connect_timeout=2"})
	if err := root.Execute(); err == nil {
		t.Fatal("want an error for an unreachable database")
	}
}

// TestLinkMembers_NotReadyListedMissingDropped (FR-016a): an active member
// that is not ready reaches the link step without a pool (listed without
// facts); only a missing member is left out.
func TestLinkMembers_NotReadyListedMissingDropped(t *testing.T) {
	ready := &storage.DB{}
	rt := &workspace.Runtime{
		Order: []string{"gone", "ready", "unready"},
		Members: map[string]*workspace.MemberRuntime{
			"gone":    {Slug: "gone", Status: "missing", NotReady: "missing"},
			"ready":   {Slug: "ready", Status: "active", DB: ready},
			"unready": {Slug: "unready", Status: "active", NotReady: "not_ready: schema ws_x__unready does not exist"},
		},
	}
	got := linkMembers(rt)
	want := []httplink.Member{{Slug: "ready", DB: ready}, {Slug: "unready"}}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("linkMembers = %+v, want %+v", got, want)
	}
}
