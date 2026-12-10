-- Cross-service HTTP links of a workspace. Applied only in a catalog schema.
-- Endpoints and calls are replaced by each link step; decisions are a cache;
-- runs keep the last 20. See specs/009-cross-service-http-links/data-model.md.

CREATE TABLE http_link_runs (
    id           BIGSERIAL PRIMARY KEY,
    started_at   TIMESTAMPTZ NOT NULL,
    completed_at TIMESTAMPTZ NOT NULL,
    trigger      TEXT  NOT NULL,
    status       TEXT  NOT NULL CHECK (status IN ('completed', 'failed')),
    summary      JSONB NOT NULL
);

CREATE TABLE http_link_endpoints (
    identity       TEXT PRIMARY KEY,
    repo           TEXT   NOT NULL,
    language       TEXT   NOT NULL,
    methods        TEXT[] NOT NULL,
    norm           TEXT   NOT NULL,
    shown_template TEXT   NOT NULL,
    shown_handler  TEXT   NOT NULL,
    handler_scip   TEXT   NULL,
    file_path      TEXT   NOT NULL,
    line           INT    NOT NULL,
    facts_commit   TEXT   NOT NULL
);
CREATE INDEX http_link_endpoints_repo_scip_idx ON http_link_endpoints (repo, handler_scip);
CREATE INDEX http_link_endpoints_repo_norm_idx ON http_link_endpoints (repo, norm);

CREATE TABLE http_link_calls (
    id                BIGSERIAL PRIMARY KEY,
    repo              TEXT NOT NULL,
    file_path         TEXT NOT NULL,
    line              INT  NOT NULL,
    symbol_name       TEXT NOT NULL,
    symbol_scip       TEXT NULL,
    language          TEXT NOT NULL,
    method            TEXT NOT NULL,
    url_expr          TEXT NOT NULL,
    outcome           TEXT NOT NULL CHECK (outcome IN ('matched', 'model_linked', 'possible', 'unresolved', 'external')),
    endpoint_identity TEXT NULL,
    external_host     TEXT NULL,
    provenance        TEXT NULL CHECK (provenance IN ('http_rule', 'http_model')),
    confidence_class  TEXT NULL CHECK (confidence_class IN ('inferred', 'ambiguous')),
    confidence        REAL NULL,
    model             TEXT NULL,
    model_digest      TEXT NULL,
    model_note        TEXT NULL,
    evidence          TEXT NULL,
    facts_commit      TEXT NOT NULL,
    decided_at        TIMESTAMPTZ NOT NULL,
    CONSTRAINT http_link_calls_outcome_columns CHECK (
        CASE
            WHEN outcome IN ('matched', 'model_linked', 'possible') THEN
                endpoint_identity IS NOT NULL AND external_host IS NULL
            WHEN outcome = 'external' THEN
                external_host IS NOT NULL AND endpoint_identity IS NULL
            ELSE
                endpoint_identity IS NULL AND external_host IS NULL
                AND provenance IS NULL AND confidence_class IS NULL
        END
        AND (outcome = 'unresolved' OR (provenance IS NOT NULL AND confidence_class IS NOT NULL))
    )
);
CREATE INDEX http_link_calls_endpoint_idx ON http_link_calls (endpoint_identity);
CREATE INDEX http_link_calls_repo_scip_idx ON http_link_calls (repo, symbol_scip);
CREATE INDEX http_link_calls_repo_outcome_idx ON http_link_calls (repo, outcome);

CREATE TABLE http_link_candidates (
    call_id           BIGINT   NOT NULL REFERENCES http_link_calls(id) ON DELETE CASCADE,
    rank              SMALLINT NOT NULL,
    endpoint_identity TEXT     NOT NULL,
    PRIMARY KEY (call_id, rank)
);
CREATE INDEX http_link_candidates_endpoint_idx ON http_link_candidates (endpoint_identity, rank);

CREATE TABLE http_link_decisions (
    key          TEXT PRIMARY KEY,
    choice       TEXT NOT NULL,
    score        REAL NOT NULL,
    model        TEXT NOT NULL,
    model_digest TEXT NOT NULL,
    material     TEXT NOT NULL,
    decided_at   TIMESTAMPTZ NOT NULL,
    used_at      TIMESTAMPTZ NOT NULL
);
