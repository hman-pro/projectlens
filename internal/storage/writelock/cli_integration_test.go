//go:build integration

package writelock_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/hman-pro/projectlens/internal/storage"
)

// TestCLI_TwoHoldersSerialize launches two single-member
// `debug-hold-lock --repo <slug> --hold 3s` invocations concurrently. The winner holds for 3 seconds,
// guaranteeing the loser observes ErrBusy. Deterministic — does not
// depend on whatever index-embed would actually do on the dev DB.
func TestCLI_TwoHoldersSerialize(t *testing.T) {
	dsn := os.Getenv("PROJECTLENS_DATABASE_URL")
	if dsn == "" {
		dsn = testDB
	}

	dir := t.TempDir()
	binPath := filepath.Join(dir, "lens")
	build := exec.Command("go", "build", "-o", binPath, "../../../cmd/lens/")
	build.Stderr = os.Stderr
	if err := build.Run(); err != nil {
		t.Fatalf("build lens: %v", err)
	}

	type result struct {
		exit int
		err  error
		out  string
	}
	// A one-member workspace with a random slug; its schemas are dropped at
	// the end (deferred after root.Close, so the drop runs first).
	ctx := context.Background()
	root, err := storage.ConnectRoot(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer root.Close()
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	slug := "t" + hex.EncodeToString(b)
	defer func() {
		for _, s := range []string{"ws_" + slug + "__repo", "ws_" + slug} {
			_, _ = root.Pool.Exec(context.Background(), "DROP SCHEMA IF EXISTS "+storage.QuoteSchema(s)+" CASCADE")
		}
	}()
	repo := filepath.Join(dir, "repo")
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	reg := filepath.Join(dir, "workspaces.yaml")
	if err := os.WriteFile(reg, []byte("database_url: "+dsn+"\nworkspaces:\n  - slug: "+slug+"\n    repos:\n      - path: repo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	migrate := exec.Command(binPath, "migrate", "--registry", reg, "--db", dsn)
	migrate.Dir = dir // migrations are embedded; the cwd holds none
	if out, err := migrate.CombinedOutput(); err != nil {
		t.Fatalf("lens migrate: %v\n%s", err, out)
	}

	run := func() result {
		var stderr bytes.Buffer
		c := exec.Command(binPath, "debug-hold-lock", "--hold", "3s",
			"--registry", reg, "--db", dsn, "--repo", "repo")
		c.Env = append(os.Environ(), "PROJECTLENS_DEBUG_HOLD_LOCK=1")
		c.Stderr = &stderr
		err := c.Run()
		exit := 0
		if ee, ok := err.(*exec.ExitError); ok {
			exit = ee.ExitCode()
		} else if err != nil {
			exit = -1
		}
		return result{exit: exit, err: err, out: stderr.String()}
	}
	var wg sync.WaitGroup
	results := make([]result, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i] = run()
		}(i)
	}
	wg.Wait()

	wins, busies := 0, 0
	for _, r := range results {
		switch r.exit {
		case 0:
			wins++
		case 75:
			if !strings.Contains(r.out, "another writer holds the lock") {
				t.Errorf("exit 75 but stderr lacks busy text: %q", r.out)
			}
			busies++
		default:
			t.Errorf("unexpected exit %d (err=%v stderr=%q)", r.exit, r.err, r.out)
		}
	}
	if wins != 1 || busies != 1 {
		t.Errorf("wins=%d busies=%d, want 1/1", wins, busies)
	}
}
