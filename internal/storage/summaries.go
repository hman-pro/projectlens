package storage

import (
	"context"
	"fmt"
	"time"
)

// SummaryRecord maps to a row in the summaries table.
type SummaryRecord struct {
	ID int64 `json:"id"`
	// Language is "go", "csharp" or "python". Empty is stored as "go".
	Language     string    `json:"language"`
	PackageName  string    `json:"package_name"`
	SummaryText  string    `json:"summary_text"`
	ModelVersion string    `json:"model_version"`
	GeneratedAt  time.Time `json:"generated_at"`
}

// UpsertSummary inserts or updates a package summary keyed by
// (language, package_name).
func (db *DB) UpsertSummary(ctx context.Context, s *SummaryRecord) error {
	const query = `
		INSERT INTO summaries (language, package_name, summary_text, model_version)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (language, package_name) DO UPDATE SET
			summary_text  = EXCLUDED.summary_text,
			model_version = EXCLUDED.model_version,
			generated_at  = NOW()
	`
	lang := s.Language
	if lang == "" {
		lang = "go"
	}
	_, err := db.Pool.Exec(ctx, query, lang, s.PackageName, s.SummaryText, s.ModelVersion)
	if err != nil {
		return fmt.Errorf("storage: upsert summary: %w", err)
	}
	return nil
}

// GetAllSummaryPackageNames returns all package names that have summaries.
func (db *DB) GetAllSummaryPackageNames(ctx context.Context) ([]string, error) {
	const query = `SELECT package_name FROM summaries ORDER BY package_name`
	rows, err := db.Pool.Query(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("storage: get summary package names: %w", err)
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("storage: scan summary package name: %w", err)
		}
		names = append(names, name)
	}
	return names, rows.Err()
}

// GetSummaryByPackage retrieves the summary for a package.
// Returns nil, nil if no row is found.
func (db *DB) GetSummaryByPackage(ctx context.Context, packageName string) (*SummaryRecord, error) {
	const query = `
		SELECT id, language, package_name, summary_text, model_version, generated_at
		FROM summaries WHERE package_name = $1
		ORDER BY (language = 'go') DESC, language
		LIMIT 1
	`
	s := &SummaryRecord{}
	err := db.Pool.QueryRow(ctx, query, packageName).Scan(
		&s.ID, &s.Language, &s.PackageName, &s.SummaryText, &s.ModelVersion, &s.GeneratedAt,
	)
	if err != nil {
		if err.Error() == "no rows in result set" {
			return nil, nil
		}
		return nil, fmt.Errorf("storage: get summary by package: %w", err)
	}
	return s, nil
}
