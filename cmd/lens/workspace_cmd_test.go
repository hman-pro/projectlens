package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/hman-pro/projectlens/internal/storage"
	"github.com/hman-pro/projectlens/internal/workspace"
)

func TestAddWorkspaceEntryCreatesRegistry(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "src")
	mkGitDir(t, filepath.Join(root, "a"))
	path := filepath.Join(dir, "configs", "workspaces.yaml") // configs/ does not exist yet

	if err := addWorkspaceEntry(path, workspace.Workspace{Slug: "w", Root: root}, "postgres://u@h/db"); err != nil {
		t.Fatal(err)
	}
	reg, err := workspace.LoadRegistry(path)
	if err != nil {
		t.Fatalf("written registry does not load: %v", err)
	}
	if reg.DatabaseURL != "postgres://u@h/db" {
		t.Fatalf("database_url = %q", reg.DatabaseURL)
	}
	if len(reg.Workspaces) != 1 || reg.Workspaces[0].Slug != "w" {
		t.Fatalf("workspaces = %+v", reg.Workspaces)
	}
}

func TestAddWorkspaceEntryAppendsAndKeepsOtherEntries(t *testing.T) {
	dir := t.TempDir()
	mkGitDir(t, filepath.Join(dir, "one", "a"))
	two := mkGitDir(t, filepath.Join(dir, "elsewhere", "b"))
	existing := "# my registry; keep this comment\n" +
		"database_url: postgres://keep@h/db\n" +
		"default_workspace: one\n" +
		"workspaces:\n" +
		"  - slug: one\n" +
		"    root: one   # relative to this file\n"
	path := writeRegistry(t, dir, existing)

	if err := addWorkspaceEntry(path, workspace.Workspace{Slug: "two", Repos: []workspace.RepoDecl{{Path: two}}}, "postgres://ignored@h/db"); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), "keep this comment") || !strings.Contains(string(data), "relative to this file") {
		t.Fatalf("comments lost:\n%s", data)
	}
	reg, err := workspace.LoadRegistry(path)
	if err != nil {
		t.Fatalf("appended registry does not load: %v\n%s", err, data)
	}
	if reg.DatabaseURL != "postgres://keep@h/db" || reg.DefaultWorkspace != "one" {
		t.Fatalf("existing keys changed: %+v", reg)
	}
	var slugs []string
	for _, w := range reg.Workspaces {
		slugs = append(slugs, w.Slug)
	}
	if !reflect.DeepEqual(slugs, []string{"one", "two"}) {
		t.Fatalf("workspaces = %v", slugs)
	}
	if reg.Workspaces[0].Root != filepath.Join(dir, "one") {
		t.Fatalf("one's root changed: %s", reg.Workspaces[0].Root)
	}
}

func TestAddWorkspaceEntryRejectsDuplicateSlug(t *testing.T) {
	dir := t.TempDir()
	mkGitDir(t, filepath.Join(dir, "one", "a"))
	other := mkGitDir(t, filepath.Join(dir, "other", "z"))
	path := writeRegistry(t, dir, "database_url: postgres://u@h/db\nworkspaces:\n  - slug: one\n    root: one\n")
	before, _ := os.ReadFile(path)

	err := addWorkspaceEntry(path, workspace.Workspace{Slug: "one", Root: filepath.Dir(other)}, "")
	if err == nil || !strings.Contains(err.Error(), `"one"`) || !strings.Contains(err.Error(), "already") {
		t.Fatalf("want a duplicate-slug error, got %v", err)
	}
	after, _ := os.ReadFile(path)
	if !bytes.Equal(before, after) {
		t.Fatal("registry changed on a rejected init")
	}
}

func TestAddWorkspaceEntryRejectsInvalidResultUnchanged(t *testing.T) {
	dir := t.TempDir()
	a := mkGitDir(t, filepath.Join(dir, "one", "a"))
	path := writeRegistry(t, dir, "database_url: postgres://u@h/db\nworkspaces:\n  - slug: one\n    root: one\n")
	before, _ := os.ReadFile(path)

	// a already belongs to workspace one.
	err := addWorkspaceEntry(path, workspace.Workspace{Slug: "two", Repos: []workspace.RepoDecl{{Path: a}}}, "")
	if err == nil || !strings.Contains(err.Error(), "one workspace") {
		t.Fatalf("want a validation error, got %v", err)
	}
	after, _ := os.ReadFile(path)
	if !bytes.Equal(before, after) {
		t.Fatal("registry changed on a rejected init")
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".workspaces") {
			t.Fatalf("temp file left behind: %s", e.Name())
		}
	}
}

func TestWorkspaceInitCommandRejectsDuplicateBeforeIO(t *testing.T) {
	dir := t.TempDir()
	mkGitDir(t, filepath.Join(dir, "one", "a"))
	path := writeRegistry(t, dir, "database_url: postgres://u@127.0.0.1:1/db\nworkspaces:\n  - slug: one\n    root: one\n")
	err := executeRoot(t, "--registry", path, "workspace", "init", "one", "--root", filepath.Join(dir, "one"))
	if err == nil || !strings.Contains(err.Error(), "already") {
		t.Fatalf("got %v", err)
	}
}

func TestWorkspaceInitCommandNeedsRootOrPath(t *testing.T) {
	path := filepath.Join(t.TempDir(), "workspaces.yaml")
	err := executeRoot(t, "--registry", path, "workspace", "init", "w")
	if err == nil || !strings.Contains(err.Error(), "--root") {
		t.Fatalf("got %v", err)
	}
	if _, statErr := os.Stat(path); statErr == nil {
		t.Fatal("registry written for an invalid init")
	}
}

func TestBuildWorkspaceListStatuses(t *testing.T) {
	dir := t.TempDir()
	mkGitDir(t, filepath.Join(dir, "one", "a"))
	mkGitDir(t, filepath.Join(dir, "one", "b"))
	mkGitDir(t, filepath.Join(dir, "one", "c"))
	mkGitDir(t, filepath.Join(dir, "two", "d"))
	mkGitDir(t, filepath.Join(dir, "three", "e"))
	path := writeRegistry(t, dir, "database_url: postgres://u@h/db\nworkspaces:\n"+
		"  - slug: one\n    root: one\n  - slug: two\n    root: two\n  - slug: three\n    root: three\n"+
		"  - slug: four\n    repos:\n      - path: vanished\n      - path: gone-too\n")
	reg, err := workspace.LoadRegistry(path)
	if err != nil {
		t.Fatal(err)
	}
	rows := func(_ context.Context, ws *workspace.Workspace) ([]storage.RepoRecord, error) {
		switch ws.Slug {
		case "one":
			return []storage.RepoRecord{
				{Slug: "a", Path: "/p/a", StorageSchema: "ws_one__a", Status: "active"},
				{Slug: "b", Path: "/p/b", StorageSchema: "ws_one__b", Status: "missing"},
				{Slug: "x", Path: "/p/x", StorageSchema: "ws_one__x", Status: "active"},
				{Slug: "y", Path: "/p/y", StorageSchema: "ws_one__y", Status: "missing"},
			}, nil
		case "two":
			return nil, errNoCatalog
		case "four":
			// Declared explicitly, directories gone: the catalog status
			// shows, not undeclared.
			return []storage.RepoRecord{
				{Slug: "vanished", Path: "/p/vanished", StorageSchema: "ws_four__vanished", Status: "active"},
				{Slug: "gone-too", Path: "/p/gone-too", StorageSchema: "ws_four__gone_too", Status: "missing"},
			}, nil
		}
		return nil, errors.New("connection refused")
	}
	got := buildWorkspaceList(context.Background(), reg, rows)
	status := map[string]string{}
	for _, w := range got.Workspaces {
		for _, m := range w.Members {
			status[w.Slug+"/"+m.Repo] = m.Status
		}
	}
	want := map[string]string{
		"one/a":         "active",
		"one/b":         "missing",
		"one/c":         "not_synced",
		"one/x":         "undeclared",
		"one/y":         "missing",
		"two/d":         "not_synced",
		"three/e":       "unknown",
		"four/vanished": "active",
		"four/gone-too": "missing",
	}
	if !reflect.DeepEqual(status, want) {
		t.Fatalf("statuses = %v, want %v", status, want)
	}
	if got.Workspaces[0].CatalogSchema != "ws_one" {
		t.Fatalf("catalog schema = %q", got.Workspaces[0].CatalogSchema)
	}
	var order []string
	for _, m := range got.Workspaces[0].Members {
		order = append(order, m.Repo)
	}
	if !sort.StringsAreSorted(order) {
		t.Fatalf("members not sorted: %v", order)
	}
}

func jsonKeys(t *testing.T, v any) []string {
	t.Helper()
	m, ok := v.(map[string]any)
	if !ok {
		t.Fatalf("not an object: %v", v)
	}
	var keys []string
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func TestWorkspaceListJSONKeys(t *testing.T) {
	dir := t.TempDir()
	mkGitDir(t, filepath.Join(dir, "src", "a"))
	path := writeRegistry(t, dir, "database_url: postgres://u@127.0.0.1:1/db?connect_timeout=2\nworkspaces:\n  - slug: w\n    root: src\n")
	t.Setenv("PROJECTLENS_DATABASE_URL", "")

	root := newRootCmd()
	var out, errb bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errb)
	root.SetArgs([]string{"--registry", path, "workspace", "list", "--json"})
	if err := root.Execute(); err != nil {
		t.Fatalf("list: %v (stderr %s)", err, errb.String())
	}
	var doc any
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, out.String())
	}
	if k := jsonKeys(t, doc); !reflect.DeepEqual(k, []string{"workspaces"}) {
		t.Fatalf("top keys = %v", k)
	}
	wss := doc.(map[string]any)["workspaces"].([]any)
	if len(wss) != 1 {
		t.Fatalf("workspaces = %v", wss)
	}
	if k := jsonKeys(t, wss[0]); !reflect.DeepEqual(k, []string{"catalog_schema", "members", "slug"}) {
		t.Fatalf("workspace keys = %v", k)
	}
	ms := wss[0].(map[string]any)["members"].([]any)
	if len(ms) != 1 {
		t.Fatalf("members = %v", ms)
	}
	if k := jsonKeys(t, ms[0]); !reflect.DeepEqual(k, []string{"path", "repo", "status", "storage_schema"}) {
		t.Fatalf("member keys = %v", k)
	}
	if s := ms[0].(map[string]any)["storage_schema"]; s != "ws_w__a" {
		t.Fatalf("storage_schema = %v", s)
	}
}

func TestSyncReportJSONHasEmptyArrays(t *testing.T) {
	var buf bytes.Buffer
	if err := writeSyncJSON(&buf, &workspace.SyncReport{Workspace: "w", Unchanged: []string{"a"}}); err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(buf.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	if k := jsonKeys(t, any(doc)); !reflect.DeepEqual(k, []string{"added", "missing", "reactivated", "unchanged", "workspace"}) {
		t.Fatalf("keys = %v", k)
	}
	for _, k := range []string{"added", "missing", "reactivated"} {
		if arr, ok := doc[k].([]any); !ok || len(arr) != 0 {
			t.Fatalf("%s = %#v, want []", k, doc[k])
		}
	}
}

func TestRegistryURLWritable(t *testing.T) {
	cases := map[string]bool{
		"postgres://u@h/db":                      true,
		"postgres://h/db":                        true,
		"postgres://u:secret@h/db":               false,
		"postgres://u:@h/db":                     true, // empty password
		composeDatabaseURL:                       true, // the shipped local dev credential
		"postgres://projectlens:other@h:1/x":     false,
		"host=h user=u password=secret dbname=x": false,
	}
	for u, want := range cases {
		if got := registryURLWritable(u); got != want {
			t.Errorf("registryURLWritable(%q) = %v, want %v", u, got, want)
		}
	}
}

func runInit(t *testing.T, dbURL string) (path, stdout string) {
	t.Helper()
	t.Setenv("PROJECTLENS_DATABASE_URL", "")
	t.Setenv("PROJECTLENS_REGISTRY", "")
	dir := t.TempDir()
	mkGitDir(t, filepath.Join(dir, "src", "a"))
	path = filepath.Join(dir, "configs", "workspaces.yaml")
	root := newRootCmd()
	var out, errb bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errb)
	root.SetArgs([]string{"--registry", path, "--db", dbURL, "workspace", "init", "w", "--root", filepath.Join(dir, "src")})
	_ = root.Execute() // the migrate step fails: nothing listens on port 1
	return path, out.String() + errb.String()
}

func TestWorkspaceInitOmitsURLWithPassword(t *testing.T) {
	path, out := runInit(t, "postgres://u:secret@127.0.0.1:1/x?connect_timeout=1")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "database_url") || strings.Contains(string(data), "secret") {
		t.Fatalf("password URL written to the registry:\n%s", data)
	}
	if !strings.Contains(out, "database_url not written (it contains a password); set PROJECTLENS_DATABASE_URL, e.g. from your OS keyring") {
		t.Fatalf("missing notice:\n%s", out)
	}
	if _, err := workspace.LoadRegistry(path); err != nil {
		t.Fatalf("registry without database_url does not load: %v", err)
	}
}

func TestWorkspaceInitWritesPasswordlessURL(t *testing.T) {
	path, out := runInit(t, "postgres://u@127.0.0.1:1/x?connect_timeout=1")
	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), "database_url: postgres://u@127.0.0.1:1/x?connect_timeout=1") {
		t.Fatalf("database_url not written:\n%s", data)
	}
	if strings.Contains(out, "not written") {
		t.Fatalf("unexpected notice:\n%s", out)
	}
}

func TestStatusWithoutDatabaseURLNamesSources(t *testing.T) {
	t.Setenv("PROJECTLENS_DATABASE_URL", "")
	dir := t.TempDir()
	mkGitDir(t, filepath.Join(dir, "src", "a"))
	path := writeRegistry(t, dir, "workspaces:\n  - slug: w\n    root: src\n")
	err := executeRoot(t, "--registry", path, "status")
	if err == nil || !errors.Is(err, workspace.ErrNoDatabaseURL) {
		t.Fatalf("want ErrNoDatabaseURL, got %v", err)
	}
	for _, s := range []string{"--db", "PROJECTLENS_DATABASE_URL", "database_url"} {
		if !strings.Contains(err.Error(), s) {
			t.Fatalf("error %q does not name %s", err, s)
		}
	}
}

func TestCensusSkipsMemberWithMissingPath(t *testing.T) {
	dir := t.TempDir()
	a := mkGitDir(t, filepath.Join(dir, "a"))
	b := mkGitDir(t, filepath.Join(dir, "b"))
	path := writeRegistry(t, dir, "workspaces:\n  - slug: w\n    repos:\n      - path: "+a+"\n      - path: "+b+"\n")
	if err := os.RemoveAll(b); err != nil {
		t.Fatal(err)
	}
	root := newRootCmd()
	var out, errb bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errb)
	root.SetArgs([]string{"--registry", path, "census"})
	if err := root.Execute(); err != nil {
		t.Fatalf("census: %v", err)
	}
	if !strings.Contains(out.String(), "repo: a") {
		t.Fatalf("no census for a:\n%s", out.String())
	}
	if !strings.Contains(errb.String(), "b: skipped (") {
		t.Fatalf("no warning line for b; stderr:\n%s", errb.String())
	}
}
