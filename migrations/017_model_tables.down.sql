-- Reverse 017. Rows the earlier constraints would reject (orm edges, model
-- tables) are deleted first.

DELETE FROM edges WHERE provenance = 'orm';

DROP TABLE IF EXISTS model_tables_meta;
DROP TABLE IF EXISTS mapped_models;

-- Edges are polymorphic (no FK): drop those pointing at model rows first.
DELETE FROM edges
WHERE (source_type = 'datastore_table' AND source_id IN (SELECT id FROM datastore_tables WHERE origin = 'model'))
   OR (target_type = 'datastore_table' AND target_id IN (SELECT id FROM datastore_tables WHERE origin = 'model'));

DELETE FROM datastore_tables WHERE origin = 'model';

ALTER TABLE datastore_tables
    DROP CONSTRAINT IF EXISTS datastore_tables_origin_check;

ALTER TABLE datastore_tables
    ADD CONSTRAINT datastore_tables_origin_check
        CHECK (origin IN ('migration', 'code'));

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
            'docs',
            'syntax',
            'data_access'
        ));
