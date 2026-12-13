CREATE INDEX IF NOT EXISTS idx_visit_records_created_at ON visit_records (created_at, id);
CREATE INDEX IF NOT EXISTS idx_online_devices_last_seen_at ON online_devices (last_seen_at);
CREATE INDEX IF NOT EXISTS idx_traffic_batches_received_at ON traffic_batches (received_at);
CREATE INDEX IF NOT EXISTS idx_device_batches_received_at ON device_batches (received_at);
CREATE INDEX IF NOT EXISTS idx_visit_batches_received_at ON visit_batches (received_at);
