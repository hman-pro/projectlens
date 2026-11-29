-- Reverse 010 in the opposite order. Rows the 009 constraints would reject
-- (syntax edges, non-Go summaries and symbols) are deleted first.

DELETE FROM edges WHERE provenance = 'syntax';

ALTER TABLE edges
    DROP CONSTRAINT IF EXISTS edges_provenance_check;

ALTER TABLE edges
    ADD CONSTRAINT edges_provenance_check
        CHECK (provenance IS NULL OR provenance IN (
            'parser',
            'callgraph',
            'sql_scanner',
            'history',
            'knowledge',
            'docs'
        ));

DELETE FROM summaries WHERE language <> 'go';

ALTER TABLE summaries
    DROP CONSTRAINT IF EXISTS summaries_language_package_name_key;

ALTER TABLE summaries
    ADD CONSTRAINT summaries_package_name_key UNIQUE (package_name);

ALTER TABLE summaries
    DROP COLUMN IF EXISTS language;

-- Edges are polymorphic (no FK), so drop those pointing at non-Go symbols
-- before the symbols themselves go.
DELETE FROM edges
WHERE (source_type = 'symbol' AND source_id IN (SELECT id FROM symbols WHERE language <> 'go'))
   OR (target_type = 'symbol' AND target_id IN (SELECT id FROM symbols WHERE language <> 'go'));

DELETE FROM symbols WHERE language <> 'go';

DROP INDEX IF EXISTS idx_symbols_language_name;

-- The roles backfill is not reversed (1 is correct for Go definitions); only
-- the 002 default comes back.
ALTER TABLE symbols ALTER COLUMN roles SET DEFAULT 0;

ALTER TABLE symbols
    DROP COLUMN IF EXISTS exported,
    DROP COLUMN IF EXISTS language;
