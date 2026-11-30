-- Reverse 011 in the opposite order. Rows the 010 constraints would reject
-- (data_access edges, code-origin nodes) are deleted first.

DELETE FROM edges WHERE provenance = 'data_access';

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
            'syntax'
        ));

DROP TABLE IF EXISTS data_catalog_values;

-- Edges are polymorphic (no FK): drop those pointing at code nodes first.
DELETE FROM edges
WHERE (source_type = 'datastore_table' AND source_id IN (SELECT id FROM datastore_tables WHERE origin = 'code'))
   OR (target_type = 'datastore_table' AND target_id IN (SELECT id FROM datastore_tables WHERE origin = 'code'));

DELETE FROM datastore_tables WHERE origin = 'code';

ALTER TABLE datastore_tables
    DROP CONSTRAINT IF EXISTS datastore_tables_key;

ALTER TABLE datastore_tables
    ADD CONSTRAINT datastore_tables_name_engine_key UNIQUE (name, engine);

ALTER TABLE datastore_tables
    DROP COLUMN IF EXISTS origin,
    DROP COLUMN IF EXISTS catalog_member,
    DROP COLUMN IF EXISTS catalog,
    DROP COLUMN IF EXISTS database;
