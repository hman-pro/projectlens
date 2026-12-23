-- Reverse 016.

ALTER TABLE symbols DROP COLUMN IF EXISTS explicit_interface;
DROP TABLE IF EXISTS dispatch_calls;
DROP TABLE IF EXISTS type_bases;
DROP TABLE IF EXISTS dispatch_meta;
