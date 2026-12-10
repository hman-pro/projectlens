-- Cross-service HTTP facts of one member: endpoints, outbound calls and the
-- config values the extraction kept. Replaced whole by each code run's facts
-- step. See specs/009-cross-service-http-links/data-model.md.

CREATE TABLE http_facts_meta (
    id                SMALLINT PRIMARY KEY CHECK (id = 1),
    commit_sha        TEXT        NOT NULL,
    extractor_version TEXT        NOT NULL,
    extracted_at      TIMESTAMPTZ NOT NULL,
    metrics           JSONB       NOT NULL
);

CREATE TABLE http_endpoints (
    identity       TEXT   PRIMARY KEY,
    language       TEXT   NOT NULL,
    methods        TEXT[] NOT NULL,
    template       TEXT   NOT NULL,
    norm           TEXT   NOT NULL,
    shown_template TEXT   NOT NULL,
    shown_handler  TEXT   NOT NULL,
    handler        TEXT   NOT NULL,
    handler_scip   TEXT   NULL,
    file_path      TEXT   NOT NULL,
    line           INT    NOT NULL
);

CREATE TABLE http_calls (
    id          BIGSERIAL PRIMARY KEY,
    file_path   TEXT  NOT NULL,
    line        INT   NOT NULL,
    symbol_name TEXT  NOT NULL,
    symbol_scip TEXT  NULL,
    language    TEXT  NOT NULL,
    method      TEXT  NOT NULL,
    url_expr    TEXT  NOT NULL,
    caller      JSONB NOT NULL
);

CREATE TABLE http_config_values (
    id        BIGSERIAL PRIMARY KEY,
    file_path TEXT NOT NULL,
    line      INT  NOT NULL,
    key       TEXT NOT NULL,
    value     TEXT NOT NULL
);
