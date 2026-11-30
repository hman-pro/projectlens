-- Shared data containers: code-derived datastore nodes and data-access edges.
-- See specs/003-shared-data-containers/data-model.md § Migration 011.

-- datastore_tables: a container row has either name set (a literal container
-- name) or catalog/catalog_member set with name = ''. origin separates rows
-- owned by the datastore stage (migration) from rows the code stage replaces.
ALTER TABLE datastore_tables
    ADD COLUMN database TEXT NOT NULL DEFAULT '',
    ADD COLUMN catalog TEXT NOT NULL DEFAULT '',
    ADD COLUMN catalog_member TEXT NOT NULL DEFAULT '',
    ADD COLUMN origin TEXT NOT NULL DEFAULT 'migration'
        CHECK (origin IN ('migration', 'code'));

ALTER TABLE datastore_tables
    DROP CONSTRAINT IF EXISTS datastore_tables_name_engine_key;

ALTER TABLE datastore_tables
    ADD CONSTRAINT datastore_tables_key
        UNIQUE (engine, database, name, catalog, catalog_member, origin);

-- Catalog member values, replaced on each code run.
CREATE TABLE data_catalog_values (
    id        BIGSERIAL PRIMARY KEY,
    catalog   TEXT NOT NULL,
    member    TEXT NOT NULL,
    value     TEXT NOT NULL,
    file_path TEXT NOT NULL,
    line      INT  NOT NULL,
    UNIQUE (catalog, member)
);

-- Edges: 'data_access' is the provenance of recogniser-written edges.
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
