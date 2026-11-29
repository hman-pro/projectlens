package storage

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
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

// GetAllSummaryPackageNames returns every (language, package) pair that has
// a summary, ordered by language then package.
func (db *DB) GetAllSummaryPackageNames(ctx context.Context) ([]PackageKey, error) {
	const query = `SELECT language, package_name FROM summaries ORDER BY language, package_name`
	return db.scanPackageKeys(ctx, query, "get summary package names")
}

// GetSummaryByPackage retrieves the summary for a package of language. With
// language "" any language matches and a Go summary wins a shared name
// (then language order), as before this feature. Returns nil, nil if no
// row is found.
func (db *DB) GetSummaryByPackage(ctx context.Context, language, packageName string) (*SummaryRecord, error) {
	const query = `
		SELECT id, language, package_name, summary_text, model_version, generated_at
		FROM summaries WHERE package_name = $1 AND ($2 = '' OR language = $2)
		ORDER BY (language = 'go') DESC, language
		LIMIT 1
	`
	s := &SummaryRecord{}
	err := db.Pool.QueryRow(ctx, query, packageName, language).Scan(
		&s.ID, &s.Language, &s.PackageName, &s.SummaryText, &s.ModelVersion, &s.GeneratedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("storage: get summary by package: %w", err)
	}
	return s, nil
}
