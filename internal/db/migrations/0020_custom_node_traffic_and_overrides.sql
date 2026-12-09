ALTER TABLE custom_nodes ADD COLUMN cached_userinfo TEXT NOT NULL DEFAULT '';

CREATE TABLE custom_node_entry_overrides (
    custom_node_id INTEGER NOT NULL REFERENCES custom_nodes (id) ON DELETE CASCADE,
    entry_key TEXT NOT NULL,
    name_override TEXT NOT NULL DEFAULT '',
    server_override TEXT NOT NULL DEFAULT '',
    updated_at INTEGER NOT NULL,
    PRIMARY KEY (custom_node_id, entry_key)
);
