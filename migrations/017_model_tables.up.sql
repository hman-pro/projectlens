-- SQL tables reached through ORM models: the models of one member, the table
-- each maps and the code that reads and writes it. Replaced whole by each code
-- run. See specs/013-django-model-tables/data-model.md.

-- A 'model' row is a table some model maps. It is separate from 'code', whose
-- rows go when no edge names them or the data declaration goes.
ALTER TABLE datastore_tables
    DROP CONSTRAINT IF EXISTS datastore_tables_origin_check;

ALTER TABLE datastore_tables
    ADD CONSTRAINT datastore_tables_origin_check
        CHECK (origin IN ('migration', 'code', 'model'));

-- Edges: 'orm' is the provenance of access through a model.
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
            'data_access',
            'orm'
        ));

CREATE TABLE mapped_models (
    id          BIGSERIAL PRIMARY KEY,
    framework   TEXT   NOT NULL,
    model       TEXT   NOT NULL, -- qualified class name
    table_id    BIGINT NULL,     -- NULL: the table name cannot be read
    name_source TEXT   NOT NULL CHECK (name_source IN ('explicit', 'default', 'builtin', 'unreadable')),
    file_path   TEXT   NOT NULL, -- '' and line 0 for a built-in
    line        INT    NOT NULL
);

CREATE INDEX idx_mapped_models_table ON mapped_models (table_id);

-- One row; none means the facts are missing.
CREATE TABLE model_tables_meta (
    id      SMALLINT PRIMARY KEY CHECK (id = 1),
    version TEXT  NOT NULL,
    metrics JSONB NOT NULL
);
