-- Receiver types from declarations. See specs/005-receiver-types/data-model.md
-- § Migration 014.

-- The member has no body to dispatch to (interface or abstract member).
ALTER TABLE symbols        ADD COLUMN abstract BOOLEAN NOT NULL DEFAULT false;
-- A qualified row typed by a declaration.
ALTER TABLE outbound_calls ADD COLUMN declared BOOLEAN NOT NULL DEFAULT false;
