CREATE TABLE schema_migrations (
    version INTEGER PRIMARY KEY,
    applied_at INTEGER NOT NULL

);

CREATE TABLE admins (
    id INTEGER PRIMARY KEY,
    username TEXT NOT NULL UNIQUE,
    password_hash TEXT NOT NULL,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);

CREATE TABLE admin_sessions (
    token_hash TEXT PRIMARY KEY,
    admin_id INTEGER NOT NULL REFERENCES admins (id) ON DELETE CASCADE,
    created_at INTEGER NOT NULL,
    last_seen_at INTEGER NOT NULL,
    expires_at INTEGER NOT NULL
);

CREATE INDEX idx_admin_sessions_admin ON admin_sessions (admin_id);

CREATE TABLE settings (
    key TEXT PRIMARY KEY,
    value TEXT NOT NULL,
    updated_at INTEGER NOT NULL
);

CREATE TABLE users (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    uuid TEXT NOT NULL UNIQUE,
    username TEXT NOT NULL UNIQUE,
    token_hash TEXT NOT NULL UNIQUE,
    status TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'disabled', 'expired')),
    transfer_enable INTEGER NOT NULL DEFAULT 0,
    u INTEGER NOT NULL DEFAULT 0,
    d INTEGER NOT NULL DEFAULT 0,
    speed_limit INTEGER NOT NULL DEFAULT 0,
    device_limit INTEGER NOT NULL DEFAULT 0,
    online_count INTEGER NOT NULL DEFAULT 0,
    last_online_at INTEGER,
    started_at INTEGER,
    expires_at INTEGER,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    traffic_reset_mode TEXT NOT NULL DEFAULT 'none'
    CHECK (traffic_reset_mode IN ('none', 'monthly_calendar', 'monthly_anniversary', 'yearly')),
    next_reset_at INTEGER,
    last_reset_at INTEGER,
    reset_count INTEGER NOT NULL DEFAULT 0,
    traffic_source TEXT NOT NULL DEFAULT 'custom'
    CHECK (traffic_source IN ('custom', 'group'))
);

CREATE INDEX idx_users_expires_at ON users (expires_at);
CREATE INDEX idx_users_next_reset_at ON users (next_reset_at);
CREATE INDEX idx_users_status ON users (status);

CREATE TABLE user_subscriptions (
    user_id INTEGER PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    token_hash TEXT NOT NULL UNIQUE,
    token_enc BLOB NOT NULL,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);

CREATE UNIQUE INDEX idx_user_subscriptions_token_hash ON user_subscriptions (token_hash);

CREATE TABLE servers (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    name TEXT NOT NULL UNIQUE,
    status TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'disabled', 'offline')),
    cpu_percent REAL NOT NULL DEFAULT 0,
    memory_percent REAL NOT NULL DEFAULT 0,
    disk_percent REAL NOT NULL DEFAULT 0,
    uptime_seconds INTEGER NOT NULL DEFAULT 0,
    agent_version TEXT NOT NULL DEFAULT '',
    last_seen_at INTEGER,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    ip TEXT NOT NULL DEFAULT '',
    region TEXT NOT NULL DEFAULT '',
    price_cents INTEGER NOT NULL DEFAULT 0,
    price_currency TEXT NOT NULL DEFAULT 'USD',
    traffic_limit_bytes INTEGER NOT NULL DEFAULT 0,
    traffic_used_bytes INTEGER NOT NULL DEFAULT 0,
    expires_at INTEGER,
    sort_order INTEGER NOT NULL DEFAULT 0,
    notes TEXT NOT NULL DEFAULT '',
    public_visible INTEGER NOT NULL DEFAULT 1,
    offline_notify INTEGER NOT NULL DEFAULT 0,
    ipv6 TEXT NOT NULL DEFAULT '',
    observed_ip TEXT NOT NULL DEFAULT '',
    traffic_accounting TEXT NOT NULL DEFAULT 'max',
    traffic_reset_day INTEGER NOT NULL DEFAULT 1,
    traffic_correction_bytes INTEGER NOT NULL DEFAULT 0,
    traffic_correction_cycle_start INTEGER NOT NULL DEFAULT 0,
    billing_cycle TEXT NOT NULL DEFAULT 'monthly', observed_ipv6 TEXT NOT NULL DEFAULT '',
    last_apply_error TEXT NOT NULL DEFAULT '',
    last_device_seen_at INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE agents (
    id INTEGER PRIMARY KEY,
    server_id INTEGER NOT NULL UNIQUE REFERENCES servers (id) ON DELETE CASCADE,
    key_hash TEXT NOT NULL UNIQUE,
    version TEXT NOT NULL DEFAULT '',
    last_seen_at INTEGER,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    key_enc BLOB
);

CREATE TABLE nodes (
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

CREATE UNIQUE INDEX idx_nodes_port_active ON nodes (server_id, port) WHERE status = 'active';
CREATE INDEX idx_nodes_server ON nodes (server_id);

CREATE TABLE user_nodes (
    user_id INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    node_id INTEGER NOT NULL REFERENCES nodes (id) ON DELETE CASCADE,
    created_at INTEGER NOT NULL,
    PRIMARY KEY (user_id, node_id)
);

CREATE INDEX idx_user_nodes_node ON user_nodes (node_id);

CREATE TABLE online_devices (
    id INTEGER PRIMARY KEY,
    user_id INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    node_id INTEGER NOT NULL REFERENCES nodes (id) ON DELETE CASCADE,
    server_id INTEGER NOT NULL REFERENCES servers (id) ON DELETE CASCADE,
    ip TEXT NOT NULL,
    online INTEGER NOT NULL DEFAULT 0,
    last_seen_at INTEGER NOT NULL,
    created_at INTEGER NOT NULL,
    UNIQUE (user_id, node_id, ip)
);

CREATE INDEX idx_online_devices_last_seen_at ON online_devices (last_seen_at);
CREATE INDEX idx_online_devices_node ON online_devices (node_id, last_seen_at);
CREATE INDEX idx_online_devices_server ON online_devices (server_id, last_seen_at);
CREATE INDEX idx_online_devices_user ON online_devices (user_id, last_seen_at);

CREATE TABLE custom_nodes (
    id INTEGER PRIMARY KEY,
    name TEXT NOT NULL UNIQUE,
    source_type TEXT NOT NULL CHECK (source_type IN ('links', 'subscription')),
    content_enc BLOB NOT NULL,
    cached_content TEXT NOT NULL DEFAULT '',
    fetched_at INTEGER NOT NULL DEFAULT 0,
    status TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'disabled')),
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    user_agent TEXT NOT NULL DEFAULT '',
    insecure_skip_verify INTEGER NOT NULL DEFAULT 0,
    cached_userinfo TEXT NOT NULL DEFAULT '',
    auto_refresh_enabled INTEGER NOT NULL DEFAULT 0,
    auto_refresh_interval_minutes INTEGER NOT NULL DEFAULT 360
);

CREATE TABLE custom_node_entry_overrides (
    custom_node_id INTEGER NOT NULL REFERENCES custom_nodes (id) ON DELETE CASCADE,
    entry_key TEXT NOT NULL,
    name_override TEXT NOT NULL DEFAULT '',
    server_override TEXT NOT NULL DEFAULT '',
    updated_at INTEGER NOT NULL,
    PRIMARY KEY (custom_node_id, entry_key)
);

CREATE TABLE user_custom_nodes (
    user_id INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    custom_node_id INTEGER NOT NULL REFERENCES custom_nodes (id) ON DELETE CASCADE,
    created_at INTEGER NOT NULL,
    PRIMARY KEY (user_id, custom_node_id)
);

CREATE INDEX idx_user_custom_nodes_node ON user_custom_nodes (custom_node_id);

CREATE TABLE user_custom_node_entries (
    user_id INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    custom_node_id INTEGER NOT NULL REFERENCES custom_nodes (id) ON DELETE CASCADE,
    entry_key TEXT NOT NULL,
    created_at INTEGER NOT NULL,
    PRIMARY KEY (user_id, custom_node_id, entry_key)
);

CREATE INDEX idx_user_custom_node_entries_user ON user_custom_node_entries (user_id);

CREATE TABLE permission_groups (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    name TEXT NOT NULL UNIQUE,
    description TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    transfer_enable INTEGER NOT NULL DEFAULT 0,
    traffic_reset_mode TEXT NOT NULL DEFAULT 'none'
    CHECK (traffic_reset_mode IN ('none', 'monthly_calendar', 'monthly_anniversary', 'yearly')),
    speed_limit INTEGER NOT NULL DEFAULT 0,
    device_limit INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE user_groups (
    user_id INTEGER NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    group_id INTEGER NOT NULL REFERENCES permission_groups (id) ON DELETE CASCADE,
    created_at INTEGER NOT NULL,
    PRIMARY KEY (user_id, group_id)
);

CREATE INDEX idx_user_groups_group ON user_groups (group_id);
CREATE UNIQUE INDEX idx_user_groups_user ON user_groups (user_id);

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

CREATE TABLE group_custom_node_entries (
    group_id INTEGER NOT NULL REFERENCES permission_groups (id) ON DELETE CASCADE,
    custom_node_id INTEGER NOT NULL REFERENCES custom_nodes (id) ON DELETE CASCADE,
    entry_key TEXT NOT NULL,
    created_at INTEGER NOT NULL,
    PRIMARY KEY (group_id, custom_node_id, entry_key)
);

CREATE INDEX idx_group_custom_node_entries_node ON group_custom_node_entries (custom_node_id);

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

CREATE TABLE routing_ruleset_nodes (
    ruleset_id INTEGER NOT NULL REFERENCES routing_rulesets (id) ON DELETE CASCADE,
    node_id    INTEGER NOT NULL REFERENCES nodes (id) ON DELETE CASCADE,
    created_at INTEGER NOT NULL,
    PRIMARY KEY (ruleset_id, node_id)
);

CREATE INDEX idx_routing_ruleset_nodes_node ON routing_ruleset_nodes (node_id);

CREATE TABLE routing_ruleset_exits (
    ruleset_id     INTEGER NOT NULL REFERENCES routing_rulesets (id) ON DELETE CASCADE,
    rule_index     INTEGER NOT NULL DEFAULT -1,
    exit_type      TEXT    NOT NULL CHECK (exit_type IN ('direct', 'managed', 'custom', 'warp')),
    node_id        INTEGER REFERENCES nodes (id),
    custom_node_id INTEGER REFERENCES custom_nodes (id),
    entry_key      TEXT    NOT NULL DEFAULT '',
    PRIMARY KEY (ruleset_id, rule_index)
);

CREATE INDEX idx_routing_ruleset_exits_custom ON routing_ruleset_exits (custom_node_id);
CREATE INDEX idx_routing_ruleset_exits_node ON routing_ruleset_exits (node_id);

CREATE TABLE warp_accounts (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    name            TEXT    NOT NULL,
    device_id       TEXT    NOT NULL DEFAULT '',
    secret_enc      BLOB,
    reserved        TEXT    NOT NULL DEFAULT '',
    address_v4      TEXT    NOT NULL DEFAULT '',
    address_v6      TEXT    NOT NULL DEFAULT '',
    peer_public_key TEXT    NOT NULL DEFAULT '',
    endpoint        TEXT    NOT NULL DEFAULT 'engage.cloudflareclient.com',
    endpoint_port   INTEGER NOT NULL DEFAULT 2408,
    status          TEXT    NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'paused', 'revoked')),
    created_at      INTEGER NOT NULL,
    updated_at      INTEGER NOT NULL,
    server_id INTEGER REFERENCES servers (id)
);

CREATE UNIQUE INDEX idx_warp_accounts_server ON warp_accounts (server_id) WHERE server_id IS NOT NULL;

CREATE TABLE warp_account_probes (
    account_id   INTEGER PRIMARY KEY REFERENCES warp_accounts (id) ON DELETE CASCADE,
    server_id    INTEGER REFERENCES servers (id) ON DELETE SET NULL,
    status       TEXT    NOT NULL CHECK (status IN ('ok', 'fail')),
    warp_mode    TEXT    NOT NULL DEFAULT '',
    exit_ip      TEXT    NOT NULL DEFAULT '',
    loc          TEXT    NOT NULL DEFAULT '',
    colo         TEXT    NOT NULL DEFAULT '',
    rtt_ms       REAL    NOT NULL DEFAULT 0,
    error        TEXT    NOT NULL DEFAULT '',
    checked_at   INTEGER NOT NULL
);

CREATE TABLE server_revisions (
    server_id INTEGER PRIMARY KEY REFERENCES servers (id) ON DELETE CASCADE,
    revision INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    expiry_checked_at INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE server_detection_epochs (
    server_id  INTEGER PRIMARY KEY REFERENCES servers (id) ON DELETE CASCADE,
    epoch      INTEGER NOT NULL DEFAULT 0,
    updated_at INTEGER NOT NULL
);

CREATE TABLE detection_runs (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    server_id    INTEGER NOT NULL REFERENCES servers (id) ON DELETE CASCADE,
    type         TEXT    NOT NULL CHECK (type IN ('ip', 'unlock', 'back_route', 'sni', 'warp')),
    params_json  TEXT    NOT NULL DEFAULT '',
    state        TEXT    NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'running', 'completed', 'failed')),
    error        TEXT    NOT NULL DEFAULT '',
    requested_at INTEGER NOT NULL,
    started_at   INTEGER NOT NULL DEFAULT 0,
    finished_at  INTEGER NOT NULL DEFAULT 0
);

CREATE UNIQUE INDEX idx_detection_runs_active
    ON detection_runs (server_id, type) WHERE state IN ('pending', 'running');
CREATE INDEX idx_detection_runs_server ON detection_runs (server_id, type, requested_at DESC);

CREATE TABLE ip_detection_results (
    server_id   INTEGER NOT NULL REFERENCES servers (id) ON DELETE CASCADE,
    source      TEXT    NOT NULL,
    ip_version  TEXT    NOT NULL DEFAULT 'v4',
    ip          TEXT    NOT NULL DEFAULT '',
    asn         TEXT    NOT NULL DEFAULT '',
    as_org      TEXT    NOT NULL DEFAULT '',
    country     TEXT    NOT NULL DEFAULT '',
    city        TEXT    NOT NULL DEFAULT '',
    ip_type     TEXT    NOT NULL DEFAULT '',
    native      TEXT    NOT NULL DEFAULT '',
    latitude    REAL    NOT NULL DEFAULT 0,
    longitude   REAL    NOT NULL DEFAULT 0,
    detected_at INTEGER NOT NULL,
    PRIMARY KEY (server_id, source, ip_version)
);

CREATE TABLE unlock_detection_results (
    server_id   INTEGER NOT NULL REFERENCES servers (id) ON DELETE CASCADE,
    platform    TEXT    NOT NULL,
    status      TEXT    NOT NULL CHECK (status IN ('true', 'false', 'reject', 'unknown')),
    region      TEXT    NOT NULL DEFAULT '',
    detected_at INTEGER NOT NULL,
    PRIMARY KEY (server_id, platform)
);

CREATE TABLE backroute_detection_results (
    server_id   INTEGER NOT NULL REFERENCES servers (id) ON DELETE CASCADE,
    city        TEXT    NOT NULL,
    telecom     TEXT    NOT NULL DEFAULT '',
    unicom      TEXT    NOT NULL DEFAULT '',
    mobile      TEXT    NOT NULL DEFAULT '',
    detected_at INTEGER NOT NULL,
    PRIMARY KEY (server_id, city)
);

CREATE TABLE sni_detection_results (
    server_id    INTEGER NOT NULL REFERENCES servers (id) ON DELETE CASCADE,
    host         TEXT    NOT NULL,
    status       TEXT    NOT NULL CHECK (status IN ('ok', 'warn', 'fail')),
    tls_version  TEXT    NOT NULL DEFAULT '',
    alpn         TEXT    NOT NULL DEFAULT '',
    http_status  INTEGER NOT NULL DEFAULT 0,
    redirect_host TEXT   NOT NULL DEFAULT '',
    cdn          TEXT    NOT NULL DEFAULT '',
    notes        TEXT    NOT NULL DEFAULT '',
    rtt_ms       REAL    NOT NULL DEFAULT 0,
    detected_at  INTEGER NOT NULL,
    PRIMARY KEY (server_id, host)
);

CREATE TABLE traffic_batches (
    agent_id INTEGER NOT NULL REFERENCES agents (id) ON DELETE CASCADE,
    seq INTEGER NOT NULL,
    received_at INTEGER NOT NULL,
    records INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (agent_id, seq)
);

CREATE INDEX idx_traffic_batches_received_at ON traffic_batches (received_at);

CREATE TABLE device_batches (
    agent_id INTEGER NOT NULL REFERENCES agents (id) ON DELETE CASCADE,
    seq INTEGER NOT NULL,
    received_at INTEGER NOT NULL,
    devices INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (agent_id, seq)
);

CREATE INDEX idx_device_batches_received_at ON device_batches (received_at);

CREATE TABLE visit_batches (
    agent_id INTEGER NOT NULL REFERENCES agents (id) ON DELETE CASCADE,
    seq INTEGER NOT NULL,
    received_at INTEGER NOT NULL,
    records INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (agent_id, seq)
);

CREATE INDEX idx_visit_batches_received_at ON visit_batches (received_at);

CREATE TABLE traffic_records (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id INTEGER NOT NULL,
    node_id INTEGER NOT NULL,
    server_id INTEGER NOT NULL,
    u INTEGER NOT NULL DEFAULT 0,
    d INTEGER NOT NULL DEFAULT 0,
    created_at INTEGER NOT NULL
);

CREATE INDEX idx_traffic_records_created_at ON traffic_records (created_at);
CREATE INDEX idx_traffic_records_node ON traffic_records (node_id, created_at);
CREATE INDEX idx_traffic_records_server ON traffic_records (server_id, created_at);
CREATE INDEX idx_traffic_records_user ON traffic_records (user_id, created_at);

CREATE TABLE server_traffic_daily (
    server_id INTEGER NOT NULL,
    day INTEGER NOT NULL,
    u INTEGER NOT NULL DEFAULT 0,
    d INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (server_id, day)
);

CREATE TABLE visit_records (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id INTEGER NOT NULL,
    node_id INTEGER NOT NULL,
    server_id INTEGER NOT NULL,
    dest_host TEXT NOT NULL,
    dest_port INTEGER NOT NULL DEFAULT 0,
    network TEXT NOT NULL DEFAULT '',
    client_ip TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL,
    upload INTEGER NOT NULL DEFAULT 0,
    download INTEGER NOT NULL DEFAULT 0
);

CREATE INDEX idx_visit_records_created_at ON visit_records (created_at, id);
CREATE INDEX idx_visit_records_host ON visit_records (dest_host, created_at);
CREATE INDEX idx_visit_records_node ON visit_records (node_id, created_at);
CREATE INDEX idx_visit_records_server ON visit_records (server_id, created_at);
CREATE INDEX idx_visit_records_user ON visit_records (user_id, created_at);

CREATE TABLE visit_daily_domains (
    day INTEGER NOT NULL,
    user_id INTEGER NOT NULL,
    node_id INTEGER NOT NULL,
    server_id INTEGER NOT NULL,
    dest_host TEXT NOT NULL,
    hits INTEGER NOT NULL DEFAULT 0,
    upload INTEGER NOT NULL DEFAULT 0,
    download INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (day, user_id, node_id, dest_host)
);

CREATE INDEX idx_visit_daily_host ON visit_daily_domains (dest_host, day);
CREATE INDEX idx_visit_daily_node ON visit_daily_domains (node_id, day);
CREATE INDEX idx_visit_daily_server ON visit_daily_domains (server_id, day);
CREATE INDEX idx_visit_daily_user ON visit_daily_domains (user_id, day);

CREATE TRIGGER trg_server_traffic_used AFTER INSERT ON traffic_records
BEGIN
    UPDATE servers SET traffic_used_bytes = traffic_used_bytes + NEW.u + NEW.d WHERE id = NEW.server_id;
END;

CREATE TRIGGER trg_server_traffic_daily AFTER INSERT ON traffic_records
BEGIN
    INSERT INTO server_traffic_daily (server_id, day, u, d)
    VALUES (NEW.server_id, NEW.created_at - ((NEW.created_at % 86400 + 86400) % 86400), NEW.u, NEW.d)
    ON CONFLICT (server_id, day) DO UPDATE SET u = u + excluded.u, d = d + excluded.d;
END;
