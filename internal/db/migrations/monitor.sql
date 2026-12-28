-- Local operational data. Monitoring tables are cleared by the server/node
-- cascade during a restore and are independent of the portable v35 backup format.
CREATE TABLE IF NOT EXISTS server_samples (
    server_id INTEGER NOT NULL REFERENCES servers(id) ON DELETE CASCADE,
    at INTEGER NOT NULL,
    connected_at INTEGER NOT NULL,
    instance TEXT NOT NULL,
    cpu REAL NOT NULL,
    memory REAL NOT NULL,
    disk REAL NOT NULL,
    load REAL,
    tx INTEGER,
    rx INTEGER,
    tcp INTEGER,
    udp INTEGER,
    PRIMARY KEY (server_id, at)
) WITHOUT ROWID;

CREATE TABLE IF NOT EXISTS node_tests (
    node_id INTEGER PRIMARY KEY REFERENCES nodes(id) ON DELETE CASCADE,
    interval_hours INTEGER NOT NULL DEFAULT 0,
    next_at INTEGER NOT NULL DEFAULT 0,
    queued_at INTEGER NOT NULL DEFAULT 0,
    task TEXT NOT NULL DEFAULT '',
    started_at INTEGER NOT NULL DEFAULT 0,
    finished_at INTEGER NOT NULL DEFAULT 0,
    result TEXT NOT NULL DEFAULT ''
);

-- Local TLS certificate vault encrypted with this panel's app_key. Nodes keep
-- their own encrypted copies in nodes.secret_enc so backups remain portable.
CREATE TABLE IF NOT EXISTS tls_certificates (
    id INTEGER PRIMARY KEY,
    name TEXT NOT NULL UNIQUE,
    domains_json TEXT NOT NULL DEFAULT '[]',
    issuer TEXT NOT NULL DEFAULT '',
    not_before INTEGER NOT NULL DEFAULT 0,
    not_after INTEGER NOT NULL DEFAULT 0,
    cert_enc BLOB NOT NULL,
    key_enc BLOB NOT NULL,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS subscription_access (
    id INTEGER PRIMARY KEY,
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    at INTEGER NOT NULL,
    client TEXT NOT NULL,
    subnet TEXT NOT NULL,
    format TEXT NOT NULL,
    method TEXT NOT NULL,
    status INTEGER NOT NULL,
    nodes INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS subscription_access_at ON subscription_access(at);
CREATE INDEX IF NOT EXISTS subscription_access_user ON subscription_access(user_id, at DESC, id DESC);

CREATE TABLE IF NOT EXISTS node_health (
    node_id INTEGER PRIMARY KEY REFERENCES nodes(id) ON DELETE CASCADE,
    interval_minutes INTEGER NOT NULL DEFAULT 0,
    fail_after INTEGER NOT NULL DEFAULT 3,
    recover_after INTEGER NOT NULL DEFAULT 2,
    auto_hide INTEGER NOT NULL DEFAULT 0,
    notify INTEGER NOT NULL DEFAULT 0,
    due INTEGER NOT NULL DEFAULT 0,
    revision TEXT NOT NULL DEFAULT '',
    checked_at INTEGER NOT NULL DEFAULT 0,
    streak INTEGER NOT NULL DEFAULT 0,
    down INTEGER NOT NULL DEFAULT 0,
    mode TEXT NOT NULL DEFAULT '',
    latency INTEGER NOT NULL DEFAULT 0,
    loss INTEGER,
    error TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS health_samples (
    node_id INTEGER NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
    at INTEGER NOT NULL,
    ok INTEGER NOT NULL,
    latency INTEGER NOT NULL,
    loss INTEGER,
    PRIMARY KEY (node_id, at)
) WITHOUT ROWID;

CREATE TRIGGER IF NOT EXISTS reset_node_health AFTER UPDATE OF address, port, protocol, protocol_settings, secret_enc, status ON nodes
WHEN OLD.address <> NEW.address OR OLD.port <> NEW.port OR OLD.protocol <> NEW.protocol
    OR OLD.secret_enc IS NOT NEW.secret_enc OR OLD.status <> NEW.status
    OR (OLD.protocol_settings <> NEW.protocol_settings AND
        CASE WHEN json_valid(OLD.protocol_settings) AND json_valid(NEW.protocol_settings)
             THEN json_remove(OLD.protocol_settings, '$.cert_id') <> json_remove(NEW.protocol_settings, '$.cert_id')
             ELSE 1 END)
BEGIN
    UPDATE node_health SET revision=hex(randomblob(16)), checked_at=0, streak=0, down=0,
        mode='', error='', latency=0, loss=NULL, due=CASE WHEN interval_minutes>0 THEN 1 ELSE 0 END
        WHERE node_id=NEW.id;
END;
