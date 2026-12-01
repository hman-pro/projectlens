-- Drop the legacy index_runs counters per
-- docs/history/superpowers/specs/2026-12-01-test-scratch-schemas-design.md.
-- They predate the metrics JSONB column (008) and held one representative
-- number per stage; every stage already writes its real counts to metrics.

ALTER TABLE index_runs
    DROP COLUMN files_processed,
    DROP COLUMN symbols_extracted,
    DROP COLUMN edges_created;
