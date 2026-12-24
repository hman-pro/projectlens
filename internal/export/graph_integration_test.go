//go:build integration

package export_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/hman-pro/projectlens/internal/export"
	"github.com/hman-pro/projectlens/internal/storage"
	"github.com/hman-pro/projectlens/internal/testdb"
)

// graphFixture is a small graph seeded into a scratch schema: one edge of
// every exported type, plus one calls edge to a symbol that does not exist.
type graphFixture struct {
	edgeTypes    map[string]string // exported edge type -> expected provenance
	danglingEdge export.SkippedEdge
}

// seedGraph seeds two files, three symbols, a datastore table and a
// knowledge entry, joined by one edge of each type in export.AllowedEdgeTypes.
func seedGraph(t *testing.T, db *storage.DB) graphFixture {
	t.Helper()
	ctx := context.Background()
	fileA, err := db.UpsertFile(ctx, &storage.FileRecord{Path: "widget/widget.go", PackageName: "widget", Checksum: "a", Language: "go"})
	if err != nil {
		t.Fatalf("upsert file: %v", err)
	}
	fileB, err := db.UpsertFile(ctx, &storage.FileRecord{Path: "widget/store.go", PackageName: "widget", Checksum: "b", Language: "go"})
	if err != nil {
		t.Fatalf("upsert file: %v", err)
	}
	if err := db.InsertSymbols(ctx, []storage.SymbolRecord{
		{FileID: fileA, Name: "Widget", Kind: "type", PackageName: "widget", LineStart: 1, LineEnd: 3, Checksum: "w", Roles: 1, Exported: true},
		{FileID: fileA, Name: "Run", Kind: "func", PackageName: "widget", LineStart: 5, LineEnd: 7, Checksum: "r", Roles: 1, Exported: true},
		{FileID: fileB, Name: "Save", Kind: "func", PackageName: "widget", LineStart: 1, LineEnd: 4, Checksum: "s", Roles: 1, Exported: true},
	}); err != nil {
		t.Fatalf("insert symbols: %v", err)
	}
	sym := map[string]int64{}
	for _, f := range []int64{fileA, fileB} {
		syms, err := db.GetSymbolsByFileID(ctx, f)
		if err != nil {
			t.Fatalf("symbols of file %d: %v", f, err)
		}
		for _, s := range syms {
			sym[s.Name] = s.ID
		}
	}
	schema := "app"
	if err := db.UpsertDatastoreTable(ctx, &storage.DatastoreTableRecord{Name: "widgets", Engine: "postgres", SchemaName: &schema}); err != nil {
		t.Fatalf("upsert table: %v", err)
	}
	var tableID int64
	if err := db.Pool.QueryRow(ctx, `SELECT id FROM datastore_tables WHERE name = 'widgets'`).Scan(&tableID); err != nil {
		t.Fatalf("lookup table id: %v", err)
	}
	entryID, _, err := db.InsertKnowledgeEntry(ctx, &storage.KnowledgeEntry{
		Category: "convention", Title: "widgets are saved once", Body: "fixture body", Source: "test",
	})
	if err != nil {
		t.Fatalf("insert knowledge: %v", err)
	}

	missing := sym["Save"] + 1000
	edge := func(st string, sid int64, tt string, tid int64, et, prov string) storage.EdgeRecord {
		return storage.EdgeRecord{SourceType: st, SourceID: sid, TargetType: tt, TargetID: tid,
			EdgeType: et, Provenance: prov, ConfidenceClass: "extracted"}
	}
	if err := db.InsertEdges(ctx, []storage.EdgeRecord{
		edge("symbol", sym["Run"], "symbol", sym["Save"], "calls", "callgraph"),
		edge("symbol", sym["Widget"], "symbol", sym["Save"], "implements", "parser"),
		edge("file", fileA, "file", fileB, "imports", "parser"),
		edge("file", fileA, "file", fileB, "co_changes", "history"),
		edge("symbol", sym["Save"], "datastore_table", tableID, "reads_table", "sql_scanner"),
		edge("symbol", sym["Save"], "datastore_table", tableID, "writes_table", "sql_scanner"),
		edge("knowledge", entryID, "table", tableID, "knowledge_about", "knowledge"),
		edge("symbol", sym["Run"], "symbol", missing, "calls", "callgraph"),
	}); err != nil {
		t.Fatalf("insert edges: %v", err)
	}
	// A mapped table and its orm edge (spec 013) are not exported: neither a
	// node, an edge nor a skipped edge.
	if err := db.ReplaceModelTables(ctx, storage.ModelTablesFacts{
		Version: storage.ModelTablesVersion,
		Models:  []storage.MappedModel{{Framework: "django", Model: "shop.models.Order", Table: "shop_orders", NameSource: "explicit", FilePath: "shop/models.py", Line: 1}},
		Edges: []storage.TableEdge{{SourceType: "symbol", SourceID: sym["Save"], Table: "shop_orders", EdgeType: "reads_table",
			ConfidenceClass: "extracted", Confidence: 1}},
	}); err != nil {
		t.Fatalf("replace model tables: %v", err)
	}
	return graphFixture{
		edgeTypes: map[string]string{
			"calls":           "callgraph",
			"implements":      "parser",
			"imports":         "parser",
			"co_changes":      "history",
			"knowledge_about": "knowledge",
			"reads_table":     "sql_scanner",
			"writes_table":    "sql_scanner",
		},
		danglingEdge: export.SkippedEdge{
			Source: fmt.Sprintf("sym:%d", sym["Run"]),
			Target: fmt.Sprintf("sym:%d", missing),
			Type:   "calls",
			Reason: fmt.Sprintf("target endpoint node not emitted (sym:%d)", missing),
		},
	}
}

// TestExportGraph_ClosureInvariant: every exported edge joins two exported
// nodes, and the one edge to a missing symbol lands in diagnostics instead.
func TestExportGraph_ClosureInvariant(t *testing.T) {
	db := testdb.Scratch(t, "export_closure")
	ctx := context.Background()
	fx := seedGraph(t, db)

	var buf bytes.Buffer
	diag, err := export.NewGraphExporter(db, nil).Export(ctx, &buf, export.Options{})
	if err != nil {
		t.Fatalf("export: %v", err)
	}

	var doc struct {
		SchemaVersion string `json:"schema_version"`
		Nodes         []struct {
			ID string `json:"id"`
		} `json:"nodes"`
		Edges []struct {
			Source string `json:"source"`
			Target string `json:"target"`
			Type   string `json:"type"`
		} `json:"edges"`
	}
	if err := json.Unmarshal(buf.Bytes(), &doc); err != nil {
		t.Fatalf("unmarshal: %v\n%s", err, buf.String())
	}
	if doc.SchemaVersion != export.SchemaVersion {
		t.Errorf("schema_version: got %s want %s", doc.SchemaVersion, export.SchemaVersion)
	}

	ids := map[string]struct{}{}
	for _, n := range doc.Nodes {
		ids[n.ID] = struct{}{}
	}
	for _, e := range doc.Edges {
		if _, ok := ids[e.Source]; !ok {
			t.Errorf("edge source %q (type=%s) missing from node set", e.Source, e.Type)
		}
		if _, ok := ids[e.Target]; !ok {
			t.Errorf("edge target %q (type=%s) missing from node set", e.Target, e.Type)
		}
	}
	if len(doc.Edges) != len(fx.edgeTypes) {
		t.Errorf("exported %d edges, want %d", len(doc.Edges), len(fx.edgeTypes))
	}
	if len(diag.SkippedEdges) != 1 || diag.SkippedEdges[0] != fx.danglingEdge {
		t.Errorf("skipped edges = %+v, want [%+v]", diag.SkippedEdges, fx.danglingEdge)
	}
}

func TestExportGraph_EdgeFilter(t *testing.T) {
	db := testdb.Scratch(t, "export_filter")
	ctx := context.Background()
	seedGraph(t, db)

	var buf bytes.Buffer
	if _, err := export.NewGraphExporter(db, nil).Export(ctx, &buf, export.Options{Edges: []string{"calls"}}); err != nil {
		t.Fatalf("export: %v", err)
	}
	var doc struct {
		Edges []struct {
			Type string `json:"type"`
		} `json:"edges"`
	}
	if err := json.Unmarshal(buf.Bytes(), &doc); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(doc.Edges) != 1 {
		t.Errorf("exported %d edges, want the 1 resolvable calls edge", len(doc.Edges))
	}
	for _, e := range doc.Edges {
		if e.Type != "calls" {
			t.Errorf("filter leaked %s", e.Type)
		}
	}
}

// TestExportGraph_EdgeProvenance verifies that v2 edges carry top-level
// provenance + confidence_class fields, with each edge type mapped to its
// producer's provenance.
func TestExportGraph_EdgeProvenance(t *testing.T) {
	db := testdb.Scratch(t, "export_prov")
	ctx := context.Background()
	fx := seedGraph(t, db)

	var buf bytes.Buffer
	if _, err := export.NewGraphExporter(db, nil).Export(ctx, &buf, export.Options{}); err != nil {
		t.Fatalf("export: %v", err)
	}
	var doc struct {
		SchemaVersion string `json:"schema_version"`
		Edges         []struct {
			Source          string `json:"source"`
			Target          string `json:"target"`
			Type            string `json:"type"`
			Provenance      string `json:"provenance"`
			ConfidenceClass string `json:"confidence_class"`
		} `json:"edges"`
	}
	if err := json.Unmarshal(buf.Bytes(), &doc); err != nil {
		t.Fatalf("unmarshal: %v\n%s", err, buf.String())
	}
	if doc.SchemaVersion != "projectlens-graph/v2" {
		t.Errorf("schema_version: got %s want projectlens-graph/v2", doc.SchemaVersion)
	}

	seen := map[string]struct{}{}
	for _, e := range doc.Edges {
		seen[e.Type] = struct{}{}
		if want, ok := fx.edgeTypes[e.Type]; !ok {
			t.Errorf("unexpected edge type %s", e.Type)
		} else if e.Provenance != want {
			t.Errorf("edge type=%s: provenance=%q want %q", e.Type, e.Provenance, want)
		}
		if e.ConfidenceClass != "extracted" {
			t.Errorf("edge type=%s: confidence_class=%q want extracted", e.Type, e.ConfidenceClass)
		}
	}
	if len(seen) != len(fx.edgeTypes) {
		t.Errorf("edge types exported = %v, want all of %v", keysOf(seen), fx.edgeTypes)
	}
}

// TestExportGraph_TableAnchorEdge is a self-contained fixture proving that a
// knowledge anchor of type "table" (save_knowledge stores target_type='table')
// survives export: it must resolve to the same node id as the datastore_table
// node and must NOT land in diagnostics.skipped_edges. This guards the JOIN +
// edgeEndpoint regression where table anchors became unknown:table:<id> and
// were silently dropped.
func TestExportGraph_TableAnchorEdge(t *testing.T) {
	db := testdb.Scratch(t, "export_anchor")
	ctx := context.Background()

	tableName := "widgets"
	schema := "app"
	engine := "postgres"

	if err := db.UpsertDatastoreTable(ctx, &storage.DatastoreTableRecord{
		Name:       tableName,
		Engine:     engine,
		SchemaName: &schema,
	}); err != nil {
		t.Fatalf("upsert table: %v", err)
	}

	entry := &storage.KnowledgeEntry{
		Category: "convention",
		Title:    "export fixture knowledge",
		Body:     "fixture body for table-anchor export test",
		Source:   "test",
	}
	entryID, _, err := db.InsertKnowledgeEntry(ctx, entry)
	if err != nil {
		t.Fatalf("insert knowledge: %v", err)
	}

	res, err := db.InsertKnowledgeAnchors(ctx, entryID, []storage.AnchorRequest{
		{Type: "table", Ref: tableName},
	})
	if err != nil {
		t.Fatalf("insert anchor: %v", err)
	}
	if len(res) != 1 || !res[0].Resolved {
		t.Fatalf("table anchor did not resolve: %+v", res)
	}

	var buf bytes.Buffer
	diag, err := export.NewGraphExporter(db, nil).Export(ctx, &buf, export.Options{})
	if err != nil {
		t.Fatalf("export: %v", err)
	}

	wantTarget := fmt.Sprintf("table:%s:%s.%s", engine, schema, tableName)
	wantSource := fmt.Sprintf("knowledge:%d", entryID)

	var doc struct {
		Nodes []struct {
			ID string `json:"id"`
		} `json:"nodes"`
		Edges []struct {
			Source string `json:"source"`
			Target string `json:"target"`
			Type   string `json:"type"`
		} `json:"edges"`
	}
	if err := json.Unmarshal(buf.Bytes(), &doc); err != nil {
		t.Fatalf("unmarshal: %v\n%s", err, buf.String())
	}

	nodeIDs := map[string]struct{}{}
	for _, n := range doc.Nodes {
		nodeIDs[n.ID] = struct{}{}
	}
	if _, ok := nodeIDs[wantTarget]; !ok {
		t.Fatalf("table node %q missing from export", wantTarget)
	}

	found := false
	for _, e := range doc.Edges {
		if e.Source == wantSource && e.Target == wantTarget && e.Type == "knowledge_about" {
			found = true
		}
	}
	if !found {
		t.Errorf("knowledge_about edge %s -> %s missing from export", wantSource, wantTarget)
	}

	for _, s := range diag.SkippedEdges {
		if s.Source == wantSource && s.Target == wantTarget {
			t.Errorf("table-anchor edge was skipped: %+v", s)
		}
		if strings.HasPrefix(s.Target, "unknown:table:") {
			t.Errorf("table anchor produced unknown endpoint (regression): %+v", s)
		}
	}
}

// TestExportGraph_IncludeEvidence proves the evidence-stripping toggle on a
// self-contained fixture: a knowledge_about edge carrying an "evidence" blob
// in its properties must drop that blob when --include-evidence is off and
// retain it when on, while other properties (source_attr) survive both ways.
func TestExportGraph_IncludeEvidence(t *testing.T) {
	db := testdb.Scratch(t, "export_evidence")
	ctx := context.Background()

	tableName := "widgets"
	schema := "app"
	engine := "postgres"

	if err := db.UpsertDatastoreTable(ctx, &storage.DatastoreTableRecord{
		Name:       tableName,
		Engine:     engine,
		SchemaName: &schema,
	}); err != nil {
		t.Fatalf("upsert table: %v", err)
	}
	entryID, _, err := db.InsertKnowledgeEntry(ctx, &storage.KnowledgeEntry{
		Category: "convention",
		Title:    "evidence fixture",
		Body:     "fixture body",
		Source:   "test",
	})
	if err != nil {
		t.Fatalf("insert knowledge: %v", err)
	}

	var tableID int64
	if err := db.Pool.QueryRow(ctx,
		`SELECT id FROM datastore_tables WHERE name=$1 AND engine=$2`, tableName, engine).Scan(&tableID); err != nil {
		t.Fatalf("lookup table id: %v", err)
	}

	props := []byte(`{"evidence":"sensitive blob","source_attr":"fixture"}`)
	conf := float32(1.0)
	if err := db.InsertEdges(ctx, []storage.EdgeRecord{{
		SourceType:      "knowledge",
		SourceID:        entryID,
		TargetType:      "table",
		TargetID:        tableID,
		EdgeType:        "knowledge_about",
		Properties:      &props,
		Confidence:      &conf,
		Provenance:      "knowledge",
		ConfidenceClass: "extracted",
	}}); err != nil {
		t.Fatalf("insert edge: %v", err)
	}

	wantSource := fmt.Sprintf("knowledge:%d", entryID)
	wantTarget := fmt.Sprintf("table:%s:%s.%s", engine, schema, tableName)

	findEdge := func(includeEvidence bool) map[string]interface{} {
		var buf bytes.Buffer
		if _, err := export.NewGraphExporter(db, nil).Export(ctx, &buf, export.Options{IncludeEvidence: includeEvidence}); err != nil {
			t.Fatalf("export (evidence=%v): %v", includeEvidence, err)
		}
		var doc struct {
			Edges []struct {
				Source     string                 `json:"source"`
				Target     string                 `json:"target"`
				Type       string                 `json:"type"`
				Properties map[string]interface{} `json:"properties"`
			} `json:"edges"`
		}
		if err := json.Unmarshal(buf.Bytes(), &doc); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		for _, e := range doc.Edges {
			if e.Source == wantSource && e.Target == wantTarget && e.Type == "knowledge_about" {
				return e.Properties
			}
		}
		t.Fatalf("knowledge_about edge %s -> %s not found (evidence=%v)", wantSource, wantTarget, includeEvidence)
		return nil
	}

	stripped := findEdge(false)
	if _, ok := stripped["evidence"]; ok {
		t.Errorf("evidence present with --include-evidence off: %v", stripped)
	}
	if stripped["source_attr"] != "fixture" {
		t.Errorf("non-evidence property dropped: %v", stripped)
	}

	kept := findEdge(true)
	if kept["evidence"] != "sensitive blob" {
		t.Errorf("evidence missing with --include-evidence on: %v", kept)
	}
}

func keysOf(m map[string]struct{}) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
