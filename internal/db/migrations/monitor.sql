-- Local operational data. Both tables are cleared by the server/node cascade
-- during a restore and are independent of the portable v35 backup format.
CREATE TABLE server_samples (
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

CREATE TABLE node_tests (
    node_id INTEGER PRIMARY KEY REFERENCES nodes(id) ON DELETE CASCADE,
    interval_hours INTEGER NOT NULL DEFAULT 0,
    next_at INTEGER NOT NULL DEFAULT 0,
    queued_at INTEGER NOT NULL DEFAULT 0,
    task TEXT NOT NULL DEFAULT '',
    started_at INTEGER NOT NULL DEFAULT 0,
    finished_at INTEGER NOT NULL DEFAULT 0,
    result TEXT NOT NULL DEFAULT ''
);
