-- Restore the 001 counter columns. Their values are not recovered: the counts
-- stay in metrics.

ALTER TABLE index_runs
    ADD COLUMN files_processed   INTEGER NOT NULL DEFAULT 0,
    ADD COLUMN symbols_extracted INTEGER NOT NULL DEFAULT 0,
    ADD COLUMN edges_created     INTEGER NOT NULL DEFAULT 0;
