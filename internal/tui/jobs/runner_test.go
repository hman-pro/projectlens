package jobs_test

import (
	"context"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/hman-pro/projectlens/internal/tui/jobs"
	"github.com/hman-pro/projectlens/internal/tui/store"
)

func TestRunner_InitialStateIsIdle(t *testing.T) {
	r := jobs.NewRunner(jobs.RunnerTarget{}, nil)
	if got := r.State().Status; got != "idle" {
		t.Fatalf("status = %q, want %q", got, "idle")
	}
}

func TestRunner_StartRejectsInvalidSpec(t *testing.T) {
	r := jobs.NewRunner(jobs.RunnerTarget{BinaryPath: "/bin/true"}, nil)
	if err := r.Start(jobs.Spec{}); err == nil {
		t.Fatal("expected error for invalid spec")
	}
}

func TestRunner_StartExecutesAndCompletes(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PROJECTLENS_TUI_RUNS_DIR", dir)
	got := make(chan tea.Msg, 64)
	send := func(m tea.Msg) { got <- m }
	target := jobs.RunnerTarget{
		BinaryPath:  "/bin/sh",
		DatabaseURL: "postgres://x",
	}
	r := jobs.NewRunner(target, send)
	spec := jobs.Spec{
		Key: 'X', Name: "echo",
		Args:    []string{"-c", "echo hello && echo world 1>&2"},
		Confirm: jobs.ConfirmYesNo,
		Preflight: func(_ context.Context, _ store.Store) (int, string, error) {
			return 0, "", nil
		},
		Headline: func(int, string) string { return "" },
	}
	if err := r.Start(spec); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(5 * time.Second)
	var completed *jobs.JobCompletedMsg
	for completed == nil {
		select {
		case msg := <-got:
			if c, ok := msg.(jobs.JobCompletedMsg); ok {
				completed = &c
			}
		case <-deadline:
			t.Fatal("timeout waiting for JobCompletedMsg")
		}
	}
	if completed.Status != "succeeded" {
		t.Errorf("status = %q, want succeeded", completed.Status)
	}
	if len(completed.Tail) < 2 {
		t.Errorf("tail too short: %v", completed.Tail)
	}
	data, err := os.ReadFile(completed.LogPath)
	if err != nil {
		t.Fatal(err)
	}
	body := string(data)
	if !strings.Contains(body, "hello") || !strings.Contains(body, "world") {
		t.Errorf("log missing lines: %q", body)
	}
}

func TestRunner_PassesDatabaseURLInEnvNotArgv(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PROJECTLENS_TUI_RUNS_DIR", dir)
	t.Setenv("PROJECTLENS_DATABASE_URL", "postgres://inherited")
	got := make(chan tea.Msg, 64)
	send := func(m tea.Msg) { got <- m }
	const url = "postgres://u:s3cret@h:5432/d"
	r := jobs.NewRunner(jobs.RunnerTarget{BinaryPath: "/bin/sh", DatabaseURL: url}, send)
	spec := jobs.Spec{
		Key: 'X', Name: "env",
		Args:      []string{"-c", `echo "url=$PROJECTLENS_DATABASE_URL"`},
		Confirm:   jobs.ConfirmYesNo,
		Preflight: func(_ context.Context, _ store.Store) (int, string, error) { return 0, "", nil },
		Headline:  func(int, string) string { return "" },
	}
	if err := r.Start(spec); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(5 * time.Second)
	for {
		select {
		case msg := <-got:
			switch m := msg.(type) {
			case jobs.JobStartedMsg:
				if strings.Contains(strings.Join(m.Argv, " "), "s3cret") {
					t.Errorf("argv carries the password: %v", m.Argv)
				}
			case jobs.JobCompletedMsg:
				if !strings.Contains(strings.Join(m.Tail, "\n"), "url="+url) {
					t.Errorf("child env lacks the target URL: %v", m.Tail)
				}
				return
			}
		case <-deadline:
			t.Fatal("timeout waiting for JobCompletedMsg")
		}
	}
}

func TestRunner_CancelStopsLongRunningJob(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PROJECTLENS_TUI_RUNS_DIR", dir)
	got := make(chan tea.Msg, 64)
	send := func(m tea.Msg) { got <- m }
	target := jobs.RunnerTarget{BinaryPath: "/bin/sh", DatabaseURL: "postgres://x"}
	r := jobs.NewRunner(target, send)
	spec := jobs.Spec{
		Key: 'X', Name: "sleep",
		// trap '' TERM ignores SIGTERM so we exercise the SIGKILL watchdog.
		Args:      []string{"-c", "trap '' TERM; sleep 30"},
		Confirm:   jobs.ConfirmYesNo,
		Preflight: func(_ context.Context, _ store.Store) (int, string, error) { return 0, "", nil },
		Headline:  func(int, string) string { return "" },
	}
	if err := r.Start(spec); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	r.Cancel()
	deadline := time.After(10 * time.Second)
	for {
		select {
		case msg := <-got:
			if c, ok := msg.(jobs.JobCompletedMsg); ok {
				if c.Status != "cancelled" {
					t.Errorf("status = %q, want cancelled", c.Status)
				}
				return
			}
		case <-deadline:
			t.Fatal("timeout: cancel did not terminate within 10s")
		}
	}
}

func TestRunner_StartReturnsErrJobInFlight(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PROJECTLENS_TUI_RUNS_DIR", dir)
	got := make(chan tea.Msg, 64)
	send := func(m tea.Msg) { got <- m }
	target := jobs.RunnerTarget{BinaryPath: "/bin/sh", DatabaseURL: "postgres://x"}
	r := jobs.NewRunner(target, send)
	spec := jobs.Spec{
		Key: 'X', Name: "wait",
		Args:      []string{"-c", "sleep 2"},
		Confirm:   jobs.ConfirmYesNo,
		Preflight: func(_ context.Context, _ store.Store) (int, string, error) { return 0, "", nil },
		Headline:  func(int, string) string { return "" },
	}
	if err := r.Start(spec); err != nil {
		t.Fatal(err)
	}
	if err := r.Start(spec); err != jobs.ErrJobInFlight {
		t.Fatalf("second Start = %v, want ErrJobInFlight", err)
	}
	r.Cancel()
	for {
		msg := <-got
		if _, ok := msg.(jobs.JobCompletedMsg); ok {
			return
		}
	}
}

// TestRunner_KeepsLastLinesUnderOneCPU pins the pipe-read race: Wait closes
// the child's pipes, so reading them must finish first or the last lines are
// lost. One CPU made the old order lose them on nearly every run.
func TestRunner_KeepsLastLinesUnderOneCPU(t *testing.T) {
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(1))
	t.Setenv("PROJECTLENS_TUI_RUNS_DIR", t.TempDir())
	want := []string{"out1", "out2", "err1", "out3"}
	for i := 0; i < 20; i++ {
		got := make(chan tea.Msg, 256)
		r := jobs.NewRunner(jobs.RunnerTarget{BinaryPath: "/bin/sh", DatabaseURL: "postgres://x"},
			func(m tea.Msg) { got <- m })
		spec := jobs.Spec{
			Key: 'X', Name: "lines",
			Args:      []string{"-c", "echo out1; echo out2; echo err1 1>&2; echo out3"},
			Confirm:   jobs.ConfirmYesNo,
			Preflight: func(_ context.Context, _ store.Store) (int, string, error) { return 0, "", nil },
			Headline:  func(int, string) string { return "" },
		}
		if err := r.Start(spec); err != nil {
			t.Fatal(err)
		}
		var done *jobs.JobCompletedMsg
		deadline := time.After(5 * time.Second)
		for done == nil {
			select {
			case msg := <-got:
				if c, ok := msg.(jobs.JobCompletedMsg); ok {
					done = &c
				}
			case <-deadline:
				t.Fatalf("run %d: timeout waiting for JobCompletedMsg", i)
			}
		}
		tail := strings.Join(done.Tail, "\n")
		data, err := os.ReadFile(done.LogPath)
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range want {
			if !strings.Contains(tail, w) {
				t.Fatalf("run %d: tail lacks %q: %v", i, w, done.Tail)
			}
			if !strings.Contains(string(data), w) {
				t.Fatalf("run %d: log lacks %q: %q", i, w, data)
			}
		}
	}
}
