//go:build integration

package mcpserver

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/mcp"

	"github.com/hman-pro/projectlens/internal/storage"
	"github.com/hman-pro/projectlens/migrations"
)

// TestIntegration_SaveKnowledgeConcurrentSmallPools runs parallel saves,
// identical and distinct, against pools capped at two connections (the
// member cap lens-mcp uses), for both repo and workspace scope. Each save is
// one transaction on one connection, so none waits for a second connection
// while holding the first: all finish quickly, and the identical pair dedups
// to one entry.
func TestIntegration_SaveKnowledgeConcurrentSmallPools(t *testing.T) {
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
	prefix := "ws_kc" + hex.EncodeToString(b)
	schemas := []string{prefix}
	if err := root.MigrateCatalog(ctx, migrations.FS, prefix); err != nil {
		t.Fatalf("migrate catalog: %v", err)
	}
	catalog, err := storage.ConnectScoped(ctx, url, prefix, storage.PoolOptions{MaxConns: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer catalog.Close()
	dbs := map[string]*storage.DB{}
	for _, slug := range []string{"alpha", "beta"} {
		s := prefix + "__" + slug
		schemas = append(schemas, s)
		if err := root.MigrateInSchema(ctx, migrations.FS, s); err != nil {
			t.Fatalf("migrate %s: %v", s, err)
		}
		db, err := storage.ConnectScoped(ctx, url, s, storage.PoolOptions{MaxConns: 2})
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		dbs[slug] = db
	}
	// Registered after the pool Close defers, so the drops run first.
	defer func() {
		for _, s := range schemas {
			_, _ = root.Pool.Exec(context.Background(), "DROP SCHEMA IF EXISTS "+storage.QuoteSchema(s)+" CASCADE")
		}
	}()
	seedCharge(t, ctx, dbs["alpha"])
	seedCharge(t, ctx, dbs["beta"])
	for _, slug := range []string{"alpha", "beta"} {
		if _, err := catalog.UpsertRepoSeen(ctx, slug, "/repos/"+slug, prefix+"__"+slug); err != nil {
			t.Fatal(err)
		}
	}
	w := NewWorkspaceFromParts("acme", catalog, []MemberParts{
		{Slug: "alpha", StorageSchema: prefix + "__alpha", DB: dbs["alpha"]},
		{Slug: "beta", StorageSchema: prefix + "__beta", DB: dbs["beta"]},
	}, fixedEmbedder{})

	var save func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error)
	for _, r := range w.toolRegistry("alpha") {
		if r.tool.Name == "save_knowledge" {
			save = r.handler
		}
	}
	if save == nil {
		t.Fatal("no save_knowledge tool")
	}

	for _, sc := range []struct {
		scope string
		db    *storage.DB
	}{{"repo", dbs["alpha"]}, {"workspace", catalog}} {
		t.Run(sc.scope, func(t *testing.T) {
			titles := []string{"same " + sc.scope, "same " + sc.scope, "distinct one " + sc.scope, "distinct two " + sc.scope}
			type outcome struct {
				p   SaveKnowledgePayload
				err string
			}
			outs := make([]outcome, len(titles))
			var wg sync.WaitGroup
			start := time.Now()
			for i, title := range titles {
				wg.Add(1)
				go func() {
					defer wg.Done()
					cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
					defer cancel()
					args := map[string]any{
						"category": "lesson", "title": title, "body": "body of " + title, "scope": sc.scope,
						"anchors": []any{map[string]any{"type": "symbol", "ref": chargeSCIP, "repo": "beta"}},
					}
					if sc.scope == "repo" {
						args["anchors"] = []any{map[string]any{"type": "symbol", "ref": chargeSCIP}}
					}
					res, err := save(cctx, mcp.CallToolRequest{Params: mcp.CallToolParams{Name: "save_knowledge", Arguments: args}})
					switch {
					case err != nil:
						outs[i].err = err.Error()
					case res.IsError:
						outs[i].err = resultText(res)
					default:
						raw, _ := json.Marshal(res.StructuredContent)
						if err := json.Unmarshal(raw, &outs[i].p); err != nil {
							outs[i].err = fmt.Sprintf("decode %s: %v", raw, err)
						}
					}
				}()
			}
			wg.Wait()
			if d := time.Since(start); d > 5*time.Second {
				t.Errorf("four concurrent saves took %v on two-connection pools", d)
			}
			for i, o := range outs {
				if o.err != "" {
					t.Fatalf("save %d (%s): %s", i, titles[i], o.err)
				}
				if o.p.AnchorsResolved != 1 {
					t.Errorf("save %d: anchors resolved = %d, unresolved %v", i, o.p.AnchorsResolved, o.p.AnchorsUnresolved)
				}
			}
			if outs[0].p.ID != outs[1].p.ID || outs[0].p.Deduped == outs[1].p.Deduped {
				t.Errorf("identical pair = %+v / %+v, want one entry, one deduped", outs[0].p, outs[1].p)
			}
			if outs[2].p.ID == outs[3].p.ID || outs[2].p.ID == outs[0].p.ID || outs[2].p.Deduped || outs[3].p.Deduped {
				t.Errorf("distinct saves = %+v / %+v", outs[2].p, outs[3].p)
			}
			var n int
			if err := sc.db.Pool.QueryRow(ctx, `SELECT count(*) FROM knowledge_entries WHERE title = $1`, titles[0]).Scan(&n); err != nil || n != 1 {
				t.Errorf("rows for the identical pair = %d (err %v), want 1", n, err)
			}
		})
	}
}
