-- Caller value sets: a closed set of values a call may take is stored as
-- state 'several' with every pattern and the value count; an open call stores
-- its one pattern and why it is open. Rows are replaced on every link run, so
-- no backfill. See specs/011-caller-value-sets/data-model.md.

ALTER TABLE http_link_calls DROP CONSTRAINT IF EXISTS http_link_calls_path_state_check;
ALTER TABLE http_link_calls
    ADD CONSTRAINT http_link_calls_path_state_check
        CHECK (path_state IN ('resolved', 'several', 'partial', 'unresolved')),
    DROP COLUMN path_pattern,
    ADD COLUMN path_patterns    TEXT[] NULL,
    ADD COLUMN path_values      INT NULL,
    ADD COLUMN path_open_reason TEXT NULL CHECK (path_open_reason IN
        ('unknown_binding', 'library_call', 'no_call_site', 'too_many_values', 'ambiguous_call', 'go'));
