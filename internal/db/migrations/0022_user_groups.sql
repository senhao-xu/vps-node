CREATE TABLE permission_groups (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    name TEXT NOT NULL UNIQUE,
    description TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);

CREATE TABLE group_nodes (
    group_id INTEGER NOT NULL REFERENCES permission_groups (id) ON DELETE CASCADE,
    node_id INTEGER NOT NULL REFERENCES nodes (id) ON DELETE CASCADE,
    created_at INTEGER NOT NULL,
    PRIMARY KEY (group_id, node_id)
);

CREATE INDEX idx_group_nodes_node ON group_nodes (node_id);

CREATE TABLE group_custom_nodes (
    group_id INTEGER NOT NULL REFERENCES permission_groups (id) ON DELETE CASCADE,
    custom_node_id INTEGER NOT NULL REFERENCES custom_nodes (id) ON DELETE CASCADE,
    created_at INTEGER NOT NULL,
    PRIMARY KEY (group_id, custom_node_id)
);

CREATE INDEX idx_group_custom_nodes_node ON group_custom_nodes (custom_node_id);

CREATE TABLE user_groups (
    user_id INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    group_id INTEGER NOT NULL REFERENCES permission_groups (id) ON DELETE CASCADE,
    created_at INTEGER NOT NULL,
    PRIMARY KEY (user_id, group_id)
);

CREATE INDEX idx_user_groups_group ON user_groups (group_id);
