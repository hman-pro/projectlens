package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/jackc/pgx/v5"
)

// Model tables of one member (migration 017, spec 013): the SQL tables its ORM
// models map and the edges of the code that reads and writes them. Each code
// run replaces them whole; table ids stay stable.

// ModelTablesVersion names what the stored facts mean. A member with another
// version, or none, stores them again on its next code run.
//
// Version 2 added EF Core (spec 014), version 3 the functions of generic base
// classes (spec 015), version 4 the code that uses a generic repository for an
// entity (spec 016), version 5 corrected which of its functions runs.
const ModelTablesVersion = "5"

const ormProvenance = "orm"

// MappedModel is one model (mapped_models). Table is "" when the table name
// cannot be read, and may be "schema.table". FilePath and Line are "" and 0
// for a built-in.
type MappedModel struct {
	Framework, Model, Table, NameSource, FilePath string
	Line                                          int
}

// TableEdge is one access edge from a symbol or file to a mapped table. Table
// must be the table of a model passed in the same facts.
type TableEdge struct {
	SourceType      string // "symbol" | "file"
	SourceID        int64
	Table           string
	EdgeType        string // reads_table | writes_table | references_table
	ConfidenceClass string
	Confidence      float64
	Properties      map[string]any
}

// ModelTablesFacts is everything one code run stores.
type ModelTablesFacts struct {
	Version string
	Models  []MappedModel
	Edges   []TableEdge
	Metrics map[string]any
}

// ModelTablesMeta describes the stored facts.
type ModelTablesMeta struct {
	Version string
	Metrics map[string]any
}

// Current reports whether m is facts of this version. The zero value, which
// ModelTablesMeta returns when nothing is stored, is not current.
func (m ModelTablesMeta) Current() bool { return m.Version == ModelTablesVersion }

// MappedModelRow is a stored model with the id of its table.
type MappedModelRow struct {
	MappedModel
	TableID int64
}

// ModelTablesMigrated reports whether the storage schema has the tables of
// migration 017. It looks in that schema only, not along the search_path.
func (db *DB) ModelTablesMigrated(ctx context.Context) (bool, error) {
	var ok bool
	if err := db.Pool.QueryRow(ctx, `
		SELECT to_regclass(quote_ident(current_schema()) || '.mapped_models') IS NOT NULL
		   AND to_regclass(quote_ident(current_schema()) || '.model_tables_meta') IS NOT NULL`).Scan(&ok); err != nil {
		return false, fmt.Errorf("storage: model tables migrated: %w", err)
	}
	return ok, nil
}

// ReplaceModelTables replaces the member's model tables in one transaction:
// upsert the tables the models map (ids stay stable across runs), replace the
// models and the orm edges, and delete the model tables nothing maps any more,
// with their edges. Migration and code rows are never touched.
func (db *DB) ReplaceModelTables(ctx context.Context, f ModelTablesFacts) error {
	metrics := f.Metrics
	if metrics == nil {
		metrics = map[string]any{}
	}
	metricsJSON, err := json.Marshal(metrics)
	if err != nil {
		return fmt.Errorf("storage: replace model tables: marshal metrics: %w", err)
	}

	tx, err := db.Pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: replace model tables: begin: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	ids, err := upsertModelTables(ctx, tx, f.Models)
	if err != nil {
		return err
	}
	for _, q := range []string{`DELETE FROM edges WHERE provenance = 'orm'`, `DELETE FROM mapped_models`} {
		if _, err := tx.Exec(ctx, q); err != nil {
			return fmt.Errorf("storage: replace model tables: %w", err)
		}
	}
	if err := deleteUnmappedModelTables(ctx, tx, ids); err != nil {
		return err
	}

	models := func(i int) ([]any, error) {
		m := f.Models[i]
		var tableID *int64
		if id, ok := ids[m.Table]; ok {
			tableID = &id
		}
		return []any{m.Framework, m.Model, tableID, m.NameSource, m.FilePath, m.Line}, nil
	}
	if _, err := tx.CopyFrom(ctx, pgx.Identifier{"mapped_models"},
		[]string{"framework", "model", "table_id", "name_source", "file_path", "line"},
		pgx.CopyFromSlice(len(f.Models), models)); err != nil {
		return fmt.Errorf("storage: replace model tables: copy models: %w", err)
	}

	records := make([]EdgeRecord, 0, len(f.Edges))
	for _, e := range f.Edges {
		id, ok := ids[e.Table]
		if !ok {
			return fmt.Errorf("storage: replace model tables: edge to table %q that no model maps", e.Table)
		}
		var props *[]byte
		if len(e.Properties) > 0 {
			b, err := json.Marshal(e.Properties)
			if err != nil {
				return fmt.Errorf("storage: replace model tables: marshal properties: %w", err)
			}
			props = &b
		}
		conf := float32(e.Confidence)
		records = append(records, EdgeRecord{
			SourceType: e.SourceType, SourceID: e.SourceID,
			TargetType: "datastore_table", TargetID: id,
			EdgeType: e.EdgeType, Properties: props, Confidence: &conf,
			Provenance: ormProvenance, ConfidenceClass: e.ConfidenceClass,
		})
	}
	if err := insertEdges(ctx, tx, records); err != nil {
		return fmt.Errorf("storage: replace model tables: %w", err)
	}

	if _, err := tx.Exec(ctx, `
		INSERT INTO model_tables_meta (id, version, metrics)
		VALUES (1, $1, $2)
		ON CONFLICT (id) DO UPDATE SET version = EXCLUDED.version, metrics = EXCLUDED.metrics`,
		f.Version, metricsJSON); err != nil {
		return fmt.Errorf("storage: replace model tables: meta: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("storage: replace model tables: commit: %w", err)
	}
	return nil
}

// upsertModelTables upserts one row per table name the models map and returns
// the ids by name. A model with no readable name maps none.
func upsertModelTables(ctx context.Context, tx pgx.Tx, models []MappedModel) (map[string]int64, error) {
	names := make([]string, 0, len(models))
	for _, m := range models {
		if m.Table != "" {
			names = append(names, m.Table)
		}
	}
	slices.Sort(names)
	names = slices.Compact(names)

	rows, err := tx.Query(ctx, `
		INSERT INTO datastore_tables (engine, database, name, catalog, catalog_member, origin)
		SELECT 'sql', '', n, '', '', 'model' FROM unnest($1::text[]) AS n
		ON CONFLICT (engine, database, name, catalog, catalog_member, origin)
		DO UPDATE SET indexed_at = NOW()
		RETURNING name, id`, names)
	if err != nil {
		return nil, fmt.Errorf("storage: replace model tables: upsert tables: %w", err)
	}
	ids := make(map[string]int64, len(names))
	var name string
	var id int64
	if _, err := pgx.ForEachRow(rows, []any{&name, &id}, func() error {
		ids[name] = id
		return nil
	}); err != nil {
		return nil, fmt.Errorf("storage: replace model tables: upsert tables: %w", err)
	}
	return ids, nil
}

// deleteUnmappedModelTables deletes the model tables not among keep, and every
// edge into them (edges are polymorphic, with no foreign key).
func deleteUnmappedModelTables(ctx context.Context, tx pgx.Tx, keep map[string]int64) error {
	ids := make([]int64, 0, len(keep))
	for _, id := range keep {
		ids = append(ids, id)
	}
	for _, q := range []string{
		`DELETE FROM edges WHERE target_type = 'datastore_table'
		   AND target_id IN (SELECT id FROM datastore_tables WHERE origin = 'model' AND id <> ALL($1))`,
		`DELETE FROM datastore_tables WHERE origin = 'model' AND id <> ALL($1)`,
	} {
		if _, err := tx.Exec(ctx, q, ids); err != nil {
			return fmt.Errorf("storage: replace model tables: delete unmapped tables: %w", err)
		}
	}
	return nil
}

// ModelTablesMeta returns the stored facts' version and counts; ok is false
// when no code run has stored any.
func (db *DB) ModelTablesMeta(ctx context.Context) (m ModelTablesMeta, ok bool, err error) {
	var metrics []byte
	err = db.Pool.QueryRow(ctx, `SELECT version, metrics FROM model_tables_meta WHERE id = 1`).Scan(&m.Version, &metrics)
	if errors.Is(err, pgx.ErrNoRows) || isUndefinedTable(err) { // no run yet, or not even migration 017
		return ModelTablesMeta{}, false, nil
	}
	if err != nil {
		return ModelTablesMeta{}, false, fmt.Errorf("storage: model tables meta: %w", err)
	}
	if err := json.Unmarshal(metrics, &m.Metrics); err != nil {
		return ModelTablesMeta{}, false, fmt.Errorf("storage: model tables meta: metrics: %w", err)
	}
	return m, true, nil
}

// MappedModels returns the models of the tables, by table id, model, file and
// line; none before migration 017.
func (db *DB) MappedModels(ctx context.Context, tableIDs []int64) ([]MappedModelRow, error) {
	if len(tableIDs) == 0 {
		return nil, nil
	}
	rows, err := db.Pool.Query(ctx, `
		SELECT m.framework, m.model, t.name, m.name_source, m.file_path, m.line, m.table_id
		FROM mapped_models m
		JOIN datastore_tables t ON t.id = m.table_id
		WHERE m.table_id = ANY($1)
		ORDER BY m.table_id, m.model COLLATE "C", m.file_path COLLATE "C", m.line, m.id`, tableIDs)
	if isUndefinedTable(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("storage: mapped models: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (MappedModelRow, error) {
		var m MappedModelRow
		err := r.Scan(&m.Framework, &m.Model, &m.Table, &m.NameSource, &m.FilePath, &m.Line, &m.TableID)
		return m, err
	})
	if isUndefinedTable(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("storage: mapped models: %w", err)
	}
	return out, nil
}
