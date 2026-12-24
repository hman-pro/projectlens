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

// DataNodeFilter selects datastore nodes; an empty field matches any value.
// Kind matches the engine column, Member the catalog_member column.
type DataNodeFilter struct {
	Kind, Database, Name, Catalog, Member string
}

// DataNodeRow is one datastore_tables row: a code-derived node (origin
// "code"), a migration table (origin "migration", with its Columns) or a
// table a model maps (origin "model").
type DataNodeRow struct {
	DataNode
	ID      int64
	Origin  string
	Columns json.RawMessage // migration tables; nil otherwise
}

// DataAccessLine is one edge into a datastore node, of any provenance
// (data_access, sql_scanner or orm), with its source: a symbol (name, kind,
// receiver, SCIP id, file, first line) or a file (path only).
type DataAccessLine struct {
	NodeID          int64
	Node            DataNode
	EdgeType        string // reads_table | writes_table | references_table
	Provenance      string
	ConfidenceClass string
	Confidence      float64
	Properties      map[string]any // nil when the edge has none
	SourceType      string         // "symbol" | "file"
	SourceID        int64
	SymbolName      string
	SymbolKind      string
	Receiver        string
	Scip            string
	FilePath        string
	LineStart       int // symbol sources; 0 for a file source
	// Package and Language are the source symbol's; empty for a file source.
	Package  string
	Language string
	// Line is properties.line when set (data_access, orm), else LineStart.
	Line int
	// Mapped is not stored: an answer sets it on a line into a model's table.
	Mapped bool
}

// CatalogValues returns the stored values of every catalog member, ordered
// by catalog and member.
func (db *DB) CatalogValues(ctx context.Context) ([]CatalogValue, error) {
	rows, err := db.Pool.Query(ctx, `
		SELECT catalog, member, value, file_path, line
		FROM data_catalog_values
		ORDER BY catalog COLLATE "C", member COLLATE "C"`)
	if err != nil {
		return nil, fmt.Errorf("storage: catalog values: %w", err)
	}
	defer rows.Close()
	var out []CatalogValue
	for rows.Next() {
		var v CatalogValue
		if err := rows.Scan(&v.Catalog, &v.Member, &v.Value, &v.FilePath, &v.Line); err != nil {
			return nil, fmt.Errorf("storage: catalog values: scan: %w", err)
		}
		out = append(out, v)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: catalog values: %w", err)
	}
	return out, nil
}

// DataNodes returns the datastore nodes of every origin that match f,
// ordered by kind, database, name, catalog, member and origin.
func (db *DB) DataNodes(ctx context.Context, f DataNodeFilter) ([]DataNodeRow, error) {
	rows, err := db.Pool.Query(ctx, `
		SELECT id, engine, database, name, catalog, catalog_member, origin, columns
		FROM datastore_tables
		WHERE ($1 = '' OR engine = $1)
		  AND ($2 = '' OR database = $2)
		  AND ($3 = '' OR name = $3)
		  AND ($4 = '' OR catalog = $4)
		  AND ($5 = '' OR catalog_member = $5)
		ORDER BY engine COLLATE "C", database COLLATE "C", name COLLATE "C",
		         catalog COLLATE "C", catalog_member COLLATE "C", origin`,
		f.Kind, f.Database, f.Name, f.Catalog, f.Member)
	if err != nil {
		return nil, fmt.Errorf("storage: data nodes: %w", err)
	}
	defer rows.Close()
	var out []DataNodeRow
	for rows.Next() {
		var n DataNodeRow
		var cols []byte
		if err := rows.Scan(&n.ID, &n.Kind, &n.Database, &n.Name, &n.Catalog, &n.Member, &n.Origin, &cols); err != nil {
			return nil, fmt.Errorf("storage: data nodes: scan: %w", err)
		}
		if cols != nil {
			n.Columns = json.RawMessage(cols)
		}
		out = append(out, n)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: data nodes: %w", err)
	}
	return out, nil
}

// dataAccessLinesQuery selects the edges into datastore nodes with their
// source; the caller appends a condition on e (and its arguments). An edge
// whose source row no longer exists is left out.
const dataAccessLinesQuery = `
	SELECT e.target_id, n.engine, n.database, n.name, n.catalog, n.catalog_member,
	       e.edge_type, COALESCE(e.provenance, ''), COALESCE(e.confidence_class, ''),
	       COALESCE(e.confidence, 0)::float8, e.properties, e.source_type, e.source_id,
	       COALESCE(s.name, ''), COALESCE(s.kind, ''), COALESCE(s.receiver, ''),
	       COALESCE(s.scip_symbol, ''), f.path, COALESCE(s.line_start, 0),
	       COALESCE(s.package_name, ''), COALESCE(s.language, ''),
	       COALESCE((e.properties->>'line')::int, s.line_start, 0) AS line
	FROM edges e
	JOIN datastore_tables n ON n.id = e.target_id
	LEFT JOIN symbols s ON e.source_type = 'symbol' AND s.id = e.source_id
	JOIN files f ON f.id = CASE e.source_type WHEN 'symbol' THEN s.file_id WHEN 'file' THEN e.source_id END
	WHERE e.target_type = 'datastore_table'
	  AND e.edge_type IN ('reads_table', 'writes_table', 'references_table')
	  AND `

// dataAccessLinesOrder orders lines by file path and line, then
// deterministically.
const dataAccessLinesOrder = `
	ORDER BY f.path COLLATE "C", line, e.target_id, e.edge_type, e.provenance, e.source_type, e.source_id`

// DataAccessLines returns the access lines of the given nodes, every
// provenance, ordered by file path and line.
func (db *DB) DataAccessLines(ctx context.Context, nodeIDs []int64) ([]DataAccessLine, error) {
	if len(nodeIDs) == 0 {
		return nil, nil
	}
	return db.dataAccessLines(ctx, "data access lines",
		`e.target_id = ANY($1)`+dataAccessLinesOrder, nodeIDs)
}

// DataAccessBySource returns the access lines whose source is the symbol,
// every provenance, ordered by file path and line.
func (db *DB) DataAccessBySource(ctx context.Context, symbolID int64) ([]DataAccessLine, error) {
	return db.dataAccessLines(ctx, "data access by source",
		`e.source_type = 'symbol' AND e.source_id = $1`+dataAccessLinesOrder, symbolID)
}

func (db *DB) dataAccessLines(ctx context.Context, what, cond string, args ...any) ([]DataAccessLine, error) {
	rows, err := db.Pool.Query(ctx, dataAccessLinesQuery+cond, args...)
	if err != nil {
		return nil, fmt.Errorf("storage: %s: %w", what, err)
	}
	defer rows.Close()
	var out []DataAccessLine
	for rows.Next() {
		var l DataAccessLine
		var props []byte
		if err := rows.Scan(&l.NodeID, &l.Node.Kind, &l.Node.Database, &l.Node.Name, &l.Node.Catalog, &l.Node.Member,
			&l.EdgeType, &l.Provenance, &l.ConfidenceClass, &l.Confidence, &props, &l.SourceType, &l.SourceID,
			&l.SymbolName, &l.SymbolKind, &l.Receiver, &l.Scip, &l.FilePath, &l.LineStart, &l.Package, &l.Language, &l.Line); err != nil {
			return nil, fmt.Errorf("storage: %s: scan: %w", what, err)
		}
		if len(props) > 0 {
			if err := json.Unmarshal(props, &l.Properties); err != nil {
				return nil, fmt.Errorf("storage: %s: properties: %w", what, err)
			}
		}
		out = append(out, l)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: %s: %w", what, err)
	}
	return out, nil
}
