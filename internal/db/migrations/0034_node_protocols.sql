CREATE TABLE nodes_new (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    server_id INTEGER NOT NULL REFERENCES servers (id) ON DELETE CASCADE,
    address TEXT NOT NULL DEFAULT '',
    name TEXT NOT NULL,
    protocol TEXT NOT NULL CHECK (protocol IN ('shadowsocks', 'vless', 'hysteria2', 'anytls', 'socks', 'http', 'snell', 'trojan', 'vmess', 'naive')),
    port INTEGER NOT NULL CHECK (port > 0 AND port <= 65535),
    protocol_settings TEXT NOT NULL DEFAULT '{}',
    rate REAL NOT NULL DEFAULT 1,
    tags TEXT NOT NULL DEFAULT '[]',
    secret_enc BLOB,
    status TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'disabled')),
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    ipv6_enabled INTEGER NOT NULL DEFAULT 0,
    ipv6_address TEXT NOT NULL DEFAULT ''
);

INSERT INTO nodes_new SELECT * FROM nodes;
-- Retain the high-water mark even if the highest node IDs were deleted.
UPDATE sqlite_sequence SET seq = max(seq, COALESCE((SELECT seq FROM sqlite_sequence WHERE name='nodes'), 0))
WHERE name='nodes_new';
DROP TABLE nodes;
ALTER TABLE nodes_new RENAME TO nodes;

CREATE UNIQUE INDEX idx_nodes_port_active ON nodes (server_id, port) WHERE status = 'active';
CREATE INDEX idx_nodes_server ON nodes (server_id);
