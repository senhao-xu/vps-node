CREATE TABLE detection_runs_new (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    server_id    INTEGER NOT NULL REFERENCES servers (id) ON DELETE CASCADE,
    type         TEXT    NOT NULL CHECK (type IN ('ip', 'unlock', 'back_route', 'sni')),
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
