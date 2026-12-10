-- Path state, source and pattern of each stored HTTP call, the member the host
-- map places it in, and each endpoint's raw route template. Rows are replaced
-- on every link run, so the next run fills the columns; NULL state reads as
-- unresolved with source unknown. See specs/010-honest-http-callers/data-model.md.

ALTER TABLE http_link_calls
    ADD COLUMN path_state       TEXT NULL CHECK (path_state IN ('resolved', 'partial', 'unresolved')),
    ADD COLUMN path_source      TEXT NULL CHECK (path_source IN ('parameter', 'local', 'field', 'call_result', 'unknown')),
    ADD COLUMN path_source_name TEXT NULL,
    ADD COLUMN path_pattern     TEXT NULL,
    ADD COLUMN placed_repo      TEXT NULL;

CREATE INDEX http_link_calls_open_idx ON http_link_calls (path_state) WHERE path_state IS DISTINCT FROM 'resolved';

ALTER TABLE http_link_endpoints ADD COLUMN template TEXT NULL;
