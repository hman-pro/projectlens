//go:build smoke

package smoketest

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mark3labs/mcp-go/client"
	"github.com/mark3labs/mcp-go/mcp"
	"gopkg.in/yaml.v3"

	"github.com/hman-pro/projectlens/internal/gitenv"
)

// repoRoot returns the directory containing go.mod, walking up from the cwd.
func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("go.mod not found above %s", dir)
		}
		dir = parent
	}
}

// binPath returns <repoRoot>/bin/<name>, failing if it has not been built.
func binPath(t *testing.T, name string) string {
	t.Helper()
	p := filepath.Join(repoRoot(t), "bin", name)
	if _, err := os.Stat(p); err != nil {
		t.Fatalf("%s not found: run make build first", p)
	}
	return p
}

// adminURL returns the connection URL used to create throwaway databases.
func adminURL(t *testing.T) string {
	t.Helper()
	for _, k := range []string{"PROJECTLENS_SMOKE_DATABASE_URL", "PROJECTLENS_DATABASE_URL"} {
		if v := os.Getenv(k); v != "" {
			return v
		}
	}
	t.Fatalf("set PROJECTLENS_DATABASE_URL (e.g. make docker-up)")
	return ""
}

// freshDatabase creates smoke_<hex>, drops it on cleanup, and returns its URL.
func freshDatabase(t *testing.T) string {
	t.Helper()
	admin := adminURL(t)
	if u, err := url.Parse(admin); err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") {
		t.Fatalf("admin database URL must be a postgres:// URL")
	}
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatalf("random: %v", err)
	}
	name := "smoke_" + hex.EncodeToString(b[:])
	quoted := pgx.Identifier{name}.Sanitize()

	ctx := context.Background()
	conn, err := pgx.Connect(ctx, admin)
	if err != nil {
		t.Fatalf("connect admin database: %v", err)
	}
	defer conn.Close(ctx)
	if _, err := conn.Exec(ctx, "CREATE DATABASE "+quoted); err != nil {
		t.Fatalf("create database %s: %v", name, err)
	}
	t.Cleanup(func() {
		c, err := pgx.Connect(context.Background(), admin)
		if err != nil {
			t.Errorf("cleanup connect: %v", err)
			return
		}
		defer c.Close(context.Background())
		if _, err := c.Exec(context.Background(), "DROP DATABASE IF EXISTS "+quoted+" WITH (FORCE)"); err != nil {
			t.Errorf("drop database %s: %v", name, err)
		}
	})

	u, err := url.Parse(admin)
	if err != nil {
		t.Fatalf("parse admin url: %v", err)
	}
	u.Path = "/" + name
	return u.String()
}

// subprocEnv is the environment for child processes: the parent env without
// PROJECTLENS_* and repo-local git vars, plus extra.
func subprocEnv(extra ...string) []string {
	var env []string
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "PROJECTLENS_") {
			continue
		}
		env = append(env, kv)
	}
	env = gitenv.ScrubStrict(env)
	return append(env, extra...)
}

// smokeEnv is the child environment with the variables that godotenv would
// otherwise fill in from <repo>/.env pinned explicitly: godotenv never
// overrides a variable that is already set.
func smokeEnv(ollamaURL, dbURL, registry string) []string {
	return subprocEnv(
		"PROJECTLENS_OLLAMA_ENDPOINT="+ollamaURL,
		"PROJECTLENS_DATABASE_URL="+dbURL,
		"PROJECTLENS_REGISTRY="+registry,
	)
}

// fixtureGitEnv is the environment for git commands that build fixture
// repositories: no user or system config, a fixed author.
func fixtureGitEnv() []string {
	return subprocEnv(
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=smoke", "GIT_AUTHOR_EMAIL=smoke@example.com",
		"GIT_COMMITTER_NAME=smoke", "GIT_COMMITTER_EMAIL=smoke@example.com",
	)
}

func git(t *testing.T, dir string, env []string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = env
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}

// junkFiles are build-output and virtualenv files buildFixtureRepo adds to
// the copy. Each defines a symbol found nowhere else, so a leak is visible
// through find_symbol as well as in the files table.
var junkFiles = map[string]string{
	"services/billing/bin/Debug/Gen.cs": "namespace Acme.Billing;\n\npublic class BinDebugArtifact\n{\n    public void Run() { }\n}\n",
	"services/billing/obj/X.cs":         "namespace Acme.Billing;\n\npublic class ObjArtifact\n{\n    public void Run() { }\n}\n",
	"services/reports/.venv/lib/x.py":   "def venv_only_helper():\n    return 1\n",
}

// buildFixtureRepo copies testdata/smoke-repo into a temp git repo with 3
// commits. Commits 2 and 3 each touch the same Go, C# and Python files, so
// history and coupling cover every language.
func buildFixtureRepo(t *testing.T) string {
	t.Helper()
	src := filepath.Join(repoRoot(t), "testdata", "smoke-repo")
	dst := t.TempDir()
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o644)
	})
	if err != nil {
		t.Fatalf("copy fixture: %v", err)
	}
	// Build output and virtualenv files are not committed to testdata (the
	// repo .gitignore has bin/), so materialise them here; indexing must
	// still exclude them.
	for rel, body := range junkFiles {
		target := filepath.Join(dst, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			t.Fatalf("mkdir for %s: %v", rel, err)
		}
		if err := os.WriteFile(target, []byte(body), 0o644); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}

	env := fixtureGitEnv()
	git(t, dst, env, "init", "-b", "main")
	// -f: commit the junk files even if a user-level excludes file ignores them.
	git(t, dst, env, "add", "-f", ".")
	git(t, dst, env, "commit", "-m", "add widget store")
	revised := []struct{ path, comment string }{
		{"widget/widget.go", "//"},
		{"main.go", "//"},
		{"services/billing/InvoiceService.cs", "//"},
		{"services/reports/reports/service.py", "#"},
	}
	for _, rev := range []string{"rev 2", "rev 3"} {
		for _, r := range revised {
			f := r.path
			fh, err := os.OpenFile(filepath.Join(dst, f), os.O_APPEND|os.O_WRONLY, 0o644)
			if err != nil {
				t.Fatalf("open %s: %v", f, err)
			}
			if _, err := fmt.Fprintf(fh, "%s %s\n", r.comment, rev); err != nil {
				fh.Close()
				t.Fatalf("append %s: %v", f, err)
			}
			if err := fh.Close(); err != nil {
				t.Fatalf("close %s: %v", f, err)
			}
		}
		git(t, dst, env, "commit", "-am", rev)
	}
	return dst
}

// writeConfig writes a smoke index.yaml derived from configs/index.yaml. It
// has no repo_path: the registry supplies each member's path.
func writeConfig(t *testing.T, ollamaURL string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(repoRoot(t), "configs", "index.yaml"))
	if err != nil {
		t.Fatalf("read template config: %v", err)
	}
	var cfg map[string]any
	if err := yaml.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("parse template config: %v", err)
	}
	section := func(name string) map[string]any {
		m, ok := cfg[name].(map[string]any)
		if !ok {
			t.Fatalf("template config has no %q section", name)
		}
		return m
	}
	delete(cfg, "repo_path")
	section("embeddings")["endpoint"] = ollamaURL
	section("summarization")["enabled"] = false
	hist := section("history")
	hist["min_commits_per_file"] = 1
	hist["coupling_min_cochanges"] = 2
	idx := section("index")
	patterns, ok := idx["exclude_patterns"].([]any)
	if !ok {
		t.Fatalf("template config index.exclude_patterns is %T, want a list", idx["exclude_patterns"])
	}
	var excludes []any
	for _, e := range patterns {
		if e != "**/testdata/**" {
			excludes = append(excludes, e)
		}
	}
	idx["exclude_patterns"] = excludes

	out, err := yaml.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	p := filepath.Join(t.TempDir(), "index.yaml")
	if err := os.WriteFile(p, out, 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return p
}

// writeRegistry marshals reg into <dir>/workspaces.yaml and returns its path.
func writeRegistry(t *testing.T, dir string, reg map[string]any) string {
	t.Helper()
	out, err := yaml.Marshal(reg)
	if err != nil {
		t.Fatalf("marshal registry: %v", err)
	}
	p := filepath.Join(dir, "workspaces.yaml")
	if err := os.WriteFile(p, out, 0o644); err != nil {
		t.Fatalf("write registry: %v", err)
	}
	return p
}

// runLens runs bin/lens from the repo root and returns combined output,
// failing the test on a non-zero exit.
func runLens(t *testing.T, env []string, args ...string) string {
	t.Helper()
	stdout, stderr, code := runLensCode(t, env, args...)
	if code != 0 {
		t.Fatalf("lens %s: exit %d\nstdout:\n%s\nstderr:\n%s", strings.Join(args, " "), code, stdout, stderr)
	}
	return stdout + stderr
}

// runLensCode runs bin/lens from the repo root and returns its stdout,
// stderr and exit code. Logs go to stderr, so stdout is parseable --json.
func runLensCode(t *testing.T, env []string, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	stdout, stderr, code, err := execLens(binPath(t, "lens"), repoRoot(t), env, args...)
	if err != nil {
		t.Fatalf("%v", err)
	}
	return stdout, stderr, code
}

// execLens runs the lens binary at bin in dir and returns its stdout, stderr
// and exit code; err is set only when it could not be run. It never calls
// t.Fatal, so it is safe from goroutines other than the test's.
func execLens(bin, dir string, env []string, args ...string) (stdout, stderr string, code int, err error) {
	cmd := exec.Command(bin, args...)
	cmd.Dir = dir
	cmd.Env = env
	var out, errOut bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errOut
	runErr := cmd.Run()
	var exitErr *exec.ExitError
	switch {
	case runErr == nil:
	case errors.As(runErr, &exitErr):
		code = exitErr.ExitCode()
	default:
		return "", "", 0, fmt.Errorf("lens %s: %w", strings.Join(args, " "), runErr)
	}
	return out.String(), errOut.String(), code, nil
}

// lensJSON runs bin/lens, requires exit 0, and strictly decodes stdout into T.
func lensJSON[T any](t *testing.T, env []string, args ...string) T {
	t.Helper()
	stdout, stderr, code := runLensCode(t, env, args...)
	if code != 0 {
		t.Fatalf("lens %s: exit %d\nstdout:\n%s\nstderr:\n%s", strings.Join(args, " "), code, stdout, stderr)
	}
	var out T
	dec := json.NewDecoder(strings.NewReader(stdout))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&out); err != nil {
		t.Fatalf("lens %s: decode stdout: %v\n%s", strings.Join(args, " "), err, stdout)
	}
	return out
}

// startMCP runs bin/lens-mcp over the registry on a free port and returns its
// base URL (http://127.0.0.1:<port>) once the port accepts connections.
// Endpoints are <base>/<ws>/<repo>/mcp and <base>/<ws>/mcp.
func startMCP(t *testing.T, registry string, env []string) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("pick port: %v", err)
	}
	port := strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
	ln.Close()

	cmd := exec.Command(binPath(t, "lens-mcp"))
	// Run from an empty dir so godotenv finds no .env; registry paths are absolute.
	cmd.Dir = t.TempDir()
	cmd.Env = append(append([]string{}, env...),
		"PROJECTLENS_REGISTRY="+registry,
		"PROJECTLENS_MCP_PORT="+port,
	)
	var logs syncBuffer
	cmd.Stdout = &logs
	cmd.Stderr = &logs
	if err := cmd.Start(); err != nil {
		t.Fatalf("start lens-mcp: %v", err)
	}
	exited := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(exited)
	}()
	t.Cleanup(func() {
		_ = cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-exited:
		case <-time.After(10 * time.Second):
			_ = cmd.Process.Kill()
			<-exited
		}
		if t.Failed() {
			t.Logf("lens-mcp output:\n%s", logs.String())
		}
	})

	addr := "127.0.0.1:" + port
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-exited:
			t.Fatalf("lens-mcp exited before accepting connections:\n%s", logs.String())
		default:
		}
		if conn, err := net.DialTimeout("tcp", addr, 200*time.Millisecond); err == nil {
			conn.Close()
			return "http://" + addr
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("lens-mcp did not accept connections on %s within 15s", addr)
	return ""
}

// syncBuffer is a bytes.Buffer safe for the child's concurrent writes and
// the test's reads.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// mcpClient connects an initialized MCP client to endpoint and closes it on
// cleanup.
func mcpClient(t *testing.T, endpoint string) *client.Client {
	t.Helper()
	ctx := context.Background()
	c, err := client.NewStreamableHttpClient(endpoint)
	if err != nil {
		t.Fatalf("new mcp client %s: %v", endpoint, err)
	}
	t.Cleanup(func() { c.Close() })
	if err := c.Start(ctx); err != nil {
		t.Fatalf("start mcp client %s: %v", endpoint, err)
	}
	var initReq mcp.InitializeRequest
	initReq.Params.ProtocolVersion = mcp.LATEST_PROTOCOL_VERSION
	initReq.Params.ClientInfo = mcp.Implementation{Name: "smoke-test", Version: "0"}
	if _, err := c.Initialize(ctx, initReq); err != nil {
		t.Fatalf("initialize %s: %v", endpoint, err)
	}
	return c
}

// callToolError calls an MCP tool that must fail and returns its error text.
func callToolError(t *testing.T, c *client.Client, name string, args map[string]any) string {
	t.Helper()
	var req mcp.CallToolRequest
	req.Params.Name = name
	req.Params.Arguments = args
	res, err := c.CallTool(context.Background(), req)
	if err != nil {
		t.Fatalf("call %s: %v", name, err)
	}
	if !res.IsError {
		t.Fatalf("tool %s %v succeeded, want a tool error: %+v", name, args, res.StructuredContent)
	}
	var texts []string
	for _, content := range res.Content {
		if tc, ok := content.(mcp.TextContent); ok {
			texts = append(texts, tc.Text)
		}
	}
	return strings.Join(texts, "\n")
}

// callTool calls an MCP tool and strictly decodes its structured content into T.
func callTool[T any](t *testing.T, c *client.Client, name string, args map[string]any) T {
	t.Helper()
	var req mcp.CallToolRequest
	req.Params.Name = name
	req.Params.Arguments = args
	res, err := c.CallTool(context.Background(), req)
	if err != nil {
		t.Fatalf("call %s: %v", name, err)
	}
	if res.IsError {
		var texts []string
		for _, content := range res.Content {
			if tc, ok := content.(mcp.TextContent); ok {
				texts = append(texts, tc.Text)
			}
		}
		t.Fatalf("tool %s returned an error: %s", name, strings.Join(texts, "\n"))
	}
	if res.StructuredContent == nil {
		t.Fatalf("tool %s returned no structured content", name)
	}
	raw, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatalf("marshal %s structured content: %v", name, err)
	}
	var out T
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&out); err != nil {
		t.Fatalf("decode %s payload: %v\n%s", name, err, raw)
	}
	return out
}

// queryStrings runs a single-column text query against dbURL and returns the rows.
func queryStrings(t *testing.T, dbURL, sql string, args ...any) []string {
	t.Helper()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dbURL)
	if err != nil {
		t.Fatalf("connect smoke database: %v", err)
	}
	defer conn.Close(ctx)
	rows, err := conn.Query(ctx, sql, args...)
	if err != nil {
		t.Fatalf("query %q: %v", sql, err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatalf("collect %q: %v", sql, err)
	}
	return out
}

// table returns schema.name, both quoted, for SQL against a member schema.
func table(schema, name string) string {
	return pgx.Identifier{schema, name}.Sanitize()
}
