//go:build integration

package mcpserver

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"math"
	mrand "math/rand/v2"
	"os"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/hman-pro/projectlens/internal/storage"
	"github.com/hman-pro/projectlens/migrations"
)

// Perf workspace shape (SC-008, research R19): 20 members of 500 files with
// 4 symbols each, every symbol chunked and embedded.
const (
	perfMembers        = 20
	perfFilesPerMember = 500
	perfSymbolsPerFile = 4
	perfRuns           = 10
	perfFindBudget     = 2 * time.Second
	perfSearchBudget   = 5 * time.Second
)

// randomEmbedder returns a deterministic pseudo-random unit vector per text.
type randomEmbedder struct{}

func (randomEmbedder) EmbedBatch(_ context.Context, texts []string) ([][]float32, error) {
	out := make([][]float32, len(texts))
	for i, text := range texts {
		sum := sha256.Sum256([]byte(text))
		rng := mrand.New(mrand.NewPCG(binary.LittleEndian.Uint64(sum[0:8]), binary.LittleEndian.Uint64(sum[8:16])))
		v := make([]float32, 1024)
		var norm float64
		for j := range v {
			f := rng.NormFloat64()
			v[j] = float32(f)
			norm += f * f
		}
		for j := range v {
			v[j] /= float32(math.Sqrt(norm))
		}
		out[i] = v
	}
	return out, nil
}

// seedPerfMember fills one member schema with files, symbols, chunks and
// random embeddings in set-based INSERT ... SELECT statements (no bind
// parameters beyond a handful, so no parameter limit applies), then records
// a completed code run so the member counts as indexed.
func seedPerfMember(ctx context.Context, db *storage.DB, slug string) error {
	stmts := []string{
		fmt.Sprintf(`INSERT INTO files (path, package_name, checksum, language, line_count, commit_sha)
			SELECT 'pkg' || (i / 25) || '/file' || i || '.go', 'pkg' || (i / 25), md5('%[1]s' || i), 'go', 120, 'sha-%[1]s'
			FROM generate_series(0, %[2]d) AS i`, slug, perfFilesPerMember-1),
		// Names cycle through a small vocabulary with a numeric suffix, so a
		// name lookup such as "Greeter" matches many symbols per member.
		fmt.Sprintf(`INSERT INTO symbols (file_id, name, kind, package_name, signature, doc_comment,
				line_start, line_end, checksum, roles, language, exported)
			SELECT f.id,
			       (ARRAY['Greeter','Handler','Repository','Service','Parser','Loader','Writer','Client'])[1 + (f.id * %[1]d + j) %% 8] || (f.id * %[1]d + j),
			       (ARRAY['func','struct','method','interface'])[1 + j],
			       f.package_name,
			       'func Symbol' || f.id || '_' || j || '(ctx context.Context) error',
			       'Symbol ' || j || ' of ' || f.path || ' greets visitors and handles requests.',
			       10 + j * 20, 25 + j * 20, md5(f.path || j), 1, 'go', true
			FROM files f, generate_series(0, %[2]d) AS j`, perfSymbolsPerFile, perfSymbolsPerFile-1),
		`INSERT INTO chunks (symbol_id, content, token_count, source_type)
			SELECT s.id, s.signature || E'\n' || s.doc_comment, 40, 'code' FROM symbols s`,
		// The subquery references c.id so Postgres draws a fresh vector per row.
		`INSERT INTO embeddings (chunk_id, model_version, embedding)
			SELECT c.id, 'perf', (SELECT array_agg(random() - 0.5) FROM generate_series(1, 1024) WHERE c.id IS NOT NULL)::halfvec(1024)
			FROM chunks c`,
		`ANALYZE`,
	}
	for _, q := range stmts {
		if _, err := db.Pool.Exec(ctx, q); err != nil {
			return fmt.Errorf("%s: seed: %w", slug, err)
		}
	}
	runID, err := db.StartRun(ctx, "sha-"+slug, storage.RunProviders{})
	if err != nil {
		return fmt.Errorf("%s: StartRun: %w", slug, err)
	}
	return db.CompleteRun(ctx, runID, perfFilesPerMember, perfFilesPerMember*perfSymbolsPerFile, 0, nil)
}

// timeTool calls tool perfRuns+1 times; the first (cold) call is reported
// separately from the warm ones.
func timeTool(t *testing.T, w *Workspace, home, tool string, args map[string]any) (cold time.Duration, warm []time.Duration) {
	t.Helper()
	for i := 0; i <= perfRuns; i++ {
		start := time.Now()
		res := wsRaw(t, w, home, tool, args)
		d := time.Since(start)
		if res.IsError {
			t.Fatalf("%s: tool error: %s", tool, resultText(res))
		}
		if i == 0 {
			cold = d
		} else {
			warm = append(warm, d)
		}
	}
	sort.Slice(warm, func(i, j int) bool { return warm[i] < warm[j] })
	return cold, warm
}

// TestWorkspacePerf is SC-008: on 20 members of 500 files, an all-members
// name lookup answers under 2 s and a semantic search under 5 s. Seeding
// takes a while, so it runs only with PROJECTLENS_PERF=1 (not in CI).
func TestWorkspacePerf(t *testing.T) {
	if os.Getenv("PROJECTLENS_PERF") != "1" {
		t.Skip("set PROJECTLENS_PERF=1 to run the SC-008 performance check")
	}
	url := os.Getenv("PROJECTLENS_DATABASE_URL")
	if url == "" {
		t.Skip("PROJECTLENS_DATABASE_URL not set")
	}
	ctx := context.Background()
	root, err := storage.ConnectRoot(ctx, url)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer root.Close()

	b := make([]byte, 4)
	_, _ = rand.Read(b)
	prefix := "ws_p" + hex.EncodeToString(b)
	// Registered before any schema exists, so a Fatal during migrate or seed
	// still drops every schema created so far. The drops run first, then
	// the catalog and member pools close (root closes last).
	schemas := []string{prefix}
	var pools []*storage.DB
	defer func() {
		for _, s := range schemas {
			_, _ = root.Pool.Exec(context.Background(), "DROP SCHEMA IF EXISTS "+storage.QuoteSchema(s)+" CASCADE")
		}
		for _, p := range pools {
			p.Close()
		}
	}()
	if err := root.MigrateCatalog(ctx, migrations.FS, prefix); err != nil {
		t.Fatalf("migrate catalog: %v", err)
	}
	catalog, err := storage.ConnectScoped(ctx, url, prefix, storage.PoolOptions{MaxConns: 2})
	if err != nil {
		t.Fatal(err)
	}
	pools = append(pools, catalog)

	parts := make([]MemberParts, 0, perfMembers)
	dbs := make([]*storage.DB, 0, perfMembers)
	for i := 0; i < perfMembers; i++ {
		slug := fmt.Sprintf("m%02d", i)
		schema := prefix + "__" + slug
		schemas = append(schemas, schema)
		if err := root.MigrateInSchema(ctx, migrations.FS, schema); err != nil {
			t.Fatalf("migrate %s: %v", schema, err)
		}
		db, err := storage.ConnectScoped(ctx, url, schema, storage.PoolOptions{MaxConns: 2})
		if err != nil {
			t.Fatal(err)
		}
		pools = append(pools, db)
		dbs = append(dbs, db)
		if _, err := catalog.UpsertRepoSeen(ctx, slug, "/perf/"+slug, schema); err != nil {
			t.Fatal(err)
		}
		parts = append(parts, MemberParts{Slug: slug, StorageSchema: schema, DB: db})
	}
	seedStart := time.Now()
	errs := make(chan error, perfMembers)
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for i, db := range dbs {
		wg.Add(1)
		go func(slug string, db *storage.DB) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			errs <- seedPerfMember(ctx, db, slug)
		}(parts[i].Slug, db)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("seeded %d members × %d files × %d symbols (chunks and embeddings each) in %s",
		perfMembers, perfFilesPerMember, perfSymbolsPerFile, time.Since(seedStart).Round(time.Millisecond))

	w := NewWorkspaceFromParts("perf", catalog, parts, randomEmbedder{})

	fs, _ := wsCall[FindSymbolPayload](t, w, "m00", "find_symbol", map[string]any{"name": "Greeter", "repo": "*"})
	if fs.Scope == nil || len(fs.Scope.Members) != perfMembers || len(fs.Scope.Skipped) != 0 || len(fs.Hits) == 0 {
		t.Fatalf("find_symbol repo=* scope = %+v, %d hits; want all %d members and hits", fs.Scope, len(fs.Hits), perfMembers)
	}
	sc, _ := wsCall[SearchCodePayload](t, w, "m00", "search_code", map[string]any{"query": "how are visitors greeted when a request arrives", "repo": "*"})
	if sc.Scope == nil || len(sc.Scope.Members) != perfMembers || len(sc.Scope.Skipped) != 0 || len(sc.Hits) == 0 || sc.Degradation.Degraded {
		t.Fatalf("search_code repo=* = scope %+v, %d hits, degradation %+v; want all %d members, hits, no degradation",
			sc.Scope, len(sc.Hits), sc.Degradation, perfMembers)
	}
	t.Logf("search_code query_type=%s hits=%d", sc.QueryType, len(sc.Hits))

	for _, c := range []struct {
		tool   string
		args   map[string]any
		budget time.Duration
	}{
		{"find_symbol", map[string]any{"name": "Greeter", "repo": "*"}, perfFindBudget},
		{"search_code", map[string]any{"query": "parse the incoming request and load the handler", "repo": "*"}, perfSearchBudget},
	} {
		cold, warm := timeTool(t, w, "m00", c.tool, c.args)
		p50, maxWarm := warm[len(warm)/2], warm[len(warm)-1]
		t.Logf("%s repo=*: first %s, warm p50 %s, warm max %s over %d runs (budget %s)",
			c.tool, cold.Round(time.Microsecond), p50.Round(time.Microsecond), maxWarm.Round(time.Microsecond), len(warm), c.budget)
		if cold >= c.budget || maxWarm >= c.budget {
			t.Errorf("%s repo=*: first %s, warm max %s; want both under %s (SC-008)", c.tool, cold, maxWarm, c.budget)
		}
	}
}
