-- Workspace catalog tables. Applied only in a catalog schema (ws_<w>), after
-- the repository migration chain.

CREATE TABLE repos (
    slug           TEXT PRIMARY KEY,
    path           TEXT NOT NULL,
    storage_schema TEXT NOT NULL UNIQUE,
    status         TEXT NOT NULL CHECK (status IN ('active', 'missing')),
    discovered_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_seen_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    missing_since  TIMESTAMPTZ NULL
);

CREATE TABLE workspace_runs (
    id           BIGSERIAL PRIMARY KEY,
    command      TEXT NOT NULL,
    started_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    completed_at TIMESTAMPTZ NULL,
    status       TEXT NOT NULL CHECK (status IN ('running', 'completed', 'failed')),
    members      JSONB NOT NULL DEFAULT '{}'
);

CREATE TABLE knowledge_member_anchors (
    knowledge_id BIGINT NOT NULL REFERENCES knowledge_entries(id) ON DELETE CASCADE,
    repo         TEXT NOT NULL,
    anchor_type  TEXT NOT NULL CHECK (anchor_type IN ('symbol', 'file', 'package', 'table')),
    ref          TEXT NOT NULL,
    raw_ref      TEXT NOT NULL,
    PRIMARY KEY (knowledge_id, repo, anchor_type, ref)
);

CREATE INDEX knowledge_member_anchors_lookup_idx
    ON knowledge_member_anchors (repo, anchor_type, ref);
