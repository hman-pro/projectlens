-- Multi-language indexing (C# and Python alongside Go).
-- See specs/001-multi-language-indexing/data-model.md § Migration 010.

-- Symbols: language scope and a stored export flag. Existing rows are Go, so
-- the language default is correct and the backfill uses Go's export rule
-- (first letter upper case, Unicode-aware like unicode.IsUpper).
--
-- roles: 002 added the column with DEFAULT 0, so older Go rows can hold 0.
-- Lookups now filter on roles <> 0 (0 marks a non-canonical C# partial part),
-- so every existing row, all Go definitions, is raised to at least 1, and new
-- rows default to a definition.
ALTER TABLE symbols
    ADD COLUMN language TEXT NOT NULL DEFAULT 'go',
    ADD COLUMN exported BOOLEAN NOT NULL DEFAULT false;

UPDATE symbols
SET exported = (name ~ '^[[:upper:]]'),
    roles = GREATEST(roles, 1);

ALTER TABLE symbols ALTER COLUMN roles SET DEFAULT 1;

CREATE INDEX idx_symbols_language_name ON symbols(language, name);

-- Summaries: a Python module and a Go package can share a short name.
ALTER TABLE summaries
    ADD COLUMN language TEXT NOT NULL DEFAULT 'go';

ALTER TABLE summaries
    DROP CONSTRAINT IF EXISTS summaries_package_name_key;

ALTER TABLE summaries
    ADD CONSTRAINT summaries_language_package_name_key UNIQUE (language, package_name);

-- Edges: 'syntax' is the provenance of tree-sitter-resolved C#/Python edges.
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
