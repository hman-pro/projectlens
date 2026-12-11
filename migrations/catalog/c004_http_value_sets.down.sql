-- Reverse c004. Rows with state 'several' become 'partial'.

ALTER TABLE http_link_calls ADD COLUMN path_pattern TEXT NULL;
UPDATE http_link_calls SET path_pattern = path_patterns[1];
UPDATE http_link_calls SET path_state = 'partial' WHERE path_state = 'several';
ALTER TABLE http_link_calls
    DROP COLUMN path_open_reason,
    DROP COLUMN path_values,
    DROP COLUMN path_patterns,
    DROP CONSTRAINT IF EXISTS http_link_calls_path_state_check,
    ADD CONSTRAINT http_link_calls_path_state_check
        CHECK (path_state IN ('resolved', 'partial', 'unresolved'));
