//go:build integration

package indexer

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hman-pro/projectlens/internal/classifier"
	"github.com/hman-pro/projectlens/internal/httpeval"
	"github.com/hman-pro/projectlens/internal/storage"
	"github.com/hman-pro/projectlens/internal/testdb"
)

func httpMemberRepo(t *testing.T) string {
	t.Helper()
	src, err := filepath.Abs("../../testdata/http-workspace/storefront")
	if err != nil {
		t.Fatal(err)
	}
	dst := t.TempDir()
	copyTree(t, src, dst)
	runGit(t, dst, "init", "-q", "-b", "main")
	commitAll(t, dst, "fixture")
	return dst
}

func headSHA(t *testing.T, repo string) string {
	t.Helper()
	sha, err := gitOutput(repo, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	return sha
}

func httpMeta(t *testing.T, db *storage.DB) (storage.HTTPFactsMeta, bool) {
	t.Helper()
	m, ok, err := db.HTTPFactsMeta(context.Background())
	if err != nil {
		t.Fatalf("HTTPFactsMeta: %v", err)
	}
	return m, ok
}

func stageRuns(t *testing.T, db *storage.DB, stage, status string) int {
	t.Helper()
	return count(t, db, `SELECT count(*) FROM index_runs WHERE stage = $1 AND status = $2`, stage, status)
}

// TestHTTPFacts_StoredByCodeRun: indexing a member stores its facts at HEAD
// with the current extractor version and records a completed http_facts run.
func TestHTTPFacts_StoredByCodeRun(t *testing.T) {
	db := testdb.Scratch(t, "ix_httpfacts")
	repo := httpMemberRepo(t)
	runIndexer(t, db, repo, true)

	m, ok := httpMeta(t, db)
	if !ok {
		t.Fatal("no http facts meta after the code run")
	}
	if m.CommitSHA != headSHA(t, repo) || m.ExtractorVersion != httpeval.FactsVersion() {
		t.Errorf("meta = %s / %s", m.CommitSHA, m.ExtractorVersion)
	}
	for _, tbl := range []string{"http_calls", "http_config_values"} {
		if count(t, db, `SELECT count(*) FROM `+tbl) == 0 {
			t.Errorf("%s is empty", tbl)
		}
	}
	if stageRuns(t, db, "http_facts", "completed") != 1 {
		t.Error("want one completed http_facts stage run")
	}
}

// TestHTTPFacts_NoOpRun: an up-to-date run leaves present facts alone; a
// member without a meta row (indexed before the feature) is filled.
func TestHTTPFacts_NoOpRun(t *testing.T) {
	db := testdb.Scratch(t, "ix_httpfacts_noop")
	repo := httpMemberRepo(t)
	runIndexer(t, db, repo, true)
	first, _ := httpMeta(t, db)

	runIndexer(t, db, repo, false)
	second, _ := httpMeta(t, db)
	if !second.ExtractedAt.Equal(first.ExtractedAt) {
		t.Error("no-op run rewrote the facts")
	}

	if _, err := db.Pool.Exec(context.Background(), `DELETE FROM http_facts_meta`); err != nil {
		t.Fatal(err)
	}
	runIndexer(t, db, repo, false)
	if _, ok := httpMeta(t, db); !ok {
		t.Error("no-op run did not fill the missing facts")
	}
}

// TestHTTPFacts_FailureKeepsPrevious: a failing facts step never fails the
// code run, keeps the previous facts and records a failed stage run.
func TestHTTPFacts_FailureKeepsPrevious(t *testing.T) {
	db := testdb.Scratch(t, "ix_httpfacts_fail")
	repo := httpMemberRepo(t)
	runIndexer(t, db, repo, true)
	first, _ := httpMeta(t, db)

	writeFile(t, filepath.Join(repo, "shop", "extra.py"), "def extra():\n    return 1\n")
	commitAll(t, repo, "second")

	idx := New(db, nil, nil, repo, classifier.DefaultConfig(), Options{})
	idx.httpFactsLoad = func(context.Context, []httpeval.MemberSource, *httpeval.Redactor) (*httpeval.Corpus, error) {
		return nil, errors.New("injected")
	}
	if _, err := idx.Run(context.Background(), false); err != nil {
		t.Fatalf("code run failed with the facts step: %v", err)
	}
	after, _ := httpMeta(t, db)
	if after.CommitSHA != first.CommitSHA || !after.ExtractedAt.Equal(first.ExtractedAt) {
		t.Error("facts changed despite the failed step")
	}
	if stageRuns(t, db, "http_facts", "failed") != 1 {
		t.Error("want one failed http_facts stage run")
	}
}

// TestHTTPFacts_UntrackedConfigIgnored is T028: only tracked config files
// are read.
func TestHTTPFacts_UntrackedConfigIgnored(t *testing.T) {
	db := testdb.Scratch(t, "ix_httpfacts_untracked")
	repo := httpMemberRepo(t)
	if err := os.WriteFile(filepath.Join(repo, "untracked.yaml"), []byte("billing_url: https://secret-host.example/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runIndexer(t, db, repo, true)

	if n := count(t, db, `SELECT count(*) FROM http_config_values WHERE value LIKE '%secret-host%'`); n != 0 {
		t.Errorf("untracked config reached storage (%d rows)", n)
	}
	if n := count(t, db, `SELECT count(*) FROM http_config_values WHERE value LIKE '%billing-api%'`); n == 0 {
		t.Error("tracked config value missing")
	}
}

// TestHTTPFacts_MemberWithoutSources: a member with no Go, C# or Python file
// still gets a facts row (empty, at HEAD) and its tracked config values.
func TestHTTPFacts_MemberWithoutSources(t *testing.T) {
	db := testdb.Scratch(t, "ix_httpfacts_nosrc")
	repo := tempRepo(t, map[string]string{
		"README.md":   "# docs only\n",
		"config.yaml": "services:\n  billing:\n    base_url: http://billing-api:5000/api\n",
	})
	runIndexer(t, db, repo, true)

	m, ok := httpMeta(t, db)
	if !ok || m.CommitSHA != headSHA(t, repo) || m.ExtractorVersion != httpeval.FactsVersion() {
		t.Fatalf("meta = %+v ok=%v", m, ok)
	}
	if n := count(t, db, `SELECT count(*) FROM http_endpoints`) + count(t, db, `SELECT count(*) FROM http_calls`); n != 0 {
		t.Errorf("%d endpoint/call rows for a member without sources", n)
	}
	if count(t, db, `SELECT count(*) FROM http_config_values WHERE value LIKE '%billing-api%'`) == 0 {
		t.Error("tracked config value missing")
	}
}

// TestHTTPFacts_StoresEndpoints: a member that serves routes has endpoint rows.
func TestHTTPFacts_StoresEndpoints(t *testing.T) {
	db := testdb.Scratch(t, "ix_httpfacts_ep")
	src, err := filepath.Abs("../../testdata/http-workspace/catalog-api")
	if err != nil {
		t.Fatal(err)
	}
	repo := t.TempDir()
	copyTree(t, src, repo)
	runGit(t, repo, "init", "-q", "-b", "main")
	commitAll(t, repo, "fixture")
	runIndexer(t, db, repo, true)
	if count(t, db, `SELECT count(*) FROM http_endpoints`) == 0 {
		t.Error("no endpoint rows for catalog-api")
	}
}

// TestHTTPFacts_ConfigOnlyCommit: a commit that changes only tracked config
// is a no-op for the code stage, but the facts move to HEAD with the new
// config value.
func TestHTTPFacts_ConfigOnlyCommit(t *testing.T) {
	db := testdb.Scratch(t, "ix_httpfacts_cfgonly")
	repo := httpMemberRepo(t)
	runIndexer(t, db, repo, true)

	cfg := filepath.Join(repo, "config.yaml")
	raw, err := os.ReadFile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, cfg, strings.Replace(string(raw), "billing-api:5000", "billing-v2:5000", 1))
	commitAll(t, repo, "config only")

	runIndexer(t, db, repo, false)
	m, ok := httpMeta(t, db)
	if !ok || m.CommitSHA != headSHA(t, repo) {
		t.Fatalf("facts commit = %q, want HEAD %q", m.CommitSHA, headSHA(t, repo))
	}
	if count(t, db, `SELECT count(*) FROM http_config_values WHERE value LIKE '%billing-v2%'`) == 0 {
		t.Error("changed config value not stored")
	}
	if n := count(t, db, `SELECT count(*) FROM http_config_values WHERE value LIKE '%billing-api%'`); n != 0 {
		t.Errorf("stale config value kept (%d rows)", n)
	}
}

// TestHTTPFacts_ExtractorVersionChange: with an unchanged HEAD, facts from an
// older extractor are re-extracted on a no-op run.
func TestHTTPFacts_ExtractorVersionChange(t *testing.T) {
	db := testdb.Scratch(t, "ix_httpfacts_ver")
	repo := httpMemberRepo(t)
	runIndexer(t, db, repo, true)
	if _, err := db.Pool.Exec(context.Background(), `UPDATE http_facts_meta SET extractor_version = 'old'`); err != nil {
		t.Fatal(err)
	}

	runIndexer(t, db, repo, false)
	m, _ := httpMeta(t, db)
	if m.ExtractorVersion != httpeval.FactsVersion() {
		t.Errorf("extractor version = %q, want %q", m.ExtractorVersion, httpeval.FactsVersion())
	}
	if n := stageRuns(t, db, "http_facts", "completed"); n != 2 {
		t.Errorf("completed http_facts runs = %d, want 2", n)
	}
}

// TestHTTPFacts_UpToDateNotReextracted: unchanged HEAD and current extractor
// version run no new facts stage.
func TestHTTPFacts_UpToDateNotReextracted(t *testing.T) {
	db := testdb.Scratch(t, "ix_httpfacts_uptodate")
	repo := httpMemberRepo(t)
	runIndexer(t, db, repo, true)
	runIndexer(t, db, repo, false)
	if n := count(t, db, `SELECT count(*) FROM index_runs WHERE stage = 'http_facts'`); n != 1 {
		t.Errorf("http_facts runs = %d, want 1", n)
	}
}

// TestHTTPFacts_WrapperCalledThroughInterface is spec 012 US4 scenario 1: a
// wrapper called only through its interface keeps its caller, although the
// stored edge now names the interface method. The sites are those lens
// eval-http reads too (storage.CallSitesInto).
func TestHTTPFacts_WrapperCalledThroughInterface(t *testing.T) {
	db := testdb.Scratch(t, "ix_httpfacts_iface")
	repo := t.TempDir()
	writeFile(t, filepath.Join(repo, "Api.csproj"), "<Project/>")
	writeFile(t, filepath.Join(repo, "Api.cs"), `using System.Net.Http;
namespace Shop;
public interface IApi { void Fetch(string path); }
public class Api : IApi
{
    private readonly HttpClient http = new HttpClient();
    public void Fetch(string path) { http.GetAsync("http://orders:80" + path); }
}
public class Page
{
    private readonly IApi api;
    public void Show() { api.Fetch("/api/orders"); }
}
`)
	runGit(t, repo, "init", "-q", "-b", "main")
	commitAll(t, repo, "fixture")
	runIndexer(t, db, repo, true)

	if n := count(t, db, `SELECT count(*) FROM edges e JOIN symbols s ON s.id = e.source_id JOIN symbols d ON d.id = e.target_id
		WHERE e.edge_type = 'calls' AND s.name = 'Show' AND d.receiver = 'Api'`); n != 0 {
		t.Fatalf("setup: %d edges to the implementation, want none", n)
	}
	var wrapper int64
	if err := db.Pool.QueryRow(context.Background(), `SELECT id FROM symbols WHERE name = 'Fetch' AND receiver = 'Api'`).Scan(&wrapper); err != nil {
		t.Fatal(err)
	}
	sites, err := db.CallSitesInto(context.Background(), []int64{wrapper})
	if err != nil || len(sites) != 1 || sites[0].Other.Name != "Show" {
		t.Errorf("call sites of the wrapper = %+v, %v", sites, err)
	}
	if n := count(t, db, `SELECT count(*) FROM http_calls WHERE file_path = 'Api.cs' AND line = 12`); n != 1 {
		t.Errorf("stored HTTP callers at the wrapper's call = %d, want 1", n)
	}
}
