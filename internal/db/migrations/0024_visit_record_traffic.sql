-- Per-connection traffic bytes on visit records and the per-host daily
-- aggregate. Visits are generated at connection close and carry the
-- connection's final upload/download byte counts; the daily aggregate
-- accumulates them alongside hits. Legacy rows keep the 0 default (historical
-- visits legitimately show no traffic).
ALTER TABLE visit_records ADD COLUMN upload INTEGER NOT NULL DEFAULT 0;
ALTER TABLE visit_records ADD COLUMN download INTEGER NOT NULL DEFAULT 0;
ALTER TABLE visit_daily_domains ADD COLUMN upload INTEGER NOT NULL DEFAULT 0;
ALTER TABLE visit_daily_domains ADD COLUMN download INTEGER NOT NULL DEFAULT 0;
