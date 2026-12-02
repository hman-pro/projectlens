-- Reverse 013.

ALTER TABLE symbols DROP COLUMN IF EXISTS data_excluded;

DROP TABLE IF EXISTS python_reexports;

DROP TABLE IF EXISTS outbound_calls;
