-- Routing rulesets: standalone ordered traffic-split policies bound to
-- inbound nodes. A node's effective policy is the lowest-position enabled
-- ruleset containing it; unbound nodes stay direct (route.final = direct).
-- Per-node exit columns (chain_node_id / chain_custom_node_id /
-- chain_custom_entry_key / chain_warp_account_id) and settings.egress are
-- retired; nodes become pure inbounds.
CREATE TABLE routing_rulesets (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    name         TEXT    NOT NULL,
    enabled      INTEGER NOT NULL DEFAULT 1,
    position     INTEGER NOT NULL DEFAULT 0,
    default_exit TEXT    NOT NULL DEFAULT '{"type":"direct"}',
    rules        TEXT    NOT NULL DEFAULT '[]',
    created_at   INTEGER NOT NULL,
    updated_at   INTEGER NOT NULL
);

-- Node bindings are many-to-many by design (D3): a node may appear in several
-- rulesets and the position order decides which one takes effect.
CREATE TABLE routing_ruleset_nodes (
    ruleset_id INTEGER NOT NULL REFERENCES routing_rulesets (id) ON DELETE CASCADE,
    node_id    INTEGER NOT NULL REFERENCES nodes (id) ON DELETE CASCADE,
    created_at INTEGER NOT NULL,
    PRIMARY KEY (ruleset_id, node_id)
);

CREATE INDEX idx_routing_ruleset_nodes_node ON routing_ruleset_nodes (node_id);

-- Relational projection of default_exit + rules[].exit targets. rule_index -1
-- is the default exit, 0..n-1 the rule slots. The repo write path rebuilds
-- these rows from the same in-memory payload as the JSON columns in one
-- transaction, so the two never disagree. The FKs give delete protection,
-- relay injection, bump-surface and cycle walks without JSON path queries.
CREATE TABLE routing_ruleset_exits (
    ruleset_id     INTEGER NOT NULL REFERENCES routing_rulesets (id) ON DELETE CASCADE,
    rule_index     INTEGER NOT NULL DEFAULT -1,
    exit_type      TEXT    NOT NULL CHECK (exit_type IN ('direct', 'managed', 'custom', 'warp')),
    node_id        INTEGER REFERENCES nodes (id),
    custom_node_id INTEGER REFERENCES custom_nodes (id),
    entry_key      TEXT    NOT NULL DEFAULT '',
    PRIMARY KEY (ruleset_id, rule_index)
);

CREATE INDEX idx_routing_ruleset_exits_node ON routing_ruleset_exits (node_id);
CREATE INDEX idx_routing_ruleset_exits_custom ON routing_ruleset_exits (custom_node_id);

-- WARP accounts bind at the server level (one tunnel per machine): the
-- account is picked when the server takes it, and ruleset exits of type warp
-- resolve against the account bound to the traffic's own server. Nullable so
-- deleting a server releases the account back to the pool.
ALTER TABLE warp_accounts ADD COLUMN server_id INTEGER REFERENCES servers (id);
CREATE UNIQUE INDEX idx_warp_accounts_server ON warp_accounts (server_id) WHERE server_id IS NOT NULL;

-- Node-scoped exits live in routing rulesets now; rebuild nodes without the
-- per-node exit columns. The migration runner runs with foreign_keys disabled
-- on its connection (migrations.go), so dropping the parent table leaves
-- user_nodes / online_devices / group_nodes rows intact — same approach as 0016.
CREATE TABLE nodes_new (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    server_id INTEGER NOT NULL REFERENCES servers (id) ON DELETE CASCADE,
    address TEXT NOT NULL DEFAULT '',
    name TEXT NOT NULL,
    protocol TEXT NOT NULL CHECK (protocol IN ('shadowsocks', 'vless', 'hysteria2', 'anytls', 'socks', 'http', 'snell')),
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

INSERT INTO nodes_new (id, server_id, address, name, protocol, port, protocol_settings, rate, tags, secret_enc, status, created_at, updated_at, ipv6_enabled, ipv6_address)
SELECT id, server_id, address, name, protocol, port, protocol_settings, rate, tags, secret_enc, status, created_at, updated_at, ipv6_enabled, ipv6_address
FROM nodes;

DROP TABLE nodes;

ALTER TABLE nodes_new RENAME TO nodes;

CREATE INDEX idx_nodes_server ON nodes (server_id);
CREATE UNIQUE INDEX idx_nodes_port_active ON nodes (server_id, port) WHERE status = 'active';

DELETE FROM sqlite_sequence WHERE name = 'nodes';
INSERT INTO sqlite_sequence (name, seq)
SELECT 'nodes', COALESCE(MAX(id), 0) FROM (
    SELECT id FROM nodes
    UNION ALL SELECT node_id FROM traffic_records
    UNION ALL SELECT node_id FROM visit_records
    UNION ALL SELECT node_id FROM visit_daily_domains
);
