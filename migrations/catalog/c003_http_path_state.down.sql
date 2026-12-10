-- Reverse c003.

ALTER TABLE http_link_endpoints DROP COLUMN IF EXISTS template;
DROP INDEX IF EXISTS http_link_calls_open_idx;
ALTER TABLE http_link_calls
    DROP COLUMN IF EXISTS placed_repo,
    DROP COLUMN IF EXISTS path_pattern,
    DROP COLUMN IF EXISTS path_source_name,
    DROP COLUMN IF EXISTS path_source,
    DROP COLUMN IF EXISTS path_state;
