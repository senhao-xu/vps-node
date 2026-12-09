CREATE TABLE group_custom_node_entries (
    group_id INTEGER NOT NULL REFERENCES permission_groups (id) ON DELETE CASCADE,
    custom_node_id INTEGER NOT NULL REFERENCES custom_nodes (id) ON DELETE CASCADE,
    entry_key TEXT NOT NULL,
    created_at INTEGER NOT NULL,
    PRIMARY KEY (group_id, custom_node_id, entry_key)
);

CREATE INDEX idx_group_custom_node_entries_node ON group_custom_node_entries (custom_node_id);
