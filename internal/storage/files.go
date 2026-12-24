package storage

import (
	"context"
	"fmt"
	"time"
)

// FileRecord maps to a row in the files table.
type FileRecord struct {
	ID               int64     `json:"id"`
	Path             string    `json:"path"`
	PackageName      string    `json:"package_name"`
	Checksum         string    `json:"checksum"`
	Language         string    `json:"language"`
	IsGenerated      bool      `json:"is_generated"`
	IsTest           bool      `json:"is_test"`
	LineCount        int       `json:"line_count"`
	HeuristicSummary *string   `json:"heuristic_summary,omitempty"`
	CommitSHA        string    `json:"commit_sha"`
	IndexedAt        time.Time `json:"indexed_at"`
}

// HasFiles reports whether any file of one of the languages is stored.
func (db *DB) HasFiles(ctx context.Context, languages ...string) (bool, error) {
	var ok bool
	if err := db.Pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM files WHERE language = ANY($1))`, languages).Scan(&ok); err != nil {
		return false, fmt.Errorf("storage: has %v files: %w", languages, err)
	}
	return ok, nil
}

// UpsertFile inserts a new file record or updates it if the path already exists.
// It returns the id of the upserted row.
func (db *DB) UpsertFile(ctx context.Context, f *FileRecord) (int64, error) {
	const query = `
		INSERT INTO files (path, package_name, checksum, language, is_generated, is_test, line_count, heuristic_summary, commit_sha)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		ON CONFLICT (path) DO UPDATE SET
			package_name      = EXCLUDED.package_name,
			checksum          = EXCLUDED.checksum,
			language          = EXCLUDED.language,
			is_generated      = EXCLUDED.is_generated,
			is_test           = EXCLUDED.is_test,
			line_count        = EXCLUDED.line_count,
			heuristic_summary = EXCLUDED.heuristic_summary,
			commit_sha        = EXCLUDED.commit_sha,
			indexed_at        = NOW()
		RETURNING id
	`
	var id int64
	err := db.Pool.QueryRow(ctx, query,
		f.Path, f.PackageName, f.Checksum, f.Language,
		f.IsGenerated, f.IsTest, f.LineCount,
		f.HeuristicSummary, f.CommitSHA,
	).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("storage: upsert file: %w", err)
	}
	return id, nil
}

// GetFileByPath retrieves a single file record by its path.
// Returns nil, nil if no row is found.
func (db *DB) GetFileByPath(ctx context.Context, path string) (*FileRecord, error) {
	const query = `
		SELECT id, path, package_name, checksum, language, is_generated, is_test,
		       line_count, heuristic_summary, commit_sha, indexed_at
		FROM files WHERE path = $1
	`
	f := &FileRecord{}
	err := db.Pool.QueryRow(ctx, query, path).Scan(
		&f.ID, &f.Path, &f.PackageName, &f.Checksum, &f.Language,
		&f.IsGenerated, &f.IsTest, &f.LineCount,
		&f.HeuristicSummary, &f.CommitSHA, &f.IndexedAt,
	)
	if err != nil {
		if err.Error() == "no rows in result set" {
			return nil, nil
		}
		return nil, fmt.Errorf("storage: get file by path: %w", err)
	}
	return f, nil
}

// FileIDsByPaths maps each stored path among paths to its file id; paths
// without a row are absent from the result.
func (db *DB) FileIDsByPaths(ctx context.Context, paths []string) (map[string]int64, error) {
	out := make(map[string]int64, len(paths))
	if len(paths) == 0 {
		return out, nil
	}
	rows, err := db.Pool.Query(ctx, `SELECT path, id FROM files WHERE path = ANY($1)`, paths)
	if err != nil {
		return nil, fmt.Errorf("storage: file ids by paths: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var p string
		var id int64
		if err := rows.Scan(&p, &id); err != nil {
			return nil, fmt.Errorf("storage: file ids by paths: scan: %w", err)
		}
		out[p] = id
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: file ids by paths: %w", err)
	}
	return out, nil
}

// ListFiles returns all file records.
func (db *DB) ListFiles(ctx context.Context) ([]FileRecord, error) {
	const query = `
		SELECT id, path, package_name, checksum, language, is_generated, is_test,
		       line_count, heuristic_summary, commit_sha, indexed_at
		FROM files ORDER BY path
	`
	rows, err := db.Pool.Query(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("storage: list files: %w", err)
	}
	defer rows.Close()

	var files []FileRecord
	for rows.Next() {
		var f FileRecord
		if err := rows.Scan(
			&f.ID, &f.Path, &f.PackageName, &f.Checksum, &f.Language,
			&f.IsGenerated, &f.IsTest, &f.LineCount,
			&f.HeuristicSummary, &f.CommitSHA, &f.IndexedAt,
		); err != nil {
			return nil, fmt.Errorf("storage: list files scan: %w", err)
		}
		files = append(files, f)
	}
	return files, rows.Err()
}

// StaleFilePaths returns, sorted, the stored file paths that are NOT in
// currentPaths: the rows DeleteStaleFiles would remove. With no current
// paths every stored path is stale.
func (db *DB) StaleFilePaths(ctx context.Context, currentPaths []string) ([]string, error) {
	if currentPaths == nil {
		currentPaths = []string{}
	}
	rows, err := db.Pool.Query(ctx,
		`SELECT path FROM files WHERE path <> ALL($1) ORDER BY path`, currentPaths)
	if err != nil {
		return nil, fmt.Errorf("storage: stale file paths: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, fmt.Errorf("storage: stale file paths: scan: %w", err)
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: stale file paths: %w", err)
	}
	return out, nil
}

// DeleteStaleFiles removes files whose paths are NOT in the given list.
// It returns the number of rows deleted.
func (db *DB) DeleteStaleFiles(ctx context.Context, currentPaths []string) (int64, error) {
	if len(currentPaths) == 0 {
		// If no current paths, delete everything.
		tag, err := db.Pool.Exec(ctx, "DELETE FROM files")
		if err != nil {
			return 0, fmt.Errorf("storage: delete stale files: %w", err)
		}
		return tag.RowsAffected(), nil
	}

	const query = `DELETE FROM files WHERE path != ALL($1)`
	tag, err := db.Pool.Exec(ctx, query, currentPaths)
	if err != nil {
		return 0, fmt.Errorf("storage: delete stale files: %w", err)
	}
	return tag.RowsAffected(), nil
}
