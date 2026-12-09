ALTER TABLE custom_nodes ADD COLUMN auto_refresh_enabled INTEGER NOT NULL DEFAULT 0;
ALTER TABLE custom_nodes ADD COLUMN auto_refresh_interval_minutes INTEGER NOT NULL DEFAULT 360;
