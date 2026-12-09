-- Standalone created_at index: global dashboard / range-filtered queries and
-- the retention + cap sweeps scan traffic_records by created_at alone; the
-- existing composite (user_id|node_id|server_id, created_at) indexes cannot
-- serve filters that omit the dimension column.
CREATE INDEX idx_traffic_records_created_at ON traffic_records (created_at);
