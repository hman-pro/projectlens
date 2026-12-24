//go:build integration

package mcpserver

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/hman-pro/projectlens/internal/indexer"
	"github.com/hman-pro/projectlens/internal/testdb"
)

// index_status gives model_tables per member, without a data declaration
// too (spec 013 US5): counts for a Django member, zeros for a current member
// with no model, null for one whose facts are missing.
func TestIntegration_IndexStatusModelTables(t *testing.T) {
	dbs := djangoMembers(t, false)
	plain := t.TempDir()
	if err := os.WriteFile(filepath.Join(plain, "util.py"), []byte("def add(a, b):\n    return a + b\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dbs["plain"] = testdb.Scratch(t, "mt_plain")
	indexDataRepo(t, dbs["plain"], copyFixtureRepo(t, plain), indexer.Options{})
	if _, err := dbs["billing-svc"].Pool.Exec(context.Background(), `DELETE FROM model_tables_meta`); err != nil {
		t.Fatal(err)
	}
	w := dataWorkspace(dbs, "billing-svc", "plain", "shop-svc")

	res := wsRaw(t, w, "", "index_status", nil)
	raw, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	var p struct {
		Members []map[string]json.RawMessage `json:"members"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, m := range p.Members {
		var repo string
		_ = json.Unmarshal(m["repo"], &repo)
		v, ok := m["model_tables"]
		if !ok {
			v = json.RawMessage("absent")
		}
		got[repo] = string(v)
		t.Logf("%s: model_tables = %s", repo, v)
	}
	if got["billing-svc"] != "null" {
		t.Errorf("billing-svc = %s, want null", got["billing-svc"])
	}
	if want := `{"tables":0,"models_without_table":0,"accesses":0,"unattached":{}}`; got["plain"] != want {
		t.Errorf("plain = %s, want %s", got["plain"], want)
	}
	var shop struct {
		Tables, Accesses int
		Unattached       map[string]int
	}
	if err := json.Unmarshal([]byte(got["shop-svc"]), &shop); err != nil {
		t.Fatalf("shop-svc = %s: %v", got["shop-svc"], err)
	}
	var tables, edges int
	for _, q := range []struct {
		dst *int
		sql string
	}{
		{&tables, `SELECT count(*) FROM datastore_tables WHERE origin = 'model'`},
		{&edges, `SELECT count(*) FROM edges WHERE provenance = 'orm'`},
	} {
		if err := dbs["shop-svc"].Pool.QueryRow(context.Background(), q.sql).Scan(q.dst); err != nil {
			t.Fatal(err)
		}
	}
	if tables == 0 || shop.Tables != tables || shop.Accesses != edges || shop.Unattached == nil {
		t.Errorf("shop-svc = %s, stored %d tables and %d edges", got["shop-svc"], tables, edges)
	}
	t.Logf("text:\n%s", resultText(res))
}
