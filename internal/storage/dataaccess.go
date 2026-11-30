package storage

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// DataNode is one code-derived datastore node (datastore_tables, origin 'code').
// Kind is the store kind and lands in the engine column; Member lands in
// catalog_member. A node has either Name set (a literal container name) or
// Catalog/Member set with Name empty.
type DataNode struct {
	Kind, Database, Name, Catalog, Member string
}

// CatalogValue is one catalog member's stored value (data_catalog_values).
type CatalogValue struct {
	Catalog, Member, Value, FilePath string
	Line                             int
}

// DataEdge is one data-access edge from a symbol or file to a node. Node must
// also be passed in the nodes argument of ReplaceDataAccess.
type DataEdge struct {
	SourceType      string // "symbol" | "file"
	SourceID        int64
	Node            DataNode
	EdgeType        string // reads_table | writes_table | references_table
	ConfidenceClass string
	Confidence      float64
	Properties      map[string]any
}

const dataAccessProvenance = "data_access"

// ReplaceDataAccess replaces the code-derived data-access rows in one
// transaction: upsert nodes (ids stay stable across runs), replace catalog
// values, delete the previous data_access edges, insert the new edges, and
// delete code nodes no edge references. Migration rows are never touched.
func (db *DB) ReplaceDataAccess(ctx context.Context, nodes []DataNode, values []CatalogValue, edges []DataEdge) error {
	tx, err := db.Pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: replace data access: begin: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	ids, err := upsertDataNodes(ctx, tx, nodes)
	if err != nil {
		return err
	}
	if err := replaceCatalogValues(ctx, tx, values); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM edges WHERE provenance = $1`, dataAccessProvenance); err != nil {
		return fmt.Errorf("storage: replace data access: delete edges: %w", err)
	}

	records := make([]EdgeRecord, 0, len(edges))
	for _, e := range edges {
		id, ok := ids[e.Node]
		if !ok {
			return fmt.Errorf("storage: replace data access: edge to node %+v that was not passed in nodes", e.Node)
		}
		var props *[]byte
		if len(e.Properties) > 0 {
			b, err := json.Marshal(e.Properties)
			if err != nil {
				return fmt.Errorf("storage: replace data access: marshal properties: %w", err)
			}
			props = &b
		}
		conf := float32(e.Confidence)
		records = append(records, EdgeRecord{
			SourceType: e.SourceType, SourceID: e.SourceID,
			TargetType: "datastore_table", TargetID: id,
			EdgeType: e.EdgeType, Properties: props, Confidence: &conf,
			Provenance: dataAccessProvenance, ConfidenceClass: e.ConfidenceClass,
		})
	}
	if err := insertEdges(ctx, tx, records); err != nil {
		return err
	}

	if _, err := tx.Exec(ctx, `
		DELETE FROM datastore_tables t
		WHERE t.origin = 'code'
		  AND NOT EXISTS (
		      SELECT 1 FROM edges e
		      WHERE e.target_type = 'datastore_table' AND e.target_id = t.id)`); err != nil {
		return fmt.Errorf("storage: replace data access: delete unreferenced nodes: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("storage: replace data access: commit: %w", err)
	}
	return nil
}

// ClearDataAccess removes every code-derived data-access row (edges, code
// nodes, catalog values) and reports whether any existed. SQL scanner edges
// and migration rows are left alone.
func (db *DB) ClearDataAccess(ctx context.Context) (bool, error) {
	tx, err := db.Pool.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("storage: clear data access: begin: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	had := false
	for _, q := range []string{
		`DELETE FROM edges WHERE provenance = 'data_access'`,
		`DELETE FROM datastore_tables WHERE origin = 'code'`,
		`DELETE FROM data_catalog_values`,
	} {
		tag, err := tx.Exec(ctx, q)
		if err != nil {
			return false, fmt.Errorf("storage: clear data access: %w", err)
		}
		if tag.RowsAffected() > 0 {
			had = true
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("storage: clear data access: commit: %w", err)
	}
	return had, nil
}

func upsertDataNodes(ctx context.Context, tx pgx.Tx, nodes []DataNode) (map[DataNode]int64, error) {
	const q = `
		INSERT INTO datastore_tables (engine, database, name, catalog, catalog_member, origin)
		VALUES ($1, $2, $3, $4, $5, 'code')
		ON CONFLICT (engine, database, name, catalog, catalog_member, origin)
		DO UPDATE SET indexed_at = NOW()
		RETURNING id`
	ids := make(map[DataNode]int64, len(nodes))
	batch := &pgx.Batch{}
	order := make([]DataNode, 0, len(nodes))
	for _, n := range nodes {
		if _, dup := ids[n]; dup {
			continue
		}
		ids[n] = 0
		order = append(order, n)
		batch.Queue(q, n.Kind, n.Database, n.Name, n.Catalog, n.Member)
	}
	br := tx.SendBatch(ctx, batch)
	defer br.Close()
	for _, n := range order {
		var id int64
		if err := br.QueryRow().Scan(&id); err != nil {
			return nil, fmt.Errorf("storage: replace data access: upsert node %+v: %w", n, err)
		}
		ids[n] = id
	}
	return ids, nil
}

func replaceCatalogValues(ctx context.Context, tx pgx.Tx, values []CatalogValue) error {
	if _, err := tx.Exec(ctx, `DELETE FROM data_catalog_values`); err != nil {
		return fmt.Errorf("storage: replace data access: delete catalog values: %w", err)
	}
	const q = `
		INSERT INTO data_catalog_values (catalog, member, value, file_path, line)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (catalog, member) DO UPDATE SET
			value = EXCLUDED.value, file_path = EXCLUDED.file_path, line = EXCLUDED.line`
	batch := &pgx.Batch{}
	for _, v := range values {
		batch.Queue(q, v.Catalog, v.Member, v.Value, v.FilePath, v.Line)
	}
	br := tx.SendBatch(ctx, batch)
	defer br.Close()
	for range values {
		if _, err := br.Exec(); err != nil {
			return fmt.Errorf("storage: replace data access: insert catalog value: %w", err)
		}
	}
	return nil
}
