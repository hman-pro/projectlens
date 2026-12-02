-- Cross-repository data consumers: outbound calls, Python re-exports and the
-- data-exclusion flag. See specs/004-cross-repo-data-consumers/data-model.md
-- § Migration 013.

-- Outbound calls to code that may live in another repository; replaced on
-- each code run by the data step.
CREATE TABLE outbound_calls (
    id               BIGSERIAL PRIMARY KEY,
    source_type      TEXT   NOT NULL CHECK (source_type IN ('symbol', 'file')),
    source_id        BIGINT NOT NULL,
    language         TEXT   NOT NULL,
    name             TEXT   NOT NULL,
    line             INT    NOT NULL,
    mode             TEXT   NOT NULL CHECK (mode IN ('qualified', 'member')),
    targets          TEXT[] NOT NULL,
    local_candidates INT    NOT NULL DEFAULT 0,
    -- Distinct types the receiver is bound to when two or more, else 0: such a
    -- call is never linked (spec 004 FR-002, T027).
    bound_types      INT    NOT NULL DEFAULT 0
);
CREATE INDEX outbound_calls_language_name_idx ON outbound_calls (language, name);
CREATE INDEX outbound_calls_source_idx ON outbound_calls (source_type, source_id);

-- Python package re-exports, replaced on each code run.
CREATE TABLE python_reexports (
    module        TEXT NOT NULL,
    name          TEXT NOT NULL,
    target_module TEXT NOT NULL,
    target_name   TEXT NOT NULL,
    file_path     TEXT NOT NULL,
    line          INT  NOT NULL,
    UNIQUE (module, name, target_module, target_name)
);

-- Set by the data step for symbols that must not be linked as data helpers.
ALTER TABLE symbols
    ADD COLUMN data_excluded BOOLEAN NOT NULL DEFAULT false;
