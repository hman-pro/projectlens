//go:build integration

package main

import (
	"bufio"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hman-pro/projectlens/internal/storage"
	"github.com/hman-pro/projectlens/internal/testdb"
	"github.com/hman-pro/projectlens/internal/workspace"
)

// TestInterruptRecordsWorkspaceRun sends SIGINT to a real lens binary in the
// middle of a workspace-wide run: it exits promptly with code 1, the run is
// recorded failed, and the member after the interrupted one is skipped
// (interrupted).
func TestInterruptRecordsWorkspaceRun(t *testing.T) {
	url := testdb.URL(t)
	ctx := context.Background()
	root := testdb.Root(t)
	slug := workspaceSlug(t, root)

	dir := t.TempDir()
	bin := filepath.Join(dir, "lens")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build lens: %v\n%s", err, out)
	}
	for _, r := range []string{"alpha", "beta"} {
		gitRepo(t, filepath.Join(dir, "src", r))
	}
	reg := writeRegistry(t, dir, "database_url: "+url+"\nworkspaces:\n  - slug: "+slug+"\n    root: src\n")
	if _, err := lensRun(t, "--registry", reg, "--workspace", slug, "migrate"); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	c := exec.Command(bin, "--registry", reg, "--workspace", slug, "debug-hold-lock", "--hold", "60s")
	c.Env = append(os.Environ(), "PROJECTLENS_DEBUG_HOLD_LOCK=1")
	stdout, err := c.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	lines := make(chan string, 16)
	go func() {
		sc := bufio.NewScanner(stdout)
		for sc.Scan() {
			lines <- sc.Text()
		}
		close(lines)
	}()
	var out []string
	deadline := time.After(30 * time.Second)
waitAcquired:
	for {
		select {
		case l, ok := <-lines:
			if !ok {
				t.Fatalf("lens exited before acquiring: %v", out)
			}
			out = append(out, l)
			if strings.Contains(l, "debug-hold-lock: acquired") {
				break waitAcquired
			}
		case <-deadline:
			_ = c.Process.Kill()
			t.Fatalf("lens never acquired the lock: %v", out)
		}
	}
	if err := c.Process.Signal(syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	for l := range lines {
		out = append(out, l)
	}
	err = c.Wait()
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("lens took %v to stop after SIGINT", d)
	}
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.ExitCode() != 1 {
		t.Fatalf("exit = %v, want code 1; output %v", err, out)
	}
	text := strings.Join(out, "\n")
	if !strings.Contains(text, "beta: skipped (interrupted)") || !strings.Contains(text, ": failed") {
		t.Fatalf("output = %s", text)
	}

	cat, err := storage.ConnectScoped(ctx, url, workspace.CatalogSchemaName(slug), storage.PoolOptions{MaxConns: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer cat.Close()
	wr, err := cat.LatestWorkspaceRun(ctx)
	if err != nil || wr == nil {
		t.Fatalf("latest workspace run: %+v, %v", wr, err)
	}
	if wr.Status != "failed" || wr.Members["beta"].Outcome != "skipped" || wr.Members["beta"].Reason != "interrupted" {
		t.Fatalf("recorded run = %+v", wr)
	}
}
