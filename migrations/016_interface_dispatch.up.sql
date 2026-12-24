-- Interface and abstract-base dispatch facts of one member: what each C#/Python
-- type derives from and which calls go to a declared abstract method. Replaced
-- whole by each code run. The implementations are worked out at query time over
-- the whole workspace, never stored. See specs/012-interface-dispatch/data-model.md.

CREATE TABLE dispatch_meta (
    id      SMALLINT PRIMARY KEY CHECK (id = 1),
    version TEXT   NOT NULL,
    token   BIGINT NOT NULL -- new on every write: the MCP server's cache key
);

CREATE TABLE type_bases (
    id        BIGSERIAL PRIMARY KEY,
    source_id BIGINT   NOT NULL,
    language  TEXT     NOT NULL,
    name      TEXT     NOT NULL,
    base_ids  BIGINT[] NOT NULL,
    targets   TEXT[]   NOT NULL,
    guessed   BOOLEAN  NOT NULL
);

CREATE TABLE dispatch_calls (
    id              BIGSERIAL PRIMARY KEY,
    source_type     TEXT     NOT NULL CHECK (source_type IN ('symbol', 'file')),
    source_id       BIGINT   NOT NULL,
    language        TEXT     NOT NULL,
    name            TEXT     NOT NULL,
    line            INT      NOT NULL,
    type_ids        BIGINT[] NOT NULL,
    targets         TEXT[]   NOT NULL,
    types           INT      NOT NULL,
    name_candidates BIGINT[] NOT NULL
);

CREATE INDEX idx_dispatch_calls_name ON dispatch_calls (language, name);
CREATE INDEX idx_dispatch_calls_source ON dispatch_calls (source_type, source_id);
CREATE INDEX idx_dispatch_calls_candidates ON dispatch_calls USING GIN (name_candidates);

-- The simple name of the interface a C# member implements explicitly
-- (`void IStore.Save()`), else NULL.
ALTER TABLE symbols ADD COLUMN explicit_interface TEXT NULL;
