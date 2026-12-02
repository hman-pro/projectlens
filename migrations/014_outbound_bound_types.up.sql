-- Receivers bound to several types (spec 004 T027): the number of types
-- an outbound call's receiver is bound to, when two or more. See
-- specs/004-cross-repo-data-consumers/data-model.md § Migration 014.
ALTER TABLE outbound_calls
    ADD COLUMN bound_types INT NOT NULL DEFAULT 0;
