//go:build integration

package indexer

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/hman-pro/projectlens/internal/classifier"
	"github.com/hman-pro/projectlens/internal/storage"
	"github.com/hman-pro/projectlens/internal/testdb"
)

// outboundRows renders every outbound call as
// "<caller scip or file:path>|<name>|<line>|<mode>|<targets>|<local_candidates>".
func outboundRows(t *testing.T, db *storage.DB) []string {
	t.Helper()
	return queryStrings(t, db, `
		SELECT concat_ws('|',
		       CASE o.source_type WHEN 'symbol' THEN s.scip_symbol ELSE 'file:' || f.path END,
		       o.name, o.line::text, o.mode, array_to_string(o.targets, ','), o.local_candidates::text)
		FROM outbound_calls o
		LEFT JOIN symbols s ON o.source_type = 'symbol' AND s.id = o.source_id
		LEFT JOIN files f ON o.source_type = 'file' AND f.id = o.source_id`)
}

func reexportRows(t *testing.T, db *storage.DB) []string {
	t.Helper()
	return queryStrings(t, db, `
		SELECT concat_ws('|', module, name, target_module, target_name, file_path, line::text)
		FROM python_reexports`)
}

func hasPrefixed(rows []string, prefix string) bool {
	for _, r := range rows {
		if strings.HasPrefix(r, prefix) {
			return true
		}
	}
	return false
}

// TestIndexer_OutboundCalls is T008: indexing orders-svc with the workspace
// declaration stores its outbound calls (none from the excluded vendored
// copy), marks the vendored definitions data_excluded and records the line of
// calls edges (T007); a run without a declaration clears them again.
func TestIndexer_OutboundCalls(t *testing.T) {
	db := testdb.Scratch(t, "ix_outbound")
	repo := dataMemberRepo(t, "orders-svc")
	runIndexerWith(t, db, repo, true, Options{Data: dataDeclaration(t)})

	const mod = "python . orders_svc.consumers . "
	rows := outboundRows(t, db)
	for _, want := range []string{
		// Way 1: an imported function.
		mod + "email_lookup().|find_user_by_email|18|qualified|shop_lib.db:|0",
		// Way 3: a method on a constructor-built local.
		mod + "store_user().|save_user|34|qualified|shop_lib.db:MainDb|0",
	} {
		if !hasPrefixed(rows, want) {
			t.Errorf("outbound rows lack %q; got:\n%s", want, strings.Join(rows, "\n"))
		}
	}
	if n := count(t, db, `SELECT count(*) FROM outbound_calls o
		JOIN symbols s ON o.source_type = 'symbol' AND s.id = o.source_id
		JOIN files f ON f.id = s.file_id WHERE f.path LIKE '%vendored%'`); n != 0 {
		t.Errorf("vendored copy contributes %d outbound rows", n)
	}
	if n := count(t, db, `SELECT count(*) FROM symbols s JOIN files f ON f.id = s.file_id
		WHERE f.path LIKE '%vendored%' AND NOT s.data_excluded`); n != 0 {
		t.Errorf("%d vendored symbols are not data_excluded", n)
	}
	if n := count(t, db, `SELECT count(*) FROM symbols s JOIN files f ON f.id = s.file_id
		WHERE f.path LIKE '%vendored%'`); n == 0 {
		t.Error("setup: no vendored symbols indexed")
	}
	if n := count(t, db, `SELECT count(*) FROM python_reexports WHERE file_path LIKE '%vendored%'`); n != 0 {
		t.Errorf("vendored copy contributes %d re-exports", n)
	}

	// T007: calls edges carry the first call line.
	if n := count(t, db, `SELECT count(*) FROM edges WHERE provenance = 'syntax' AND edge_type = 'calls'
		AND (properties->>'line')::int > 0`); n == 0 {
		t.Error("no syntax calls edge has a line property")
	}
	if n := count(t, db, `SELECT count(*) FROM edges WHERE provenance = 'syntax' AND edge_type = 'calls'
		AND properties->>'line' IS NULL`); n != 0 {
		t.Errorf("%d syntax calls edges have no line", n)
	}

	m := codeRunMetrics(t, db)["data"].(map[string]any)
	if got := int(m["outbound_calls"].(float64)); got != len(rows) {
		t.Errorf("metrics.data.outbound_calls = %d, want %d stored", got, len(rows))
	}
	if got := int(m["reexports"].(float64)); got != count(t, db, `SELECT count(*) FROM python_reexports`) {
		t.Errorf("metrics.data.reexports = %d", got)
	}

	// The no-op path (no file changed) writes the outbound calls too: after
	// an upgrade that adds the empty tables, it stores the first rows.
	if _, err := db.Pool.Exec(context.Background(), `DELETE FROM outbound_calls`); err != nil {
		t.Fatal(err)
	}
	stats, err := New(db, nil, nil, repo, classifier.DefaultConfig(), Options{Data: dataDeclaration(t)}).Run(context.Background(), false)
	if err != nil || stats.FilesProcessed != 0 {
		t.Fatalf("setup: second run = %+v, %v; want the no-op path", stats, err)
	}
	if again := outboundRows(t, db); !reflect.DeepEqual(again, rows) {
		t.Errorf("no-op run stored %d outbound rows, want the %d of the full run", len(again), len(rows))
	}

	// No declaration: everything is cleared, the excluded flags too. The
	// re-exports stay, since dispatch reads them in every workspace (spec 012).
	runIndexerWith(t, db, repo, true, Options{})
	for _, q := range []string{
		`SELECT count(*) FROM outbound_calls`,
		`SELECT count(*) FROM symbols WHERE data_excluded`,
	} {
		if n := count(t, db, q); n != 0 {
			t.Errorf("without a declaration %s = %d, want 0", q, n)
		}
	}
}

// TestIndexer_Reexports: shop-lib's package re-exports are stored with their
// file, and a run with no change (the no-op path) keeps them.
func TestIndexer_Reexports(t *testing.T) {
	db := testdb.Scratch(t, "ix_reexports")
	repo := dataMemberRepo(t, "shop-lib")
	opts := Options{Data: dataDeclaration(t)}
	runIndexerWith(t, db, repo, true, opts)
	want := "shop_lib|MainDb|shop_lib.db|MainDb|src/shop_lib/__init__.py|"
	if rows := reexportRows(t, db); !hasPrefixed(rows, want) {
		t.Errorf("re-exports lack %q; got:\n%s", want, strings.Join(rows, "\n"))
	}
	runIndexerWith(t, db, repo, false, opts)
	if !hasPrefixed(reexportRows(t, db), want) {
		t.Error("re-export lost on the no-op run")
	}
}
