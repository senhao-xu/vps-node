-- WARP account availability probes: widen detection_runs.type to include 'warp'
-- and persist each account's latest probe snapshot (exit IP, warp mode, edge
-- location/colo, RTT, or failure reason).
CREATE TABLE detection_runs_new (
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

INSERT INTO detection_runs_new (id, server_id, type, params_json, state, error, requested_at, started_at, finished_at)
    SELECT id, server_id, type, params_json, state, error, requested_at, started_at, finished_at FROM detection_runs;

DROP TABLE detection_runs;
ALTER TABLE detection_runs_new RENAME TO detection_runs;

CREATE INDEX idx_detection_runs_server ON detection_runs (server_id, type, requested_at DESC);

CREATE UNIQUE INDEX idx_detection_runs_active
    ON detection_runs (server_id, type) WHERE state IN ('pending', 'running');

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
